package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/spf13/cobra"
)

func newStartCmd() *cobra.Command {
	var opts startOptions
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(startSynopsis, "bot-sessions "),
		Short:       startSummary,
		Long:        startSummary + "\n\n" + startHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev", "claude", "wt", "tmux"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return runStart(opts, args, stdout, stderr)
		}),
	}
	flags := cmd.Flags()
	flags.StringVarP(&opts.mode, "mode", "m", "", "run this stage's command for each issue instead: plan, build, review, merge or end")
	flags.BoolVarP(&opts.all, "all", "a", false, "start every issue that bot-sessions status lists under \"Ready now\"")
	flags.BoolVarP(&opts.yes, "yes", "y", false, fmt.Sprintf("with --all, start more than %d sessions without asking, and skip the opt-in question", askAbove))
	flags.BoolVarP(&opts.dryRun, "dry-run", "n", false, "print the commands that start would run, and run none of them")
	return cmd
}

// askOptIn would print its question in every test of start. Tests replace
// it.
var askOptIn = offerOptIn

const startSummary = "run the next workflow step for each issue"

const startHelp = `Each N is an issue number, or a draft session's label, such as draft-1. For each issue, start uses the first rule that matches:

  1. The issue is closed and has recorded sessions: start runs bot-sessions end N.
  2. The issue is closed: start prints that the issue is done.
  3. One open pull request closes the issue, and its branch review is done and closed: start runs bot-sessions merge N.
  4. A ready build session is recorded, or an open pull request closes the issue and the issue has no recorded session: start runs bot-sessions review N.
  5. A plan session is recorded, and its plan is approved or saved: start runs bot-sessions build N.
  6. A session is recorded: start prints that the session is still in progress.
  7. The issue has open blockers or open sub-issues: start prints them.
  8. Otherwise, start runs bot-sessions plan N.

A session is ready as bot-sessions wait -h describes. For a draft session's label, start prints that the session is still in progress until it is ready, then runs bot-sessions plan N for each issue that the session filed.

With --mode, start runs the named stage's command for each issue. When the issue has a recorded session and the stage is plan, build or review, start runs bot-sessions restart --mode STAGE N instead.

start prints each command before it runs it. With --dry-run, start prints the commands and runs none of them.`

const startSynopsis = "bot-sessions start [--dry-run] [--yes] (--all | [--mode plan|build|review|merge|end] N... | draft-K...)"

const startUsage = "usage: " + startSynopsis

// startModes lists the stages that start --mode accepts.
var startModes = []string{"plan", "build", "review", "merge", "end"}

type startOptions struct {
	mode   string
	all    bool
	yes    bool
	dryRun bool
}

// askAbove is the most sessions that start --all opens without asking.
const askAbove = 5

func runStart(opts startOptions, args []string, stdout, stderr io.Writer) int {
	usage := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "bot-sessions start: "+format+"\n%s\n", append(a, startUsage)...)
		return 2
	}
	switch {
	case opts.mode != "" && !slices.Contains(startModes, opts.mode):
		return usage("--mode is %q; use plan, build, review, merge or end", opts.mode)
	case opts.mode != "" && opts.all:
		return usage("--all can't be used with --mode")
	case opts.yes && !opts.all:
		return usage("--yes needs --all")
	case opts.all && len(args) > 0:
		return usage("--all can't be used with numbers")
	case !opts.all && len(args) == 0:
		return usage("name at least one issue number or draft label, or use --all")
	}
	var numbers []int
	var labels []string
	for _, a := range args {
		n, err := strconv.Atoi(a)
		switch {
		case draftLabel.MatchString(a):
			if !slices.Contains(labels, a) {
				labels = append(labels, a)
			}
		case err != nil || n < 1:
			return usage("%q is neither an issue number nor a draft label such as draft-1", a)
		case !slices.Contains(numbers, n):
			numbers = append(numbers, n)
		}
	}
	if opts.mode != "" && len(labels) > 0 {
		return usage("--mode can't be used with a draft label")
	}
	if !preflight("start", stderr) {
		return 1
	}
	if opts.all {
		if err := startAll(context.Background(), "", opts.yes, stdout); err != nil {
			fmt.Fprintf(stderr, "bot-sessions start: %v\n", err)
			return 1
		}
		return 0
	}
	steps, ok := startSteps(numbers, labels, opts.mode, stderr)
	if !ok {
		return 1
	}
	return runSteps(steps, opts.dryRun, stdout, stderr)
}

// step is what start does for one issue or draft session: run the command
// args, or print note.
type step struct {
	args []string
	note string
}

// stageFacts is what start knows about one issue.
type stageFacts struct {
	open bool
	// openPRs are the open pull requests in this repository that close the
	// issue.
	openPRs []int
	// reviewPassed is whether the only open pull request's head has a
	// branch review that is done and closed.
	reviewPassed bool
	// records are the issue's recorded sessions of a known mode.
	records []sessionRecord
	// planReady is whether the plan session's plan is approved or saved.
	planReady bool
	// blockers are the issue's open blockers and those of its parents.
	blockers []string
	// subs are the issue's open sub-issues.
	subs []int
}

// nextStep applies start's rules, in order, to issue n.
func nextStep(n int, f stageFacts) step {
	num := strconv.Itoa(n)
	hasMode := func(mode string, ready bool) bool {
		return slices.ContainsFunc(f.records, func(r sessionRecord) bool { return r.Mode == mode && (r.Ready || !ready) })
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
	case len(f.records) > 0:
		return step{note: fmt.Sprintf("#%d's %s session is still in progress", n, f.records[0].Mode)}
	case len(f.blockers) > 0:
		return step{note: fmt.Sprintf("#%d is blocked by %s", n, strings.Join(f.blockers, ", "))}
	case len(f.subs) > 0:
		return step{note: fmt.Sprintf("#%d has open sub-issues: %s", n, refs(f.subs))}
	}
	return step{args: []string{"plan", num}}
}

// draftStep is the step for draft session r.
func draftStep(r sessionRecord) step {
	switch {
	case !r.Ready:
		return step{note: fmt.Sprintf("%s's draft session is still in progress", r.label())}
	case len(r.FiledIssues) == 0:
		return step{note: fmt.Sprintf("%s is ready, but its record names no filed issue; run %s for each issue that it filed", r.label(), selfCommand("plan", "N"))}
	}
	args := []string{"plan"}
	for _, n := range r.FiledIssues {
		args = append(args, strconv.Itoa(n))
	}
	return step{args: args}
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

// startSteps finds the step for each issue and draft label, or with mode
// the step that runs that stage. It reports each number that isn't an
// issue, and each label without a draft session, on stderr, and then ok is
// false.
func startSteps(numbers []int, labels []string, mode string, stderr io.Writer) (steps []step, ok bool) {
	fail := func(format string, a ...any) {
		fmt.Fprintf(stderr, "bot-sessions start: "+format+"\n", a...)
		ok = false
	}
	root, err := startRoot()
	if err != nil {
		fail("%v", err)
		return nil, false
	}
	records, err := loadSessions()
	if err != nil {
		fail("%v", err)
		return nil, false
	}
	ok = true
	var drafts []sessionRecord
	for _, l := range labels {
		i := slices.IndexFunc(records, func(r sessionRecord) bool { return r.Mode == "draft" && r.label() == l })
		if i < 0 {
			fail("%s has no recorded draft session", l)
			continue
		}
		drafts = append(drafts, records[i])
	}
	var facts map[int]stageFacts
	if len(numbers) > 0 {
		var missing []int
		var repo string
		facts, missing, repo, err = loadStageFacts(root, numbers, records)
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
	for _, n := range numbers {
		if mode != "" {
			steps = append(steps, modeStep(n, mode, facts[n]))
		} else {
			steps = append(steps, nextStep(n, facts[n]))
		}
	}
	for _, r := range drafts {
		steps = append(steps, draftStep(r))
	}
	return steps, true
}

// loadStageFacts reads what start needs about each issue from GitHub,
// roborev, the records and the plan files. missing lists the numbers that
// aren't issues in repo, the upstream repository as OWNER/NAME. When any
// number is missing, facts is nil.
func loadStageFacts(root string, numbers []int, records []sessionRecord) (facts map[int]stageFacts, missing []int, repo string, err error) {
	remote := upstreamRemote(root)
	host, repo, err := ghRepo(root, remote)
	if err != nil {
		return nil, nil, "", err
	}
	repo = strings.TrimPrefix(repo, host+"/")
	targets, err := fetchMergeTargets(root, remote, numbers)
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
	if len(missing) > 0 {
		return nil, missing, repo, nil
	}
	byNum := map[int]*item{}
	if anyOpen {
		work, err := loadRepo(context.Background(), root, remote)
		if err != nil {
			return nil, nil, repo, err
		}
		for _, it := range classify(work, func(int) (time.Time, bool) { return time.Time{}, false }, nil) {
			byNum[it.Number] = it
		}
	}
	facts = map[int]stageFacts{}
	for _, n := range numbers {
		t := targets[n]
		f := stageFacts{open: t.State == "OPEN", openPRs: t.OpenPRs}
		for _, r := range records {
			if r.Issue == n && r.known() && r.Mode != "draft" {
				f.records = append(f.records, r)
			}
		}
		it := byNum[n]
		if it != nil {
			f.blockers, f.subs = it.blockers, it.subs
		}
		if f.open && len(f.openPRs) == 1 {
			f.reviewPassed = branchReviewPassed(root, remote, f.openPRs[0])
		}
		if f.open && slices.ContainsFunc(f.records, func(r sessionRecord) bool { return r.Mode == "plan" }) {
			var changed time.Time
			if it != nil {
				changed = it.Changed()
			}
			if f.planReady, err = planReady(root, n, changed); err != nil {
				return nil, nil, repo, err
			}
		}
		facts[n] = f
	}
	return facts, nil, repo, nil
}

// errReported is a command's failure that the command already printed.
var errReported = errors.New("the command failed")

// runCommand runs one command that start prints. Tests replace it.
var runCommand func(args []string, stdout, stderr io.Writer) error

func init() {
	// An initializer would make runCommand depend on every command.
	runCommand = runStartCommand
}

// runStartCommand runs the bot-sessions command args in this process,
// which keeps the -C options and the working directory.
func runStartCommand(args []string, stdout, stderr io.Writer) error {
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
		return planSessions(numbers, true, stdout)
	case "build":
		return build(numbers, false, stdout)
	case "review":
		return review(numbers[0], stdout)
	case "merge":
		if merge(numbers, stdout, stderr) != 0 {
			return errReported
		}
		return nil
	case "end":
		return end(numbers, stdout)
	case "restart":
		return restart(numbers, mode, "", false, nil, stdout)
	}
	return fmt.Errorf("start can't run %s", args[0])
}

// runSteps prints each step and runs its command, unless dryRun is set. A
// failed command doesn't stop the steps that follow, and makes the exit
// code 1.
func runSteps(steps []step, dryRun bool, stdout, stderr io.Writer) int {
	code := 0
	for _, s := range steps {
		if s.note != "" {
			fmt.Fprintln(stdout, s.note)
			continue
		}
		fmt.Fprintln(stdout, selfCommand(s.args...))
		if dryRun {
			continue
		}
		if err := runCommand(s.args, stdout, stderr); err != nil {
			if !errors.Is(err, errReported) {
				fmt.Fprintf(stderr, "bot-sessions %s: %v\n", s.args[0], err)
			}
			code = 1
		}
	}
	return code
}

// startRoot returns the main worktree.
func startRoot() (string, error) {
	// Plan files are gitignored, so they live in the main worktree only.
	worktrees, err := git.WorktreePaths("")
	if err != nil {
		return "", err
	}
	return filepath.FromSlash(worktrees[0]), nil
}

// startAll starts every issue that bot-sessions status lists under "Ready
// now". It skips an issue with a recorded session, including a plan session
// that start N would replace, because --all only opens new sessions. It asks
// before it opens more than askAbove sessions, unless yes is set.
func startAll(ctx context.Context, mode string, yes bool, stdout io.Writer) error {
	root, err := startRoot()
	if err != nil {
		return err
	}
	items, err := status(ctx)
	if err != nil {
		return err
	}
	ready := readyNow(items)
	if len(ready) == 0 {
		fmt.Fprintln(stdout, "no issue is ready")
		return nil
	}
	records, err := loadSessions()
	if err != nil {
		return err
	}
	var issues []int
	for _, n := range ready {
		if i := slices.IndexFunc(records, func(r sessionRecord) bool { return r.Issue == n && r.known() }); i >= 0 {
			fmt.Fprintf(stdout, "skipping #%d: it has a %s session; end it or run %s\n", n, records[i].Mode, selfCommand("prune"))
			continue
		}
		issues = append(issues, n)
	}
	if len(issues) == 0 {
		return nil
	}
	if len(issues) > askAbove && !yes {
		// The preview leaves the messages to the start that follows.
		sessions, err := plannedSessions(root, issues, mode, io.Discard)
		if err != nil {
			return err
		}
		for _, s := range sessions {
			fmt.Fprintf(stdout, "#%d %s\n", s.issue, s.mode)
		}
		if !newConfirm(stdin, stdout)(fmt.Sprintf("Start %d sessions?", len(sessions))) {
			fmt.Fprintln(stdout, "started no session")
			return nil
		}
	}
	return start(issues, mode, !yes, stdout)
}

// start opens a session for each issue. With ask false, as under --yes, it
// skips the opt-in question.
func start(issues []int, mode string, ask bool, stdout io.Writer) error {
	root, err := startRoot()
	if err != nil {
		return err
	}
	sessions, err := plannedSessions(root, issues, mode, stdout)
	if err != nil {
		return err
	}
	records, err := loadSessions()
	if err != nil {
		return err
	}
	// Every check runs before a plan session closes, so a failed start
	// leaves it running.
	var plans []sessionRecord
	for _, s := range sessions {
		if r, ok := planToReplace(s, records); ok {
			plans = append(plans, r)
			continue
		}
		if err := checkWorktreePath(s, records); err != nil {
			return err
		}
	}
	if err := checkOutside(plans); err != nil {
		return err
	}
	return openNew(root, sessions, ask, func() error { return closePlanSessions(root, plans, stdout) }, stdout)
}

// plannedSessions picks each issue's mode: build when its plan file exists
// in root, the main worktree, and was saved after the issue last changed,
// plan otherwise, and mode for every issue when mode is set. Each session
// opens in its own worktree under root. Outside plan mode, an approved
// draft becomes the plan file first. A plan session leaves the draft and
// its approval as they are, because it may still revise the draft.
func plannedSessions(root string, issues []int, mode string, stdout io.Writer) ([]session, error) {
	repo := filepath.Base(root)
	saved := map[int]time.Time{}
	var withPlan []int
	for _, n := range issues {
		if mode != "plan" {
			if err := saveApproved(root, n, stdout); err != nil {
				return nil, err
			}
		}
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(planFile(n))))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		saved[n] = info.ModTime()
		withPlan = append(withPlan, n)
	}
	changed := map[int]time.Time{}
	// An explicit mode needs nothing from GitHub.
	if len(withPlan) > 0 && mode == "" {
		var err error
		if changed, err = fetchChanged(root, upstreamRemote(root), withPlan); err != nil {
			return nil, err
		}
	}
	var sessions []session
	for _, n := range issues {
		num := strconv.Itoa(n)
		t, ok := saved[n]
		current := ok && !t.Before(changed[n])
		m := mode
		switch {
		case m != "":
		case current:
			m = "build"
		default:
			m = "plan"
		}
		sessions = append(sessions, session{
			issue:   n,
			mode:    m,
			planned: ok,
			name:    fmt.Sprintf("%s/%s (%s)", repo, num, m),
			prompt:  m + " " + num,
			dir:     sessionDir(root, n),
		})
	}
	return sessions, nil
}
