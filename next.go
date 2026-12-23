package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

// addNextFlags makes root run the next workflow step for each issue that
// its arguments name.
func addNextFlags(root *cobra.Command, e *env) {
	var opts nextOptions
	root.Use = nextSynopsis
	root.Long = root.Short + "\n\n" + nextHelp + "\n\n" + autoHelp
	root.Annotations = withHandOff(toolsAnnotation("git", "gh", "roborev", "wt", "tmux"))
	root.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 || issuerange.IsArg(args[0]) {
			return nil
		}
		// Cobra sets the distance only for the suggestions it makes itself.
		if cmd.SuggestionsMinimumDistance <= 0 {
			cmd.SuggestionsMinimumDistance = 2
		}
		suggest := ""
		if s := cmd.SuggestionsFor(args[0]); len(s) > 0 {
			suggest = "\n\nDid you mean this?\n\t" + strings.Join(s, "\n\t") + "\n"
		}
		return fmt.Errorf("unknown command %q for %q%s", args[0], cmd.CommandPath(), suggest)
	}
	root.RunE = func(cmd *cobra.Command, args []string) error {
		// A command line without arguments or flags names nothing to act on.
		if len(args) == 0 && cmd.Flags().NFlag() == 0 {
			return cmd.Help()
		}
		return runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runNext(opts, args, stdout, stderr)
		})(cmd, args)
	}
	flags := root.Flags()
	flags.StringVarP(&opts.mode, "mode", "m", "", "run this stage's command for each issue instead: plan, build, review, merge or end")
	flags.BoolVarP(&opts.all, "all", "a", false, "run the next step for every open issue, every issue with a recorded session and every ready draft session")
	flags.BoolVarP(&opts.yes, "yes", "y", false, "with --all, run the commands without asking, and skip the opt-in question")
	flags.BoolVarP(&opts.dryRun, "dry-run", "n", false, "print the commands that bot-sessions would run, and run none of them")
	addKindFlags(flags, &opts.kinds)
	addAgentFlags(root, e)
	addAutoFlag(root, e, issueAutoHelp)
}

const nextHelp = selectionArgsHelp + " " + prClosesHelp + ` N may also be a draft session's label, such as draft-1. A hand-off command is the command that a session records to run in its tab after its turn ends. For each issue, bot-sessions N uses the first rule that matches:

  1. A session of the issue has a hand-off command, and its tab has stopped: it runs the hand-off command.
  2. A session of the issue has a hand-off command, and its tab still runs: it prints that the session hands off to that command after its turn.
  3. The issue is closed and has recorded sessions: it runs bot-sessions end N.
  4. The issue is closed: it prints that the issue is done.
  5. One open pull request closes the issue, and its branch reviews are done and closed: it runs bot-sessions merge N.
  6. A ready build session is recorded, or an open pull request closes the issue and the issue has no recorded session: it runs bot-sessions review N.
  7. A plan session is recorded, and its plan is approved or saved: it runs bot-sessions build N.
  8. A session is recorded: it prints that the session is still in progress.
  9. The issue has open blockers or open sub-issues: it prints them.
  10. The issue lacks the bot-sessions label: it prints that the issue lacks the label.
  11. The issue's plan is approved or saved after the issue's last change: it runs bot-sessions build N.
  12. Otherwise, it runs bot-sessions plan N.

A session is ready as bot-sessions wait -h describes. For a draft session's label, bot-sessions prints that the session is still in progress until it is ready, then uses the rules for each issue that the session filed. When the session is ready without filing an issue, bot-sessions prints that it filed no issue.

For a range of more than 10 numbers, bot-sessions N finds each issue's next step, then asks once before it runs the commands, when stdin is a terminal.

With --mode, bot-sessions runs the named stage's command for each issue. When the issue has a recorded session and the stage is plan, build or review, bot-sessions runs bot-sessions restart --mode STAGE N instead.

With --all, bot-sessions finds the next step for every open issue, every issue with a recorded session and every ready draft session. It prints the line for each issue without a command, lists each command, then asks once before it runs them.

bot-sessions prints each command before it runs it. With --dry-run, bot-sessions prints the commands and runs none of them.`

const nextSynopsis = "bot-sessions [--dry-run] [--yes] (--all | [--mode plan|build|review|merge|end] N... | draft-K...)"

const nextUsage = "usage: " + nextSynopsis

// nextModes lists the stages that --mode accepts.
var nextModes = []string{"plan", "build", "review", "merge", "end"}

type nextOptions struct {
	mode   string
	all    bool
	yes    bool
	dryRun bool
	kinds  kindFlags
}

func (e *env) runNext(opts nextOptions, args []string, stdout, stderr io.Writer) int {
	usage := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "bot-sessions: "+format+"\n%s\n", append(a, nextUsage)...)
		return 2
	}
	switch {
	case len(args) == 0 && !opts.all && opts.kinds.name() == "":
		return usage("name at least one issue number or range, or use --all")
	case opts.mode != "" && !slices.Contains(nextModes, opts.mode):
		return usage("--mode is %q; use plan, build, review, merge or end", opts.mode)
	case opts.mode != "" && opts.all:
		return usage("--all can't be used with --mode")
	case opts.yes && !opts.all:
		return usage("--yes needs --all")
	case opts.mode != "" && slices.ContainsFunc(args, issuerange.IsDraftLabel):
		return usage("--mode can't be used with a draft label")
	case e.autoSet && opts.all:
		return usage("--all can't be used with --auto")
	}
	sel, code, ok := e.selectIssues(actionSelector("", opts.kinds), opts.all, args, stdout, stderr)
	if !ok {
		return code
	}
	if sel.all {
		return e.nextAll(opts.yes, opts.dryRun, stdout, stderr)
	}
	steps, ok := e.issueSteps(sel.issues, sel.labels, opts.mode, stderr)
	if !ok {
		return 1
	}
	if sel.large && e.stdinIsTerminal() {
		commands := 0
		for _, s := range steps {
			if s.note == "" {
				commands++
			}
		}
		if commands > 0 && !newConfirm(e.stdin, stdout)(fmt.Sprintf("Continue %d sessions?", commands)) {
			fmt.Fprintln(stdout, "ran no command")
			return 0
		}
	}
	if !opts.dryRun {
		if err := e.writeAutoFiles(sel.issues); err != nil {
			fmt.Fprintf(stderr, "bot-sessions: %v\n", err)
			return 1
		}
	}
	return e.runSteps(steps, opts.dryRun, true, stdout, stderr)
}

// step is what bot-sessions N does for one issue or draft session: run the
// command args, or print note. handOff is the worktree of the session that
// recorded args as its hand-off command.
type step struct {
	agents []string
	issue  int
	agent  string
	// mode is the step of the session that the command opens, or "" when
	// it opens none or the hand-off decides.
	mode string
	// flagged is set when a command's flags chose agent.
	flagged bool
	saved   string
	pending []string
	preview string
	args    []string
	note    string
	handOff string
}

// stageFacts is what bot-sessions N knows about one issue.
type stageFacts struct {
	open bool
	// openPRs are the open pull requests in this repository that close the
	// issue.
	openPRs []int
	// reviewPassed is whether both branch reviews of the only open pull
	// request's head are done and closed.
	reviewPassed bool
	// records are the issue's recorded sessions of a known mode.
	records []session.Session
	// handOffs are the recorded sessions whose hand-off command names the
	// issue, and the issue's own sessions with a hand-off command.
	handOffs []session.Session
	// planReady is whether the issue's plan is approved or saved, and
	// planStale whether that happened before the issue last changed. Both
	// cover a recorded plan session and an issue without a recorded
	// session.
	planReady, planStale bool
	// blockers are the issue's open blockers and those of its parents.
	blockers []string
	// subs are the issue's open sub-issues.
	subs []int
	// labeled is whether the issue has gh.ReadyLabel.
	labeled bool
}

// nextStep applies bot-sessions N's rules, in order, to issue n.
func (e *env) nextStep(n int, f stageFacts) step {
	num := strconv.Itoa(n)
	hasMode := func(mode string, ready bool) bool {
		return slices.ContainsFunc(f.records, func(r session.Session) bool { return r.Mode == mode && (r.Ready() || !ready) })
	}
	for _, r := range f.handOffs {
		// The process that closes the session runs or drops the command.
		if r.Closing() {
			continue
		}
		if !e.sessionRunning(r) {
			return step{args: r.Next(), handOff: r.Worktree}
		}
		return step{note: fmt.Sprintf("%s's %s session hands off to %s after its turn", r.Label(), r.Mode, quoteWords(append([]string{"bot-sessions"}, r.Next()...)))}
	}
	switch {
	case !f.open && len(f.records) > 0:
		return step{args: []string{"end", num}}
	case !f.open:
		return step{note: fmt.Sprintf("#%d is done", n)}
	case len(f.openPRs) == 1 && f.reviewPassed:
		return step{args: []string{"merge", num}}
	case hasMode("build", true), len(f.openPRs) > 0 && len(f.records) == 0:
		return step{args: []string{"review", num}}
	case hasMode("plan", false) && f.planReady:
		return step{args: []string{"build", num}}
	case hasMode("plan", false) && f.planStale:
		return step{note: fmt.Sprintf("#%d changed after its plan was approved; run %s", n, e.selfCommand("restart", "--mode", "plan", num))}
	case len(f.records) > 0:
		return step{note: fmt.Sprintf("#%d's %s session is still in progress", n, f.records[0].Mode)}
	case len(f.blockers) > 0:
		return step{note: fmt.Sprintf("#%d is blocked by %s", n, strings.Join(f.blockers, ", "))}
	case len(f.subs) > 0:
		return step{note: fmt.Sprintf("#%d has open sub-issues: %s", n, refs(f.subs))}
	case !f.labeled:
		return step{note: fmt.Sprintf("#%d lacks the %s label", n, gh.ReadyLabel)}
	case f.planReady:
		return step{args: []string{"build", num}}
	}
	return step{args: []string{"plan", num}}
}

// waiting reports whether nextStep stops at the issue's open blockers or
// open sub-issues.
func waiting(f stageFacts) bool {
	return f.open && len(f.records) == 0 && len(f.handOffs) == 0 && len(f.openPRs) == 0 && (len(f.blockers) > 0 || len(f.subs) > 0)
}

// draftIssues returns the issues that draft session r filed, or the note
// that says why bot-sessions can't plan them yet. A ready session that filed
// nothing returns neither.
func (e *env) draftIssues(r session.Session) (filed []int, note string) {
	d := session.Draft{Session: &r}
	filed = d.FiledIssues()
	switch {
	case !r.Ready():
		return nil, fmt.Sprintf("%s's draft session is still in progress", r.Label())
	case !d.Filed():
		return nil, ""
	case len(filed) == 0:
		return nil, fmt.Sprintf("%s is ready, but its record names no filed issue; run %s for each issue that it filed", r.Label(), e.selfCommand("N"))
	}
	return filed, ""
}

// modeStep is the step that runs stage mode's command for issue n. An issue
// with a recorded session restarts it in plan, build and review.
func modeStep(n int, mode string, f stageFacts) step {
	num := strconv.Itoa(n)
	if len(f.records) > 0 && mode != "merge" && mode != "end" {
		return step{args: []string{"restart", "--mode", mode, num}}
	}
	return step{args: []string{mode, num}}
}

// nextAll runs the next step for every open issue, every issue with a
// recorded session and every ready draft session. It lists the commands
// and asks once before it runs them, unless yes is set. With yes, it skips
// the opt-in question too.
func (e *env) nextAll(yes, dryRun bool, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "bot-sessions: %v\n", err)
		return 1
	}
	root, err := e.startRoot()
	if err != nil {
		return fail(err)
	}
	records, err := e.loadSessions()
	if err != nil {
		return fail(err)
	}
	steps, _, err := e.nextSteps(root, records)
	if err != nil {
		return fail(err)
	}
	// A draft session's open issues are among the open issues.
	for _, r := range records {
		if _, note := e.draftIssues(r); !r.HasIssue() && r.Ready() && note != "" {
			steps = append(steps, step{note: note})
		}
	}
	var commands []step
	for _, s := range steps {
		if s.note != "" {
			fmt.Fprintln(stdout, s.note)
		} else {
			commands = append(commands, s)
		}
	}
	steps = commands
	if len(steps) == 0 {
		fmt.Fprintln(stdout, "no issue has a next step")
		return 0
	}
	if err := e.prepareSteps(steps); err != nil {
		return fail(err)
	}
	for _, s := range steps {
		fmt.Fprintln(stdout, e.stepLine(s, dryRun))
	}
	if dryRun {
		return 0
	}
	if !yes && !newConfirm(e.stdin, stdout)(fmt.Sprintf("Run %d commands?", len(steps))) {
		fmt.Fprintln(stdout, "ran no command")
		return 0
	}
	return e.runSteps(steps, false, !yes, stdout, stderr)
}

// nextSteps finds the next step for every open issue and every issue with a
// recorded session, and returns each step with its issue.
func (e *env) nextSteps(root string, records []session.Session) (steps []step, issues []int, err error) {
	work, err := e.loadRepo(e, context.Background(), root, e.upstreamRemote(root))
	if err != nil {
		return nil, nil, err
	}
	var numbers []int
	for _, is := range work.Issues {
		numbers = append(numbers, is.Number)
	}
	for _, r := range records {
		if r.Known() && r.HasIssue() {
			numbers = append(numbers, r.Issue)
		}
	}
	slices.Sort(numbers)
	numbers = slices.Compact(numbers)
	if len(numbers) == 0 {
		return nil, nil, nil
	}
	facts, missing, _, err := e.loadStageFacts(root, numbers, records, &work)
	if err != nil {
		return nil, nil, err
	}
	if err := e.resolveAgents(records, nil, ""); err != nil {
		return nil, nil, err
	}
	var handOffs []string
	for _, n := range numbers {
		if slices.Contains(missing, n) {
			continue
		}
		if s, ok := newStep(e.nextStep(n, facts[n]), &handOffs); ok {
			s.issue = n
			steps = append(steps, s)
			issues = append(issues, n)
		}
	}
	return steps, issues, nil
}

// nextCandidates lists each issue for which bot-sessions --all finds a command,
// with the command. A ready draft session's issues are among them.
func (e *env) nextCandidates() ([]candidate, error) {
	return e.stepCandidates(func(step) bool { return true })
}

// stepCandidates lists each issue whose next step runs a command that keep
// accepts, with the command.
func (e *env) stepCandidates(keep func(step) bool) ([]candidate, error) {
	root, err := e.startRoot()
	if err != nil {
		return nil, err
	}
	records, err := e.loadSessions()
	if err != nil {
		return nil, err
	}
	steps, issues, err := e.nextSteps(root, records)
	if err != nil {
		return nil, err
	}
	var cands []candidate
	for i, s := range steps {
		if s.note == "" && keep(s) {
			cands = append(cands, candidate{issue: issues[i], text: e.stepLine(s, false)})
		}
	}
	return cands, nil
}

// issueSteps finds the step for each issue and draft label, or with mode
// the step that runs that stage. It reports each number that isn't an
// issue, and each label without a draft session, on stderr, and then ok is
// false.
func (e *env) issueSteps(numbers []int, labels []string, mode string, stderr io.Writer) (steps []step, ok bool) {
	fail := func(format string, a ...any) {
		fmt.Fprintf(stderr, "bot-sessions: "+format+"\n", a...)
		ok = false
	}
	root, err := e.startRoot()
	if err != nil {
		fail("%v", err)
		return nil, false
	}
	records, err := e.loadSessions()
	if err != nil {
		fail("%v", err)
		return nil, false
	}
	ok = true
	// A draft session's issues go through the rules as named numbers.
	var notes []step
	for _, l := range labels {
		i := slices.IndexFunc(records, func(r session.Session) bool { return !r.HasIssue() && r.Label() == l })
		if i < 0 {
			fail("%s has no recorded draft session", l)
			continue
		}
		filed, note := e.draftIssues(records[i])
		if note == "" && len(filed) == 0 {
			note = l + " filed no issue"
		}
		if note != "" {
			notes = append(notes, step{note: note})
		}
		for _, n := range filed {
			if !slices.Contains(numbers, n) {
				numbers = append(numbers, n)
			}
		}
	}
	var facts map[int]stageFacts
	if len(numbers) > 0 {
		var missing []int
		var repo string
		facts, missing, repo, err = e.loadStageFacts(root, numbers, records, nil)
		if err != nil {
			fail("%v", err)
			return nil, false
		}
		for _, n := range missing {
			fail("#%d isn't an issue in %s", n, repo)
		}
	}
	if !ok {
		return nil, false
	}
	if err := e.resolveAgents(records, nil, ""); err != nil {
		fail("%v", err)
		return nil, false
	}
	var handOffs []string
	for _, n := range numbers {
		if mode != "" {
			s := modeStep(n, mode, facts[n])
			s.issue = n
			steps = append(steps, s)
		} else if s, ok := newStep(e.nextStep(n, facts[n]), &handOffs); ok {
			s.issue = n
			steps = append(steps, s)
		}
	}
	return append(steps, notes...), true
}

// newStep reports false for a hand-off step whose session is in handOffs,
// because the session's command names several issues and runs once. It adds
// the session of every other hand-off step to handOffs.
func newStep(s step, handOffs *[]string) (step, bool) {
	if s.handOff == "" {
		return s, true
	}
	if slices.Contains(*handOffs, s.handOff) {
		return s, false
	}
	*handOffs = append(*handOffs, s.handOff)
	return s, true
}

// loadStageFacts reads what bot-sessions N needs about each issue from GitHub,
// roborev, the records and the plan files. work holds the repository's open
// issues, or is nil to load them. missing lists the numbers that aren't
// issues in repo, the upstream repository as OWNER/NAME, and facts leaves
// them out.
func (e *env) loadStageFacts(root string, numbers []int, records []session.Session, work *gh.Repo) (facts map[int]stageFacts, missing []int, repo string, err error) {
	remote := e.upstreamRemote(root)
	host, repo, err := e.ghRepo(e, root, remote)
	if err != nil {
		return nil, nil, "", err
	}
	repo = strings.TrimPrefix(repo, host+"/")
	targets, err := e.fetchMergeTargets(e, root, remote, numbers)
	if err != nil {
		return nil, nil, repo, err
	}
	anyOpen := false
	for _, n := range numbers {
		t, found := targets[n]
		switch {
		case !found || t.IsPR:
			missing = append(missing, n)
		case t.State == "OPEN":
			anyOpen = true
		}
	}
	byNum := map[int]*item{}
	if anyOpen && work == nil {
		loaded, err := e.loadRepo(e, context.Background(), root, remote)
		if err != nil {
			return nil, nil, repo, err
		}
		work = &loaded
	}
	if anyOpen {
		for _, it := range classify(*work, func(int) (time.Time, bool) { return time.Time{}, false }, nil) {
			byNum[it.Number] = it
		}
	}
	facts = map[int]stageFacts{}
	for _, n := range numbers {
		if slices.Contains(missing, n) {
			continue
		}
		t := targets[n]
		f := stageFacts{open: t.State == "OPEN", openPRs: t.OpenPRs}
		for _, r := range records {
			if r.Issue == n && r.Known() && r.HasIssue() {
				f.records = append(f.records, r)
			}
			if next := r.Next(); len(next) > 0 && r.Known() && !slices.Contains(e.resolvedHandOffs, r.Worktree) && (r.Issue == n && r.HasIssue() || slices.Contains(stepWords(next), strconv.Itoa(n))) {
				f.handOffs = append(f.handOffs, r)
			}
		}
		it := byNum[n]
		if it != nil {
			f.blockers, f.subs, f.labeled = it.blockers, it.subs, it.labeled
		}
		if f.open && len(f.openPRs) == 1 {
			f.reviewPassed = e.branchReviewPassed(e, root, remote, f.openPRs[0])
		}
		if i := slices.IndexFunc(f.records, func(r session.Session) bool { return r.Mode == "plan" }); f.open && (i >= 0 || len(f.records) == 0) {
			var changed time.Time
			if it != nil {
				changed = it.Changed()
			}
			if f.planReady, f.planStale, err = planReady(root, n, changed); err != nil {
				return nil, nil, repo, err
			}
			// A plan session that started after the change is revising the
			// plan already.
			if i >= 0 {
				f.planStale = f.planStale && f.records[i].Started.Before(changed)
			}
		}
		facts[n] = f
	}
	return facts, missing, repo, nil
}

// errReported is a command's failure that the command already printed.
var errReported = errors.New("the command failed")

// runStepCommand runs s's bot-sessions command in this process, which
// keeps the -C options and the working directory.
func (e *env) runStepCommand(s step, ask bool, stdout, stderr io.Writer) error {
	if s.handOff != "" {
		return e.runHandOff(s, ask, stdout, stderr)
	}
	args := s.args
	// A session that hands off runs this step's command again after its
	// turn ends. bot-sessions N's own command line would take the step again from
	// the beginning, and build would then find no draft to approve.
	old := e.runArgs
	e.runArgs = e.withAgentArgs(args)
	defer func() { e.runArgs = old }()
	words, mode := args[1:], ""
	if args[0] == "restart" {
		// restart --mode STAGE N
		words, mode = args[3:], args[2]
	}
	var numbers []int
	for _, a := range words {
		n, err := strconv.Atoi(a)
		if err != nil {
			return fmt.Errorf("%q is not an issue number", a)
		}
		numbers = append(numbers, n)
	}
	switch args[0] {
	case "plan":
		return e.planSessions(numbers, ask, stdout)
	case "build":
		return e.build(numbers, false, ask, nil, stdout)
	case "review":
		return e.openReviewSessions(numbers, nil, stdout)
	case "merge":
		if e.merge(numbers, nil, stdout, stderr) != 0 {
			return errReported
		}
		return nil
	case "end":
		return e.end(issueTargets(numbers), stdout)
	case "restart":
		return e.restart(numbers, mode, "", false, nil, stdout)
	}
	return fmt.Errorf("bot-sessions can't run %s", args[0])
}

// runHandOff runs a stopped session's hand-off command in the main worktree,
// as the session's wrapper would have. It first clears the command from the
// record, so that two runs of bot-sessions N can't both run it. With ask false,
// the command skips the opt-in question.
func (e *env) runHandOff(s step, ask bool, stdout, stderr io.Writer) error {
	root, err := e.startRoot()
	if err != nil {
		return err
	}
	taken, err := e.takeStoppedNext(s.handOff, s.args)
	if err != nil {
		return err
	}
	if !taken {
		return fmt.Errorf("the session in %s no longer waits to run this command", s.handOff)
	}
	run := *e
	if !ask {
		run.askOptIn = func(*env, string, agent.Agent, io.Writer) error { return nil }
	}
	run.handOffAgent = s.saved
	run.handOffArgsOnly = !e.argsSet && s.saved != ""
	if run.run(append([]string{"-C", root}, s.pending...), stdout, stderr) != 0 {
		return errReported
	}
	return nil
}

func (e *env) prepareSteps(steps []step) error {
	for i := range steps {
		s := &steps[i]
		if s.handOff != "" && s.pending == nil {
			s.pending = s.args
		}
		if !launches(s.args) || s.agent != "" {
			continue
		}
		s.mode = stepMode(s.args)
		c, flagged, err := e.sessionChoice(s.issue, s.mode)
		if err != nil {
			return err
		}
		s.agent, s.flagged = c.Agent, flagged
		if s.handOff != "" {
			if err := e.prepareHandOff(s); err != nil {
				return err
			}
		}
		if s.agent == "" {
			continue
		}
		if err := validateAgent(s.agent); err != nil {
			return err
		}
	}
	return nil
}

func (e *env) stepLine(s step, preview bool) string {
	run := *e
	args := s.args
	if s.handOff != "" {
		if s.pending != nil {
			args = s.pending
		}
		if preview && s.preview != "" {
			return s.preview
		}
	} else {
		if preview {
			run.agent = s.agent
		}
		args = run.withAgentArgs(args)
	}
	return e.selfCommand(quoteWords(args))
}

// runSteps prints each step and runs its command, unless dryRun is set.
// With ask false, plan and build skip the opt-in question. A failed command doesn't
// stop the steps that follow, and makes the exit code 1.
func (e *env) runSteps(steps []step, dryRun, ask bool, stdout, stderr io.Writer) int {
	if err := e.prepareSteps(steps); err != nil {
		fmt.Fprintf(stderr, "bot-sessions: %v\n", err)
		return 1
	}
	if e.approved != nil {
		var commands []string
		check := *e
		check.callerDirs = nil
		for _, s := range steps {
			if s.note == "" {
				commands = append(commands, check.stepLine(s, true))
			}
		}
		want := e.approved.Targets.Steps
		if len(commands) != len(want) {
			fmt.Fprintln(stderr, broker.ErrChanged)
			return 1
		}
		for i, line := range commands {
			if line != want[i].Prompt {
				fmt.Fprintln(stderr, broker.ErrChanged)
				return 1
			}
		}
	}
	if !dryRun {
		var agents []string
		for _, s := range steps {
			if s.agent != "" && launches(s.args) {
				agents = append(agents, s.agent)
				agents = append(agents, s.agents...)
			}
		}
		if err := e.requireAgents(agents...); err != nil {
			fmt.Fprintf(stderr, "bot-sessions: %v\n", err)
			return 1
		}
	}
	// A hand-off that runs bot-sessions N again joins this batch, and the
	// outer bot-sessions N waits for its sessions.
	var batch *launchBatch
	if e.batch == nil && !dryRun {
		batch = &launchBatch{}
		e.batch = batch
		defer func() { e.batch = nil }()
	}
	code, index := 0, 0
	for _, s := range steps {
		if s.note != "" {
			fmt.Fprintln(stdout, s.note)
			continue
		}
		fmt.Fprintln(stdout, e.stepLine(s, dryRun))
		if dryRun {
			continue
		}
		run := *e
		if e.approved != nil {
			run.approved = &e.approved.Targets.Steps[index]
			index++
		}
		if run.handOffArgsOnly && s.agent != run.handOffAgent {
			run.text, run.extra = "", nil
		}
		// A step whose agent comes from its default or the issue's last
		// choice keeps the model and effort that its command looks up.
		if s.flagged || e.agent != "" {
			run.agent = s.agent
		}
		if run.batch != nil {
			run.batch.prefix = stepPrefix(s.args)
		}
		if err := run.runCommand(&run, s, ask, stdout, stderr); err != nil {
			if !errors.Is(err, errReported) {
				fmt.Fprintf(stderr, "%s: %v\n", stepPrefix(s.args), err)
			}
			code = 1
		}
	}
	if batch != nil && !batch.wait(e, stderr) {
		code = 1
	}
	return code
}

// stepMode is the mode of the session that a step's command opens: plan,
// build or review, restart's --mode, or plan for replan. It is "" for any
// other command and for a hand-off to bot-sessions N.
func stepMode(args []string) string {
	switch {
	case len(args) == 0:
		return ""
	case args[0] == "plan" || args[0] == "build" || args[0] == "review":
		return args[0]
	case args[0] == "replan":
		return "plan"
	case args[0] == "restart" && len(args) > 2 && args[1] == "--mode":
		return args[2]
	}
	return ""
}

// stepWords is args without the subcommand's name, when args name one.
func stepWords(args []string) []string {
	if stepPrefix(args) == "bot-sessions" {
		return args
	}
	return args[1:]
}

// stepPrefix is the command that a step's error names: the subcommand that
// args run, or the root command for a hand-off such as 42 or --mode plan 42.
func stepPrefix(args []string) string {
	if strings.HasPrefix(args[0], "-") || issuerange.IsArg(args[0]) {
		return "bot-sessions"
	}
	return "bot-sessions " + args[0]
}

// startRoot returns the main worktree. Plan files are gitignored, so they
// live in the main worktree only.
func (e *env) startRoot() (string, error) {
	worktrees, err := e.git.WorktreePaths(e.dir)
	if err != nil {
		return "", err
	}
	return filepath.FromSlash(worktrees[0]), nil
}
