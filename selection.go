package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"

	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
	"github.com/joshwlivingston/bot-sessions/internal/keys"
	"github.com/joshwlivingston/bot-sessions/internal/picker"
)

// selectionHelp explains the arguments that every command that selects
// issues accepts.
const selectionHelp = "Each N is an issue number or a range FIRST:LAST, such as 395:400, which names every issue numbered from FIRST to LAST. A range of more than 10 issues asks before the command acts, when stdin is a terminal. A repeated number counts once. Without N or --all, the command shows a list of the issues that --all names, and acts on the ones you check, when stdin and stdout are terminals."

// largeRange is the most issues a range names before the command asks.
const largeRange = 10

// selector says how a command selects issues.
type selector struct {
	// name is the command's name, and usage the line that follows a usage
	// error.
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
}

// candidate is one issue or draft session that --all and the picker cover.
// text describes it in the picker.
type candidate struct {
	issue int
	label string
	text  string
}

// selection is what a command acts on.
type selection struct {
	// all is whether --all named the issues.
	all    bool
	issues []int
	labels []string
}

// selectIssues reads a command's --all and arguments. When ok is false, the
// command returns code: 2 after a usage error, 1 after another error, and 0
// when nothing applies or the person declined.
func (e *env) selectIssues(s selector, all bool, args []string, stdout, stderr io.Writer) (sel selection, code int, ok bool) {
	usage := func(format string, a ...any) (selection, int, bool) {
		fmt.Fprintf(stderr, "bot-sessions "+s.name+": "+format+"\n%s\n", append(a, s.usage)...)
		return selection{}, 2, false
	}
	switch {
	case all && len(args) > 0:
		return usage("--all can't be used with numbers")
	case len(args) == 0 && (all || s.noPicker):
		sel.all = true
		if s.ownAll {
			return sel, 0, true
		}
		cands, err := s.candidates(e)
		if err != nil {
			fmt.Fprintf(stderr, "bot-sessions %s: %v\n", s.name, err)
			return selection{}, 1, false
		}
		if len(cands) == 0 && !s.noPicker {
			fmt.Fprintf(stdout, "found no issue for bot-sessions %s\n", s.name)
			return selection{}, 0, false
		}
		return candidateSelection(true, cands), 0, true
	case len(args) == 0:
		if !e.stdinIsTerminal() || !e.isTerminal(stdout) {
			return usage("name at least one issue number or range, or use --all")
		}
		return e.pickSelection(s, stdout, stderr)
	}
	items, err := issuerange.ParseArgs(args, s.labels)
	if err != nil {
		return usage("%v", err)
	}
	return e.expandRanges(s, items, stdout, stderr)
}

// candidateSelection selects every candidate in cands.
func candidateSelection(all bool, cands []candidate) selection {
	sel := selection{all: all}
	for _, c := range cands {
		if c.label != "" {
			sel.labels = append(sel.labels, c.label)
		} else {
			sel.issues = append(sel.issues, c.issue)
		}
	}
	return sel
}

// pickSelection shows the command's candidates as a list of checkboxes, and
// selects the ones the person checks.
func (e *env) pickSelection(s selector, stdout, stderr io.Writer) (selection, int, bool) {
	fail := func(err error) (selection, int, bool) {
		fmt.Fprintf(stderr, "bot-sessions %s: %v\n", s.name, err)
		return selection{}, 1, false
	}
	cands, err := s.candidates(e)
	if err != nil {
		return fail(err)
	}
	if len(cands) == 0 {
		fmt.Fprintf(stdout, "found no issue for bot-sessions %s\n", s.name)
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
	cleanup := func() {
		fmt.Fprint(stdout, leaveAltScreen)
		restore()
	}
	// Raw input leaves Ctrl+C on, and the picker's blocked read can't be
	// stopped, so an interrupt restores the console and exits.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	picking := make(chan struct{})
	go func() {
		select {
		case <-interrupts:
			cleanup()
			os.Exit(130)
		case <-picking:
		}
	}()
	fmt.Fprint(stdout, enterAltScreen)
	picked, err := picker.Pick(in, stdout, e.termWidth(stdout), e.termHeight(stdout), "Check the issues for bot-sessions "+s.name, choices)
	signal.Stop(interrupts)
	close(picking)
	cleanup()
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

// expandRanges replaces each range in items with the numbers that the
// selector's lookup lists inside it, and keeps each number once. The lookup
// runs once, from the smallest FIRST to the largest LAST.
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
	if span != (issuerange.Range{}) {
		lookup := s.lookup
		if lookup == nil {
			lookup = e.rangeIssues
		}
		var err error
		if numbers, err = lookup(e, span.First, span.Last); err != nil {
			fmt.Fprintf(stderr, "bot-sessions %s: %v\n", s.name, err)
			return selection{}, 1, false
		}
	}
	what := s.what
	if what == "" {
		what = "issue"
	}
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
			fmt.Fprintf(stderr, "bot-sessions %s: %q names no %s\n", s.name, arg, what)
			return selection{}, 1, false
		}
		if len(inside) > largeRange {
			fmt.Fprintf(stderr, "bot-sessions %s: %s names %d issues, #%d to #%d\n", s.name, arg, len(inside), inside[0], inside[len(inside)-1])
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

// recordedRangeIssues lists the issue numbers of the recorded sessions from first
// to last. wait acts on recorded sessions only.
func (e *env) recordedRangeIssues(first, last int) ([]int, error) {
	records, err := e.loadSessions()
	if err != nil {
		return nil, err
	}
	var numbers []int
	for _, r := range records {
		if r.known() && r.Mode != "draft" && first <= r.Issue && r.Issue <= last && !slices.Contains(numbers, r.Issue) {
			numbers = append(numbers, r.Issue)
		}
	}
	slices.Sort(numbers)
	return numbers, nil
}

// planSessionCandidates lists each recorded plan session's issue, the
// candidates of approve, build and continue.
func planSessionCandidates(e *env) ([]candidate, error) {
	return recordCandidates(e, func(r sessionRecord) bool { return r.Mode == "plan" })
}

// recordCandidates lists each recorded session that keep accepts, by its
// issue or, for a draft session, its label, each once and in record order.
func recordCandidates(e *env, keep func(sessionRecord) bool) ([]candidate, error) {
	records, err := e.loadSessions()
	if err != nil {
		return nil, err
	}
	var cands []candidate
	for _, r := range records {
		if !r.known() || !keep(r) {
			continue
		}
		c := candidate{issue: r.Issue, text: r.Mode + " session"}
		if r.Mode == "draft" {
			c = candidate{label: r.label(), text: "draft session"}
		}
		if !slices.ContainsFunc(cands, func(o candidate) bool { return o.issue == c.issue && o.label == c.label }) {
			cands = append(cands, c)
		}
	}
	return cands, nil
}
