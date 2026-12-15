package main

import (
	"context"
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

	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/spf13/cobra"
)

func newContinueCmd() *cobra.Command {
	var all bool
	const summary = "open a build session for each plan session whose plan is saved, or for every one with --all"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(continueSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + numbersHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev", "claude", "wt", "tmux"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return runContinue(all, args, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "continue every recorded plan session whose plan is saved")
	return cmd
}

const continueSynopsis = "bot-sessions continue (--all | N...)"

const continueUsage = "usage: " + continueSynopsis + "\n" + numbersHelp

func runContinue(all bool, args []string, stdout, stderr io.Writer) int {
	if all && len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions continue: --all can't be used with numbers\n%s\n", continueUsage)
		return 2
	}
	if !all && len(args) == 0 {
		fmt.Fprintf(stderr, "bot-sessions continue: name at least one issue or pull request number, or use --all\n%s\n", continueUsage)
		return 2
	}
	args, code, ok := expandRanges("continue", continueUsage, "issue", args, rangeIssues, stdout, stderr)
	if !ok {
		return code
	}
	var numbers []int
	for _, a := range args {
		n, err := strconv.Atoi(a)
		switch {
		case err != nil || n < 1:
			fmt.Fprintf(stderr, "bot-sessions continue: %q is not an issue or pull request number\n%s\n", a, continueUsage)
			return 2
		}
		numbers = append(numbers, n)
	}
	if !preflight("continue", stderr) {
		return 1
	}
	var issues []int
	var lookupErr error
	if !all {
		var err error
		if issues, lookupErr, err = resolveRecorded(numbers, stdout); err != nil {
			fmt.Fprintf(stderr, "bot-sessions continue: %v\n", err)
			return 1
		}
	}
	err := lookupErr
	if all || len(issues) > 0 || lookupErr == nil {
		err = continueSessions(issues, all, true, lookupErr, stdout)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions continue: %v\n", err)
		return 1
	}
	return 0
}

// resolveRecorded resolves numbers to issues. A recorded number is an issue,
// because issues and pull requests share one sequence of numbers. Every other
// number goes to GitHub. When that lookup fails, the recorded issues are
// returned with lookupErr, so they still continue. A missing config is err,
// because the caller needs it too.
func resolveRecorded(numbers []int, stdout io.Writer) (issues []int, lookupErr, err error) {
	records, err := loadSessions()
	if err != nil {
		return nil, nil, err
	}
	var recorded, lookup []int
	for _, n := range numbers {
		if slices.ContainsFunc(records, func(r sessionRecord) bool { return r.Issue == n }) {
			recorded = append(recorded, n)
		} else {
			lookup = append(lookup, n)
		}
	}
	root, err := startRoot()
	if err != nil {
		return nil, nil, err
	}
	issues, lookupErr = expandPRs(root, upstreamRemote(root), numbers, lookup, stdout)
	if lookupErr != nil {
		// Without a lookup, expandPRs only drops repeated issues.
		issues, _ = expandPRs("", "", recorded, nil, io.Discard)
	}
	return issues, lookupErr, nil
}

// continueSessions opens a build session for each recorded plan session
// whose plan file is saved and current, among the named issues or, with all,
// among every recorded plan session. A plan session that another process is
// closing stays as it is. With ask false, it skips the opt-in question.
// earlier is an error from before continue, which it reports with its own.
func continueSessions(issues []int, all, ask bool, earlier error, stdout io.Writer) error {
	ready, onBranch, err := readyToContinue(issues, all, stdout)
	if err != nil {
		return errors.Join(earlier, err)
	}
	if len(ready)+len(onBranch) == 0 {
		fmt.Fprintln(stdout, "no plan session is ready to continue")
		return earlier
	}
	errs := []error{earlier}
	if len(ready) > 0 {
		handedOff, err := openBuildSessions(ready, ask, stdout)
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
		return restart(onBranch, "build", "", false, errors.Join(errs...), stdout)
	}
	return errors.Join(errs...)
}

// readyToContinue returns the issues whose plan sessions continue: ready
// ones in a detached worktree, and onBranch ones in a worktree on a branch.
func readyToContinue(issues []int, all bool, stdout io.Writer) (ready, onBranch []int, err error) {
	root, err := startRoot()
	if err != nil {
		return nil, nil, err
	}
	records, err := loadSessions()
	if err != nil {
		return nil, nil, err
	}
	isCandidate := func(r sessionRecord) bool { return r.Mode == "plan" && !r.closing() }
	var candidates []int
	add := func(r sessionRecord) {
		if slices.Contains(candidates, r.Issue) {
			return
		}
		// start replaces only a plan session in the issue's own worktree.
		if dir := sessionDir(root, r.Issue); !samePath(r.Worktree, dir) {
			fmt.Fprintf(stdout, "#%d's plan session runs in %s instead of %s; end it, then run %s\n", r.Issue, r.Worktree, dir, selfCommand("start", strconv.Itoa(r.Issue)))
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
		if i := slices.IndexFunc(records, func(r sessionRecord) bool { return r.Issue == n && isCandidate(r) }); i >= 0 {
			add(records[i])
			continue
		}
		switch {
		case slices.ContainsFunc(records, func(r sessionRecord) bool { return r.Issue == n && r.Mode == "build" }):
			fmt.Fprintf(stdout, "#%d has a build session\n", n)
		case slices.ContainsFunc(records, func(r sessionRecord) bool { return r.Issue == n && r.Mode == "plan" }):
			fmt.Fprintf(stdout, "#%d's plan session is closing\n", n)
		default:
			fmt.Fprintf(stdout, "#%d has no recorded plan session\n", n)
		}
	}
	planned, current, err := planCurrent(root, candidates, stdout)
	if err != nil {
		return nil, nil, err
	}
	for _, n := range candidates {
		branch := false
		if current[n] {
			if branch, err = hasBranch(sessionDir(root, n)); err != nil {
				num := strconv.Itoa(n)
				fmt.Fprintf(stdout, "#%d stays in planning: %v; run %s, then %s\n", n, err, selfCommand("end", num), selfCommand("start", num))
				continue
			}
		}
		switch {
		case branch:
			onBranch = append(onBranch, n)
		case current[n]:
			ready = append(ready, n)
		case !planned[n]:
			fmt.Fprintf(stdout, "#%d is still planning: %s is missing\n", n, planFile(n))
		default:
			fmt.Fprintf(stdout, "#%d is still planning: its plan is older than the issue's last change\n", n)
		}
	}
	return ready, onBranch, nil
}

// planCurrent saves each issue's approved draft as its plan file. planned
// holds the issues whose plan file exists in root, the main worktree, and
// current holds those whose plan file was saved after the issue last
// changed.
func planCurrent(root string, issues []int, stdout io.Writer) (planned, current map[int]bool, err error) {
	saved := map[int]time.Time{}
	var withPlan []int
	for _, n := range issues {
		if err := saveApproved(root, n, stdout); err != nil {
			return nil, nil, err
		}
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(planFile(n))))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		saved[n] = info.ModTime()
		withPlan = append(withPlan, n)
	}
	planned, current = map[int]bool{}, map[int]bool{}
	if len(withPlan) == 0 {
		return planned, current, nil
	}
	changed, err := fetchChanged(root, upstreamRemote(root), withPlan)
	if err != nil {
		return nil, nil, err
	}
	for _, n := range withPlan {
		planned[n] = true
		current[n] = !saved[n].Before(changed[n])
	}
	return planned, current, nil
}

// openBuildSessions opens a build session for each issue, whose plan is
// saved and current, and closes the issue's plan session in the same
// worktree. Every check runs before a plan session closes, so a failure
// leaves it running. With ask false, it skips the opt-in question.
// handedOff is true when openBuildSessions runs inside a plan session that
// it replaces, whose tab runs the whole command again after the session's
// turn ends.
func openBuildSessions(issues []int, ask bool, stdout io.Writer) (handedOff bool, err error) {
	root, err := startRoot()
	if err != nil {
		return false, err
	}
	records, err := loadSessions()
	if err != nil {
		return false, err
	}
	sessions := make([]session, len(issues))
	var plans []sessionRecord
	for i, n := range issues {
		sessions[i] = newSession(root, n, "build")
		if r, ok := planToReplace(sessions[i], records); ok {
			plans = append(plans, r)
			continue
		}
		if err := checkWorktreePath(sessions[i], records); err != nil {
			return false, err
		}
	}
	for _, r := range plans {
		if ok, err := handOff(r, stdout); ok || err != nil {
			return ok, err
		}
	}
	if err := checkOutside(plans); err != nil {
		return false, err
	}
	return false, openNew(root, sessions, ask, func() error { return closePlanSessions(root, plans, stdout) }, stdout)
}

// hasBranch reports whether worktree has a branch checked out. start
// creates each worktree detached. Any other git failure is an error, so a
// worktree that holds build work is never taken for a detached one.
func hasBranch(worktree string) (bool, error) {
	// start creates a missing worktree again.
	if _, err := os.Stat(worktree); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	// Without its .git entry, git in the folder reads the main worktree.
	if _, err := os.Lstat(filepath.Join(worktree, ".git")); err != nil {
		return false, fmt.Errorf("%s lacks a readable .git entry: %v", worktree, err)
	}
	out, err := git.Command(context.Background(), worktree, "symbolic-ref", "-q", "HEAD").CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return false, nil
	}
	return false, fmt.Errorf("git symbolic-ref HEAD in %s: %v: %s", worktree, err, strings.TrimSpace(string(out)))
}

// planToReplace returns the recorded plan session that s replaces. A
// build session replaces the plan session once the plan file exists,
// because the plan is done.
func planToReplace(s session, records []sessionRecord) (sessionRecord, bool) {
	for _, r := range records {
		if s.mode == "build" && r.Issue == s.issue && r.Mode == "plan" && samePath(r.Worktree, s.dir) {
			return r, true
		}
	}
	return sessionRecord{}, false
}

// checkOutside refuses to close a plan session that bot-sessions runs
// inside, because ending the session would end bot-sessions too. It compares
// only the working directory that bot-sessions began in. With -C, it runs in
// another folder, but its process still belongs to the session it began in.
// The hint names continue, which opens build sessions.
func checkOutside(plans []sessionRecord) error {
	wd := callerDir
	if wd == "" {
		var err error
		if wd, err = os.Getwd(); err != nil {
			return err
		}
	}
	for _, r := range plans {
		if within(r.Worktree, wd) {
			hint, err := selfCommandElsewhere("continue")
			if err != nil {
				return err
			}
			return fmt.Errorf("run %s outside %s, because starting the build session for #%d ends the plan session there", hint, r.Worktree, r.Issue)
		}
	}
	return nil
}

// closePlanSessions closes the plan sessions that build sessions replace.
// It asks about every worktree with unsaved work before it closes any, so a
// no to those questions leaves every plan session running. Work added after
// the questions is asked about one session at a time.
func closePlanSessions(root string, plans []sessionRecord, stdout io.Writer) error {
	confirm := newConfirm(stdin, stdout)
	approved := map[string]bool{}
	for _, r := range plans {
		if _, err := os.Stat(r.Worktree); err != nil {
			continue
		}
		// Git status in an unregistered folder reports the main checkout.
		registered, err := worktreeRegistered(root, r.Worktree)
		if err != nil {
			return err
		}
		if !registered {
			continue
		}
		work, err := unsavedWork(r.Worktree)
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
		if _, err := closeSession(root, r, true, false, answer, stdout); err != nil {
			return err
		}
		if _, err := os.Lstat(r.Worktree); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s stays, so the build session for #%d can't start there", r.Worktree, r.Issue)
		}
	}
	return nil
}
