package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"

	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
	"github.com/joshwlivingston/bot-sessions/internal/keys"
	"github.com/joshwlivingston/bot-sessions/internal/picker"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/pflag"
)

// selectionArgsHelp explains the arguments that every command that selects
// issues accepts.
const selectionArgsHelp = "Each N is an issue number, a pull request number, or a range FIRST:LAST, such as 395:400, which names every issue and pull request numbered from FIRST to LAST. --issues-only limits N to issues, and --prs-only limits N to pull requests. A range of more than 10 numbers asks before the command acts, when stdin is a terminal. A repeated number counts once."

// selectionHelp explains the arguments of a command that shows the picker
// without N or --all.
const selectionHelp = selectionArgsHelp + " Without N or --all, the command shows a list of the issues that --all names, and acts on the ones you check, when stdin and stdout are terminals."

// prClosesHelp explains a pull request number for the commands that act on
// issues.
const prClosesHelp = "A pull request number names the issues in this repository that the pull request closes."

// kindFlags are the --issues-only and --prs-only flags, which limit the
// numbers and ranges to one kind.
type kindFlags struct{ issuesOnly, prsOnly bool }

// addKindFlags adds --issues-only and --prs-only to flags.
func addKindFlags(flags *pflag.FlagSet, k *kindFlags) {
	flags.BoolVar(&k.issuesOnly, "issues-only", false, "leave pull requests out of the numbers and ranges")
	flags.BoolVar(&k.prsOnly, "prs-only", false, "leave issues out of the numbers and ranges")
}

// name is the flag that is set, or "" when neither is.
func (k kindFlags) name() string {
	switch {
	case k.issuesOnly:
		return "--issues-only"
	case k.prsOnly:
		return "--prs-only"
	}
	return ""
}

// largeRange is the most numbers a range names before the command asks.
const largeRange = 10

// selector says how a command selects issues.
type selector struct {
	// name is the command's name, or "" for the root command, and usage the
	// line that follows a usage error.
	name, usage string
	// labels is whether the command accepts draft labels, such as draft-1.
	labels bool
	// noPicker is whether the command acts on its --all issues without
	// arguments, instead of showing the picker.
	noPicker bool
	// ownAll is whether the command finds --all's issues itself. Otherwise
	// --all selects the candidates.
	ownAll bool
	// what names the things that a range names, such as "issue".
	what string
	// lookup lists, sorted, the numbers from first to last that a range
	// names.
	lookup func(e *env, first, last int) ([]int, error)
	// candidates lists the issues and draft sessions that --all and the
	// picker cover.
	candidates func(e *env) ([]candidate, error)
	// kinds limits the numbers and ranges to issues or pull requests.
	kinds kindFlags
	// recorded is whether a number with a recorded session is an issue
	// without a GitHub lookup. When the lookup fails, the recorded issues
	// stay selected, and the selection carries the error.
	recorded bool
	// filterRanges is whether the command filters its own list by each
	// range, without a lookup, unless --prs-only limits N to pull requests.
	filterRanges bool
	// askLater is whether the command asks about a large range itself,
	// after it knows what it will act on.
	askLater bool
}

// prefix is the command line that the selector's messages start with.
func (s selector) prefix() string {
	return commandLine(s.name)
}

// candidate is one issue or draft session that --all and the picker cover.
// text describes it in the picker.
type candidate struct {
	issue int
	label string
	text  string
	// worktree names one session of the issue, for end.
	worktree string
}

// selection is what a command acts on.
type selection struct {
	// all is whether --all named the issues.
	all    bool
	issues []int
	labels []string
	// fromPR maps each issue that a pull request number named to that pull
	// request. named holds the issue and pull request numbers as the
	// arguments named them, after the ranges.
	fromPR map[int]int
	named  []int
	// lookupErr is the failed pull request lookup, when the selector's
	// recorded issues stayed selected without it.
	lookupErr error
	// ranged maps each number that a range named to whether it is a pull
	// request.
	ranged map[int]bool
	// picked holds the candidates that --all or the picker selected.
	picked []candidate
	// ranges holds the ranges that a filterRanges selector keeps.
	ranges []issuerange.Range
	// large is whether a range named more than largeRange numbers, for an
	// askLater selector.
	large bool
}

// The approval prompt and the command must agree on which records and
// pull requests count, particularly for --all.
func actionSelector(name string, kinds kindFlags) selector {
	s, ok := selectorFor(name, kinds)
	if !ok {
		panic("unknown selection for " + name)
	}
	return s
}

// selectorFor returns the selector of the command name, and false for a
// command that selects no issues.
func selectorFor(name string, kinds kindFlags) (selector, bool) {
	var s selector
	switch name {
	case "approve":
		s = planSelector(name, approveUsage, kinds)
	case "build":
		s = planSelector(name, buildUsage, kinds)
	case "merge":
		s = selector{name: "merge", usage: mergeUsage, kinds: kinds, candidates: func(e *env) ([]candidate, error) {
			return e.stepCandidates(func(s step) bool { return s.args[0] == "merge" })
		}}
	case "plan":
		s = selector{name: "plan", usage: planUsage, kinds: kinds, candidates: (*env).planCandidates}
	case "review":
		s = selector{name: "review", usage: reviewUsage, kinds: kinds, candidates: func(e *env) ([]candidate, error) {
			return recordCandidates(e, func(r session.Session) bool { return r.Mode == "build" && r.Ready() })
		}}
	case "restart":
		s = selector{name: "restart", usage: restartUsage, kinds: kinds, recorded: true, candidates: func(e *env) ([]candidate, error) {
			return recordCandidates(e, session.Session.HasIssue)
		}}
	case "replan":
		s = selector{name: "replan", usage: replanUsage, kinds: kinds, recorded: true, candidates: func(e *env) ([]candidate, error) {
			return recordCandidates(e, session.Session.HasIssue)
		}}
	case "":
		s = selector{name: "", usage: nextUsage, labels: true, ownAll: true, candidates: (*env).nextCandidates, kinds: kinds, askLater: true}
	case "end":
		s = selector{name: "end", usage: endUsage, labels: true, kinds: kinds, recorded: true, candidates: (*env).endCandidates}
	case "submit":
		s = selector{name: "submit", usage: submitUsage, kinds: kinds, candidates: submitCandidates}
	case "queue":
		s = selector{name: "queue", usage: queueUsage, noPicker: true, candidates: (*env).queueCandidates}
	default:
		return selector{}, false
	}
	return s, true
}

// selectIssues reads a command's --all and arguments, and checks the
// command's tools before it asks GitHub or shows the picker. When ok is
// false, the command returns code: 2 after a usage error, 1 after another
// error, and 0 when nothing applies or the person declined.
func (e *env) selectIssues(s selector, all bool, args []string, stdout, stderr io.Writer) (sel selection, code int, ok bool) {
	usage := func(format string, a ...any) (selection, int, bool) {
		fmt.Fprintf(stderr, s.prefix()+": "+format+"\n%s\n", append(a, s.usage)...)
		return selection{}, 2, false
	}
	switch flag := s.kinds.name(); {
	case s.kinds.issuesOnly && s.kinds.prsOnly:
		return usage("--issues-only can't be used with --prs-only")
	case flag != "" && all:
		return usage("%s can't be used with --all", flag)
	case flag != "" && len(args) == 0:
		return usage("%s needs at least one number or range", flag)
	}
	pick := len(args) == 0 && !all && !s.noPicker
	switch {
	case all && len(args) > 0:
		return usage("--all can't be used with numbers")
	case pick && (!e.stdinIsTerminal() || !e.isTerminal(stdout)):
		return usage("name at least one issue number or range, or use --all")
	}
	items, err := issuerange.ParseArgs(args, s.labels)
	if err != nil {
		return usage("%v", err)
	}
	if !e.preflight(s.name, stderr) {
		return selection{}, 1, false
	}
	if e.approved != nil {
		want := e.approved.Targets
		defer func() {
			if ok && (!slices.Equal(sel.issues, want.Issues) || !slices.Equal(sel.labels, want.Labels)) {
				fmt.Fprintln(stderr, broker.ErrChanged)
				ok, code = false, 1
			}
		}()
		if all && s.ownAll && s.name != "" {
			return selection{issues: slices.Clone(want.Issues)}, 0, true
		}
	}
	switch {
	case pick:
		return e.pickSelection(s, stdout, stderr)
	case len(args) == 0:
		sel.all = true
		if s.ownAll {
			return sel, 0, true
		}
		cands, err := s.candidates(e)
		if err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", s.prefix(), err)
			return selection{}, 1, false
		}
		if len(cands) == 0 && !s.noPicker {
			fmt.Fprintf(stdout, "found no issue for %s\n", s.prefix())
			return selection{}, 0, false
		}
		return candidateSelection(true, cands), 0, true
	}
	return e.selectNumbers(s, items, stdout, stderr)
}

func (e *env) selectNumbers(s selector, items issuerange.Selection, stdout, stderr io.Writer) (sel selection, code int, ok bool) {
	var ranges []issuerange.Range
	if s.filterRanges && !s.kinds.prsOnly {
		items = slices.DeleteFunc(items, func(it issuerange.Item) bool {
			if it.IsRange() {
				ranges = append(ranges, it.Range)
			}
			return it.IsRange()
		})
	}
	if sel, code, ok = e.expandRanges(s, items, stdout, stderr); !ok {
		return sel, code, ok
	}
	large := sel.large
	sel, code, ok = e.resolvePRs(s, sel, stdout, stderr)
	sel.ranges, sel.large = ranges, large
	return sel, code, ok
}

// resolvePRs replaces each pull request number in sel with the issues that
// the pull request closes, and keeps each issue once. A number that a range
// named has a known kind. Every other number goes to GitHub, except a
// recorded issue when the selector allows it.
func (e *env) resolvePRs(s selector, sel selection, stdout, stderr io.Writer) (selection, int, bool) {
	var records []session.Session
	if s.recorded && !s.kinds.prsOnly {
		var err error
		if records, err = e.loadSessions(); err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", s.prefix(), err)
			return selection{}, 1, false
		}
	}
	var lookup []int
	for _, n := range sel.issues {
		isPR, ranged := sel.ranged[n]
		recorded := slices.ContainsFunc(records, func(r session.Session) bool { return r.Issue == n })
		if isPR || !ranged && !recorded {
			lookup = append(lookup, n)
		}
	}
	prs := map[int][]int{}
	var lookupErr error
	if len(lookup) > 0 {
		root, remote, err := e.endRemote()
		if err == nil {
			prs, err = e.fetchNumbers(e, root, remote, lookup)
		}
		if err != nil && !s.recorded {
			fmt.Fprintf(stderr, "%s: %v\n", s.prefix(), err)
			return selection{}, 1, false
		}
		lookupErr = err
	}
	// A typed number of the kind that the flag leaves out is a usage error,
	// found before the command prints anything.
	for _, n := range sel.issues {
		_, ranged := sel.ranged[n]
		_, isPR := prs[n]
		switch {
		case ranged || lookupErr != nil:
		case s.kinds.issuesOnly && isPR:
			fmt.Fprintf(stderr, "%s: #%d is a pull request, and --issues-only leaves pull requests out\n%s\n", s.prefix(), n, s.usage)
			return selection{}, 2, false
		case s.kinds.prsOnly && !isPR:
			fmt.Fprintf(stderr, "%s: #%d isn't a pull request, and --prs-only leaves issues out\n%s\n", s.prefix(), n, s.usage)
			return selection{}, 2, false
		}
	}
	out := selection{all: sel.all, labels: sel.labels, lookupErr: lookupErr, fromPR: map[int]int{}}
	for _, n := range sel.issues {
		if lookupErr == nil || !slices.Contains(lookup, n) {
			out.named = append(out.named, n)
		}
	}
	add := func(n int) {
		if !slices.Contains(out.issues, n) {
			out.issues = append(out.issues, n)
		}
	}
	for _, n := range sel.issues {
		closes, isPR := prs[n]
		switch {
		case lookupErr != nil && slices.Contains(lookup, n):
			// The command reports lookupErr after it acts on the recorded
			// issues.
		case !isPR:
			add(n)
		case len(closes) == 0:
			fmt.Fprintf(stdout, "PR #%d closes no issue in this repository\n", n)
		default:
			fmt.Fprintf(stdout, "PR #%d closes %s\n", n, refs(closes))
			// An issue keeps the first pull request that named it, also
			// when its own number came first.
			for _, c := range closes {
				add(c)
				if _, found := out.fromPR[c]; !found {
					out.fromPR[c] = n
				}
			}
		}
	}
	return out, 0, true
}

// candidateSelection selects every candidate in cands.
func candidateSelection(all bool, cands []candidate) selection {
	sel := selection{all: all, picked: cands}
	for _, c := range cands {
		switch {
		case c.label != "":
			sel.labels = append(sel.labels, c.label)
		case !slices.Contains(sel.issues, c.issue):
			sel.issues = append(sel.issues, c.issue)
		}
	}
	return sel
}

// pickSelection shows the command's candidates as a list of checkboxes, and
// selects the ones the person checks.
func (e *env) pickSelection(s selector, stdout, stderr io.Writer) (selection, int, bool) {
	fail := func(err error) (selection, int, bool) {
		fmt.Fprintf(stderr, "%s: %v\n", s.prefix(), err)
		return selection{}, 1, false
	}
	cands, err := s.candidates(e)
	if err != nil {
		return fail(err)
	}
	if len(cands) == 0 {
		fmt.Fprintf(stdout, "found no issue for %s\n", s.prefix())
		return selection{}, 0, false
	}
	choices := make([]picker.Choice, len(cands))
	for i, c := range cands {
		choices[i] = picker.Choice{Label: c.name(), Text: c.text}
	}
	in, restore, err := e.pickInput()
	if err != nil {
		return fail(err)
	}
	// An interrupt can arrive while the pick returns.
	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			fmt.Fprint(stdout, leaveAltScreen)
			restore()
		})
	}
	// Raw input leaves Ctrl+C on, and the picker's blocked read can't be
	// stopped, so an interrupt restores the console and exits.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	picking, decided := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(decided)
		select {
		case <-interrupts:
			cleanup()
			os.Exit(130)
		case <-picking:
		}
	}()
	fmt.Fprint(stdout, enterAltScreen)
	picked, err := picker.Pick(in, stdout, e.termWidth(stdout), e.termHeight(stdout), "Check the issues for "+s.prefix(), choices)
	// The goroutine alone decides whether an interrupt exits, before the
	// command acts on the pick.
	close(picking)
	<-decided
	// The console is restored before Ctrl+C ends the process again.
	cleanup()
	signal.Stop(interrupts)
	if err != nil {
		return fail(err)
	}
	if len(picked) == 0 {
		fmt.Fprintln(stdout, "picked no issue")
		return selection{}, 0, false
	}
	var chosen []candidate
	for _, i := range picked {
		chosen = append(chosen, cands[i])
	}
	return candidateSelection(false, chosen), 0, true
}

// name is the candidate as the picker shows it: #N, or a draft label.
func (c candidate) name() string {
	if c.label != "" {
		return c.label
	}
	return fmt.Sprintf("#%d", c.issue)
}

// terminalInput turns on raw input and returns the terminal's input, with
// a function that restores the console. The picker reads its keys without
// a goroutine, so a later question can read stdin.
func terminalInput() (io.Reader, func(), error) {
	restore, err := keys.Raw(os.Stdin)
	if err != nil {
		return nil, nil, err
	}
	return os.Stdin, restore, nil
}

// expandRanges replaces each range in items with the issues and pull
// requests inside it, as the selector's kinds allow, and keeps each number
// once. Each lookup runs once, from the smallest FIRST to the largest LAST.
func (e *env) expandRanges(s selector, items issuerange.Selection, stdout, stderr io.Writer) (sel selection, code int, ok bool) {
	var span issuerange.Range
	for _, it := range items {
		if !it.IsRange() {
			continue
		}
		if span == (issuerange.Range{}) || it.Range.First < span.First {
			span.First = it.Range.First
		}
		span.Last = max(span.Last, it.Range.Last)
	}
	var numbers []int
	sel.ranged = map[int]bool{}
	if span != (issuerange.Range{}) {
		lookup := s.lookup
		if lookup == nil {
			lookup = e.rangeIssues
		}
		var lookups []func(e *env, first, last int) ([]int, error)
		if !s.kinds.prsOnly {
			lookups = append(lookups, lookup)
		}
		if !s.kinds.issuesOnly {
			lookups = append(lookups, e.rangePRs)
		}
		for i, l := range lookups {
			found, err := l(e, span.First, span.Last)
			if err != nil {
				fmt.Fprintf(stderr, "%s: %v\n", s.prefix(), err)
				return selection{}, 1, false
			}
			for _, n := range found {
				sel.ranged[n] = !s.kinds.issuesOnly && i == len(lookups)-1
			}
			numbers = append(numbers, found...)
		}
		slices.Sort(numbers)
		numbers = slices.Compact(numbers)
	}
	var kinds []string
	if !s.kinds.prsOnly {
		kinds = append(kinds, cmp.Or(s.what, "issue"))
	}
	if !s.kinds.issuesOnly {
		kinds = append(kinds, "pull request")
	}
	what := strings.Join(kinds, " or ")
	add := func(n int) {
		if !slices.Contains(sel.issues, n) {
			sel.issues = append(sel.issues, n)
		}
	}
	for _, it := range items {
		switch {
		case it.Label != "":
			sel.labels = append(sel.labels, it.Label)
			continue
		case !it.IsRange():
			add(it.Number)
			continue
		}
		var inside []int
		for _, n := range numbers {
			if it.Range.Contains(n) {
				inside = append(inside, n)
			}
		}
		arg := fmt.Sprintf("%d:%d", it.Range.First, it.Range.Last)
		if len(inside) == 0 {
			fmt.Fprintf(stderr, "%s: %q names no %s\n", s.prefix(), arg, what)
			return selection{}, 1, false
		}
		switch {
		case len(inside) > largeRange && s.askLater:
			sel.large = true
		case len(inside) > largeRange:
			fmt.Fprintf(stderr, "%s: %s names %d numbers, #%d to #%d\n", s.prefix(), arg, len(inside), inside[0], inside[len(inside)-1])
			if e.stdinIsTerminal() && !newConfirm(e.stdin, stdout)("Continue?") {
				fmt.Fprintln(stdout, "ran no command")
				return selection{}, 0, false
			}
		}
		for _, n := range inside {
			add(n)
		}
	}
	return sel, 0, true
}

// defaultRangeIssues lists, sorted, the issues in this repository numbered from
// first to last. Issues and pull requests share one number sequence, so a
// range can't name its integers.
func defaultRangeIssues(e *env, first, last int) ([]int, error) {
	root, err := e.startRoot()
	if err != nil {
		return nil, err
	}
	host, repo, err := e.ghRepo(e, root, e.upstreamRemote(root))
	if err != nil {
		return nil, err
	}
	return e.gh.IssueNumbers(context.Background(), host, repo, first, last)
}

// defaultRangePRs lists, sorted, the pull requests in this repository
// numbered from first to last.
func defaultRangePRs(e *env, first, last int) ([]int, error) {
	root, err := e.startRoot()
	if err != nil {
		return nil, err
	}
	host, repo, err := e.ghRepo(e, root, e.upstreamRemote(root))
	if err != nil {
		return nil, err
	}
	return e.gh.PullRequestNumbers(context.Background(), host, repo, first, last)
}

// recordedRangeIssues lists the issue numbers of the recorded sessions from first
// to last. wait acts on recorded sessions only.
func (e *env) recordedRangeIssues(first, last int) ([]int, error) {
	records, err := e.loadSessions()
	if err != nil {
		return nil, err
	}
	var numbers []int
	for _, r := range records {
		if r.Known() && r.HasIssue() && first <= r.Issue && r.Issue <= last && !slices.Contains(numbers, r.Issue) {
			numbers = append(numbers, r.Issue)
		}
	}
	slices.Sort(numbers)
	return numbers, nil
}

// planSessionCandidates lists each recorded plan session's issue, the
// candidates of approve, build and bot-sessions N.
func planSessionCandidates(e *env) ([]candidate, error) {
	return recordCandidates(e, func(r session.Session) bool { return r.Mode == "plan" })
}

// recordCandidates lists each recorded session that keep accepts, by its
// issue or, for a draft session, its label, each once and in record order.
func recordCandidates(e *env, keep func(session.Session) bool) ([]candidate, error) {
	records, err := e.loadSessions()
	if err != nil {
		return nil, err
	}
	var cands []candidate
	for _, r := range records {
		if !r.Known() || !keep(r) {
			continue
		}
		c := candidate{issue: r.Issue, text: r.Mode + " session"}
		if !r.HasIssue() {
			c = candidate{label: r.Label(), text: r.Mode + " session"}
		}
		if !slices.ContainsFunc(cands, func(o candidate) bool { return o.issue == c.issue && o.label == c.label }) {
			cands = append(cands, c)
		}
	}
	return cands, nil
}
