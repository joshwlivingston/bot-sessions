package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/joshwlivingston/bot-sessions/internal/codex"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func newBuildCmd(e *env) *cobra.Command {
	var all bool
	var kinds kindFlags
	const summary = "approve the plan and open the build session for each named issue, or for every plan session with --all"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(buildSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + buildHelp + "\n\n" + autoHelp,
		Annotations: withHandOff(toolsAnnotation("git", "gh", "roborev", "tmux")),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runBuild(all, kinds, args, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "approve and continue every recorded plan session")
	addKindFlags(cmd.Flags(), &kinds)
	addAgentFlags(cmd, e)
	addAutoFlag(cmd, e, issueAutoHelp)
	return cmd
}

const buildSynopsis = "bot-sessions build (--all | N...)"

const buildHelp = selectionHelp + " " + prClosesHelp + " --all names every recorded plan session. build runs bot-sessions approve on the named issues, then opens a build session for each issue that approve accepted. approve refuses a draft that differs from the rendering of plans/N.json, and build refuses a saved plans/N.md that differs from it. Run inside the plan session that it replaces, build approves the plan, waits for the session's turn to end, ends the session, and then runs bot-sessions N in the session's tab. For an issue without a recorded session, build opens a build session when plans/N.md is saved after the issue's last change."

const buildUsage = "usage: " + buildSynopsis

func (e *env) runBuild(all bool, kinds kindFlags, args []string, stdout, stderr io.Writer) int {
	sel, code, ok := e.selectIssues(planSelector("build", buildUsage, kinds), all, args, stdout, stderr)
	if !ok {
		return code
	}
	issues, all := sel.issues, sel.all
	if err := e.build(issues, all, true, sel.lookupErr, stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions build: %v\n", err)
		return 1
	}
	return 0
}

// build approves the plan of each issue's plan session, or of every plan
// session with all, and opens the build sessions. It also opens a build
// session for a named issue without a recorded session whose saved plan is
// current. With ask false, it skips the opt-in question. earlier is an error
// from before build, which it reports with its own.
func (e *env) build(issues []int, all, ask bool, earlier error, stdout io.Writer) error {
	records, err := e.loadSessions()
	if err != nil {
		return errors.Join(earlier, err)
	}
	// An issue without a recorded session has no draft to approve, and
	// readyToBuild checks its saved plan.
	isRecorded := func(n int) bool {
		return slices.ContainsFunc(records, func(r session.Session) bool { return r.Issue == n })
	}
	recorded := slices.DeleteFunc(slices.Clone(issues), func(n int) bool { return !isRecorded(n) })
	if unrecorded := slices.DeleteFunc(slices.Clone(issues), isRecorded); len(unrecorded) > 0 {
		// approve does both for the recorded issues.
		if err := e.resolveAgents(records, unrecorded, "build"); err != nil {
			return errors.Join(earlier, err)
		}
		if err := e.writeAutoFiles(unrecorded); err != nil {
			return errors.Join(earlier, err)
		}
	}
	var missing []int
	if all || len(recorded) > 0 {
		if missing, err = e.approve(recorded, all, false, stdout); err != nil {
			return errors.Join(earlier, err)
		}
	}
	// approve already reported each issue without a plan session.
	issues = slices.DeleteFunc(issues, func(n int) bool { return slices.Contains(missing, n) })
	if !all && len(issues) == 0 {
		return earlier
	}
	return e.startBuildSessions(issues, all, ask, earlier, stdout)
}

// startBuildSessions opens a build session for each recorded plan session
// whose plan file is saved and current, among the named issues or, with all,
// among every recorded plan session. A named issue without a recorded
// session gets a build session when its saved plan is current. A plan
// session that another process is closing stays as it is. With ask false,
// it skips the opt-in question. earlier is an error from before
// startBuildSessions, which it reports with its own.
func (e *env) startBuildSessions(issues []int, all, ask bool, earlier error, stdout io.Writer) error {
	ready, onBranch, err := e.readyToBuild(issues, all, stdout)
	if err != nil {
		return errors.Join(earlier, err)
	}
	if len(ready)+len(onBranch) == 0 {
		fmt.Fprintln(stdout, "no plan session is ready to continue")
		return earlier
	}
	errs := []error{earlier}
	if all {
		// bot-sessions --all, as a hand-off command, would run the next step of
		// every issue instead of only these plan sessions'.
		words := []string{"build"}
		for _, n := range slices.Sorted(slices.Values(append(slices.Clone(ready), onBranch...))) {
			words = append(words, strconv.Itoa(n))
		}
		old := e.runArgs
		e.runArgs = e.withAgentArgs(words)
		defer func() { e.runArgs = old }()
	}
	if len(ready) > 0 {
		handedOff, err := e.openBuildSessions(ready, ask, stdout)
		// The recorded command does the rest after the session's turn
		// ends.
		if handedOff {
			return errors.Join(errs...)
		}
		errs = append(errs, err)
	}
	// A plan session on a branch came from restart, and its worktree holds
	// the build work. openBuildSessions would remove that worktree. restart keeps it,
	// and goes last because it may end the session that continue runs in.
	if len(onBranch) > 0 {
		return e.restart(onBranch, "build", "", false, errors.Join(errs...), stdout)
	}
	return errors.Join(errs...)
}

// readyToBuild returns the issues whose plan sessions continue: ready
// ones in a detached worktree, and onBranch ones in a worktree on a branch.
// A named issue without a recorded plan or build session is ready when its
// plan is saved or approved in root and current.
func (e *env) readyToBuild(issues []int, all bool, stdout io.Writer) (ready, onBranch []int, err error) {
	root, err := e.startRoot()
	if err != nil {
		return nil, nil, err
	}
	records, err := e.loadSessions()
	if err != nil {
		return nil, nil, err
	}
	isCandidate := func(r session.Session) bool { return r.Mode == "plan" && !r.Closing() }
	var candidates []int
	add := func(r session.Session) {
		if slices.Contains(candidates, r.Issue) {
			return
		}
		// build replaces only a plan session in the issue's own worktree.
		if dir := session.IssueDir(root, r.Issue); !e.samePath(r.Worktree, dir) {
			fmt.Fprintf(stdout, "#%d's plan session runs in %s instead of %s; end it, then run %s\n", r.Issue, r.Worktree, dir, e.selfCommand(strconv.Itoa(r.Issue)))
			return
		}
		candidates = append(candidates, r.Issue)
	}
	if all {
		for _, r := range records {
			if isCandidate(r) {
				add(r)
			}
		}
	}
	for _, n := range issues {
		if i := slices.IndexFunc(records, func(r session.Session) bool { return r.Issue == n && isCandidate(r) }); i >= 0 {
			add(records[i])
			continue
		}
		switch {
		case slices.ContainsFunc(records, func(r session.Session) bool { return r.Issue == n && r.Mode == "build" }):
			fmt.Fprintf(stdout, "#%d has a build session\n", n)
		case slices.ContainsFunc(records, func(r session.Session) bool { return r.Issue == n && r.Mode == "plan" }):
			fmt.Fprintf(stdout, "#%d's plan session is closing\n", n)
		default:
			saved, err := savedPlan(root, n)
			if err != nil {
				return nil, nil, err
			}
			if !saved {
				fmt.Fprintf(stdout, "#%d has no recorded plan session or saved plan\n", n)
			} else if !slices.Contains(candidates, n) {
				candidates = append(candidates, n)
			}
		}
	}
	planned, current, refused, err := e.planCurrent(root, candidates, stdout)
	if err != nil {
		return nil, nil, err
	}
	for _, n := range candidates {
		branch := false
		if current[n] {
			if branch, err = e.hasBranch(session.IssueDir(root, n)); err != nil {
				num := strconv.Itoa(n)
				fmt.Fprintf(stdout, "#%d stays in planning: %v; run %s, then %s\n", n, err, e.selfCommand("end", num), e.selfCommand(num))
				continue
			}
		}
		switch {
		case branch:
			onBranch = append(onBranch, n)
		case current[n]:
			ready = append(ready, n)
		case refused[n]:
		case !planned[n]:
			fmt.Fprintf(stdout, "#%d is still planning: %s is missing\n", n, planFile(n))
		default:
			fmt.Fprintf(stdout, "#%d is still planning: its plan is older than the issue's last change\n", n)
		}
	}
	return ready, onBranch, nil
}

// savedPlan reports whether issue n's plan file or approval exists in root,
// the main worktree.
func savedPlan(root string, n int) (bool, error) {
	for _, rel := range []string{planFile(n), approvalFile(n)} {
		_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}

// planCurrent saves each issue's approved draft as its plan file. planned
// holds the issues whose plan file exists in root, the main worktree, and
// current holds those whose plan file was saved after the issue last
// changed. refused holds the issues whose plan file differs from the
// rendering of their plan form, which planCurrent reports.
func (e *env) planCurrent(root string, issues []int, stdout io.Writer) (planned, current, refused map[int]bool, err error) {
	saved := map[int]time.Time{}
	refused = map[int]bool{}
	var withPlan []int
	for _, n := range issues {
		if err := e.saveApproved(root, n, stdout); err != nil {
			return nil, nil, nil, err
		}
		path := filepath.Join(root, filepath.FromSlash(planFile(n)))
		info, err := os.Stat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, nil, err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, nil, err
		}
		var pathErr *fs.PathError
		if err := checkRendered(root, n, planFile(n), data); errors.As(err, &pathErr) && !errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil, err
		} else if err != nil {
			fmt.Fprintf(stdout, "#%d is still planning: %v\n", n, err)
			refused[n] = true
			continue
		}
		saved[n] = info.ModTime()
		withPlan = append(withPlan, n)
	}
	planned, current = map[int]bool{}, map[int]bool{}
	if len(withPlan) == 0 {
		return planned, current, refused, nil
	}
	changed, err := e.fetchChanged(e, root, e.upstreamRemote(root), withPlan)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, n := range withPlan {
		planned[n] = true
		current[n] = !saved[n].Before(changed[n])
	}
	return planned, current, refused, nil
}

// openBuildSessions opens a build session for each issue, whose plan is
// saved and current, and closes the issue's plan session in the same
// worktree. Every check runs before a plan session closes, so a failure
// leaves it running. With ask false, it skips the opt-in question.
// handedOff is true when openBuildSessions runs inside a ready session,
// whose tab runs the whole command again after the session's turn ends.
func (e *env) openBuildSessions(issues []int, ask bool, stdout io.Writer) (handedOff bool, err error) {
	root, err := e.startRoot()
	if err != nil {
		return false, err
	}
	records, err := e.loadSessions()
	if err != nil {
		return false, err
	}
	sessions := make([]opening, len(issues))
	var plans []session.Session
	for i, n := range issues {
		sessions[i] = opening{Session: session.New(root, n, "build")}
		if r, ok := e.planToReplace(sessions[i], records); ok {
			plans = append(plans, r)
			continue
		}
		if err := e.checkWorktreePath(sessions[i], records); err != nil {
			return false, err
		}
	}
	if ok, err := e.handOff(stdout); ok || err != nil {
		return ok, err
	}
	if err := e.checkOutside(plans, issues); err != nil {
		return false, err
	}
	return false, e.openNew(root, sessions, ask, func() error {
		if err := e.closePlanSessions(root, plans, stdout); err != nil {
			return err
		}
		for _, n := range issues {
			if err := removePRDraft(root, n); err != nil {
				return err
			}
		}
		return nil
	}, stdout)
}

// hasBranch reports whether worktree has a branch checked out. bot-sessions
// creates each worktree detached. Any other git failure is an error, so a
// worktree that holds build work is never taken for a detached one.
func (e *env) hasBranch(worktree string) (bool, error) {
	// build creates a missing worktree again.
	if _, err := os.Stat(worktree); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	// A failed removal leaves an empty folder, which holds no work. Closing
	// the plan session removes it.
	if entries, err := os.ReadDir(worktree); err == nil && len(entries) == 0 {
		return false, nil
	}
	// Without its .git entry, git in the folder reads the main worktree.
	if _, err := os.Lstat(filepath.Join(worktree, ".git")); err != nil {
		return false, fmt.Errorf("%s lacks a readable .git entry: %v", worktree, err)
	}
	out, err := e.git.Cmd(worktree, "symbolic-ref", "-q", "HEAD").CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return false, nil
	}
	return false, fmt.Errorf("git symbolic-ref HEAD in %s: %v: %s", worktree, err, strings.TrimSpace(string(out)))
}

// planToReplace returns the recorded plan session that s replaces.
func (e *env) planToReplace(s opening, records []session.Session) (session.Session, bool) {
	for _, r := range records {
		if r.Issue == s.Issue && e.samePath(r.Worktree, s.Worktree) && s.Step().Replaces(r.Mode) {
			return r, true
		}
	}
	return session.Session{}, false
}

// checkOutside refuses to close a plan session that bot-sessions runs
// inside, because ending the session would end bot-sessions too. It compares
// only the working directory that bot-sessions began in. With -C, it runs in
// another folder, but its process still belongs to the session it began in.
// The hint names bot-sessions with each of issues, which opens their build
// sessions.
func (e *env) checkOutside(plans []session.Session, issues []int) error {
	wd := e.callerDir
	if wd == "" {
		wd = e.dir
	}
	for _, r := range plans {
		if e.within(r.Worktree, wd) {
			var words []string
			for _, n := range issues {
				words = append(words, strconv.Itoa(n))
			}
			hint := e.selfCommandElsewhere(words...)
			return fmt.Errorf("run %s outside %s, because starting the build session for #%d ends the plan session there", hint, r.Worktree, r.Issue)
		}
	}
	return nil
}

// closePlanSessions closes the plan sessions that build sessions replace.
// It asks about every worktree with unsaved work before it closes any, so a
// no to those questions leaves every plan session running. Work added after
// the questions is asked about one session at a time.
func (e *env) closePlanSessions(root string, plans []session.Session, stdout io.Writer) error {
	confirm := newConfirm(e.stdin, stdout)
	approved := map[string]bool{}
	for _, r := range plans {
		if _, err := os.Stat(r.Worktree); err != nil {
			continue
		}
		// Git status in an unregistered folder reports the main checkout.
		registered, err := e.worktreeRegistered(root, r.Worktree)
		if err != nil {
			return err
		}
		if !registered {
			continue
		}
		work, err := e.unsavedWork(r.Worktree)
		if err != nil {
			return err
		}
		if work == "" {
			continue
		}
		if !confirm(fmt.Sprintf("%s has %s. Remove it anyway?", r.Worktree, work)) {
			return fmt.Errorf("%s stays, so the build session for #%d can't start there", r.Worktree, r.Issue)
		}
		approved[r.Worktree] = true
	}
	for _, r := range plans {
		fmt.Fprintf(stdout, "closing the plan session for #%d\n", r.Issue)
		// Claude Code may add work until it ends, which closeSession asks about.
		answer := func(q string) bool { return approved[r.Worktree] || confirm(q) }
		closing := *e
		closing.closingCodexPlan = e.goos == "windows" && r.Agent == codex.Program && r.Mode == "plan"
		if _, err := closing.closeSession(root, r, true, false, answer, stdout); err != nil {
			return err
		}
		if _, err := os.Lstat(r.Worktree); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s stays, so the build session for #%d can't start there", r.Worktree, r.Issue)
		}
	}
	return nil
}
