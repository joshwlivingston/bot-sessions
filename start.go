package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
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

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/spf13/cobra"
)

func newStartCmd() *cobra.Command {
	var opts startOptions
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(startSynopsis, "bot-sessions "),
		Short:       "open a plan or build session for each issue, or for the issues a pull request closes",
		Long:        "open a plan or build session for each issue, or for the issues a pull request closes\n\n" + numbersHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev", "claude", "wt", "tmux"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return runStart(opts, args, stdout, stderr)
		}),
	}
	flags := cmd.Flags()
	flags.StringVarP(&opts.mode, "mode", "m", "", "start every issue in this mode: plan or build")
	flags.BoolVarP(&opts.all, "all", "a", false, "start every issue that bot-sessions status lists under \"Ready now\"")
	flags.BoolVarP(&opts.yes, "yes", "y", false, fmt.Sprintf("with --all, start more than %d sessions without asking, and skip the opt-in question", askAbove))
	return cmd
}

// askOptIn would print its question in every test of start. Tests replace
// it.
var askOptIn = offerOptIn

const startSynopsis = "bot-sessions start [--mode plan|build] [--yes] (--all | N...)"

const startUsage = "usage: " + startSynopsis + "\n" + numbersHelp

type startOptions struct {
	mode string
	all  bool
	yes  bool
}

// askAbove is the most sessions that start --all opens without asking.
const askAbove = 5

type session struct {
	issue int
	mode  string
	// planned is whether the issue's plan file exists.
	planned bool
	name    string
	prompt  string
	// dir is the session's worktree.
	dir string
	// promptFile holds the session's first prompt, in place of prompt.
	promptFile string
	// existing is true when the session opens in a worktree that is already
	// there, which stays when the tab fails to open.
	existing bool
	// replace is true when the tab's wrapper ends the session recorded in
	// the worktree and takes its record. Until then that record stays, so
	// a tab that fails to open leaves the old session running.
	replace bool
	// fresh is the commit that the wrapper recreates a replaced session's
	// worktree from, after it deletes the issue's plan files.
	fresh string
}

func runStart(opts startOptions, args []string, stdout, stderr io.Writer) int {
	if opts.mode != "" && opts.mode != "plan" && opts.mode != "build" {
		fmt.Fprintf(stderr, "bot-sessions start: --mode is %q; use plan or build\n", opts.mode)
		return 2
	}
	if opts.yes && !opts.all {
		fmt.Fprintf(stderr, "bot-sessions start: --yes needs --all\n%s\n", startUsage)
		return 2
	}
	if opts.all && len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions start: --all can't be used with numbers\n%s\n", startUsage)
		return 2
	}
	if !opts.all && len(args) == 0 {
		fmt.Fprintf(stderr, "bot-sessions start: name at least one issue or pull request number, or use --all\n%s\n", startUsage)
		return 2
	}
	var issues []int
	seen := map[int]bool{}
	for _, a := range args {
		n, err := strconv.Atoi(a)
		switch {
		case err != nil || n < 1:
			fmt.Fprintf(stderr, "bot-sessions start: %q is not an issue or pull request number\n", a)
			return 2
		case !seen[n]:
			seen[n] = true
			issues = append(issues, n)
		}
	}
	if !preflight("start", stderr) {
		return 1
	}
	var err error
	if opts.all {
		err = startAll(context.Background(), opts.mode, opts.yes, stdout)
	} else {
		err = startNumbers(issues, opts.mode, stdout)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions start: %v\n", err)
		return 1
	}
	return 0
}

// startRoot returns the main worktree. Plan files are gitignored, so they
// live in the main worktree only.
func startRoot() (string, error) {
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
	_, err = start(issues, mode, !yes, stdout)
	return err
}

// startNumbers starts the issues that the numbers name. A pull request's
// number starts the issues that it closes.
func startNumbers(numbers []int, mode string, stdout io.Writer) error {
	root, err := startRoot()
	if err != nil {
		return err
	}
	issues, err := expandPRs(root, upstreamRemote(root), numbers, numbers, stdout)
	if err != nil || len(issues) == 0 {
		return err
	}
	_, err = start(issues, mode, true, stdout)
	return err
}

// start opens a session for each issue. With ask false, as under --yes, it
// skips the opt-in question. handedOff is true when start runs inside a plan
// session that it replaces, whose tab runs the whole command again after
// the session's turn ends.
func start(issues []int, mode string, ask bool, stdout io.Writer) (handedOff bool, err error) {
	root, err := startRoot()
	if err != nil {
		return false, err
	}
	sessions, err := plannedSessions(root, issues, mode, stdout)
	if err != nil {
		return false, err
	}
	records, err := loadSessions()
	if err != nil {
		return false, err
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
			return false, err
		}
	}
	// The plan session that start runs inside closes after its turn ends,
	// and its tab runs this command again.
	for _, r := range plans {
		if ok, err := handOff(r, stdout); ok || err != nil {
			return ok, err
		}
	}
	if err := checkOutside(plans); err != nil {
		return false, err
	}
	if ask {
		if err := askOptIn(root, stdout); err != nil {
			return false, err
		}
	}

	if err := ensurePlanFolder(root, planDir, stdout); err != nil {
		return false, err
	}
	if err := ensureIgnored(root, worktreesFolder, stdout); err != nil {
		return false, err
	}
	self, err := selfPath()
	if err != nil {
		return false, err
	}
	base, err := freshBase(root, upstreamRemote(root))
	if err != nil {
		return false, err
	}
	if err := closePlanSessions(root, plans, stdout); err != nil {
		return false, err
	}
	return false, launch(root, self, base, sessions, stdout)
}

// launch creates each session's worktree from base, or records the session
// in its existing worktree, and opens its tab or window. When a tab fails to
// open, it removes the worktrees, records and prompt files of the sessions
// that never opened. An existing worktree stays.
func launch(root, self, base string, sessions []session, stdout io.Writer) (err error) {
	created, launched := 0, 0
	defer func() {
		for _, s := range sessions[launched:] {
			if s.promptFile != "" {
				os.Remove(s.promptFile)
			}
		}
		// A worktree whose tab never opened would block the next start.
		for _, s := range sessions[launched:created] {
			if s.replace {
				continue
			}
			if s.existing {
				if derr := dropRecord(s.dir); derr != nil {
					err = errors.Join(err, derr)
				}
				continue
			}
			// closeSession says why a worktree stays.
			if _, cerr := closeSession(root, sessionRecord{Worktree: s.dir}, false, func(string) bool { return false }, stdout); cerr != nil {
				err = errors.Join(err, fmt.Errorf("removing %s: %v", s.dir, cerr))
			}
		}
	}()
	for _, s := range sessions {
		switch {
		case s.replace:
			err = nil
		case s.existing:
			err = updateSessions(func(r []sessionRecord) ([]sessionRecord, error) {
				return append(r, sessionRecord{Issue: s.issue, Mode: s.mode, Worktree: s.dir, Started: now()}), nil
			})
		default:
			err = addWorktree(root, s, base)
		}
		if err != nil {
			return err
		}
		created++
	}

	windows := make([]runner.Window, len(sessions))
	for i, s := range sessions {
		windows[i] = runner.Window{Name: s.name, Dir: s.dir, Argv: sessionArgs(self, s)}
	}
	attach, err := newRunner().Open(windows, func(i int) {
		launched++
		if sessions[i].prompt == "" {
			fmt.Fprintf(stdout, "started %s\n", sessions[i].name)
		} else {
			fmt.Fprintf(stdout, "started %s: %s\n", sessions[i].name, sessions[i].prompt)
		}
	})
	if err != nil {
		return err
	}
	if attach != "" {
		fmt.Fprintf(stdout, "to see the sessions, run: %s\n", attach)
	}
	return nil
}

// planToReplace returns the recorded plan session that s replaces. A
// build session replaces the plan session once the plan file exists,
// because the plan is done.
func planToReplace(s session, records []sessionRecord) (sessionRecord, bool) {
	for _, r := range records {
		if s.mode == "build" && s.planned && r.Issue == s.issue && r.Mode == "plan" && samePath(r.Worktree, s.dir) {
			return r, true
		}
	}
	return sessionRecord{}, false
}

// checkOutside refuses to close a plan session that start runs inside,
// because ending the session would end start too. It compares only the
// working directory that start began in. With -C, start runs in another
// folder, but its process still belongs to the session it began in.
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
			hint, err := selfCommandElsewhere("start")
			if err != nil {
				return err
			}
			return fmt.Errorf("run %s outside %s, because starting the build session for #%d ends the plan session there", hint, r.Worktree, r.Issue)
		}
	}
	return nil
}

// within reports whether path is dir or inside it.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	if goos == "windows" {
		rel, err = filepath.Rel(strings.ToLower(dir), strings.ToLower(path))
	}
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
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
		if _, err := closeSession(root, r, true, answer, stdout); err != nil {
			return err
		}
		if _, err := os.Lstat(r.Worktree); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s stays, so the build session for #%d can't start there", r.Worktree, r.Issue)
		}
	}
	return nil
}

// worktreesFolder holds one worktree per session, relative to the main
// worktree.
const worktreesFolder = ".claude/worktrees"

// checkWorktreePath refuses a session whose worktree path is taken, because
// a worktree left over from an earlier session may be built on an old main.
func checkWorktreePath(s session, records []sessionRecord) error {
	for _, r := range records {
		if r.known() && samePath(r.Worktree, s.dir) {
			return fmt.Errorf("issue %d already has a %s session in %s; end it or run %s", r.Issue, r.Mode, s.dir, selfCommand("prune"))
		}
	}
	if _, err := os.Lstat(s.dir); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return err
		}
		return fmt.Errorf("%s exists, and bot-sessions didn't create it; move or remove it", s.dir)
	}
	return nil
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) && (goos == "windows" || filepath.Clean(a) == filepath.Clean(b))
}

// freshBase fetches remote and returns the commit that new worktrees start
// from: remote's default branch, or <remote>/main when <remote>/HEAD is
// unset. A remote without branches, such as a new GitHub repository, gets
// its own error, because git remote set-head fails there too. Otherwise the
// error lists the remote's branches for git remote set-head.
func freshBase(root, remote string) (string, error) {
	if out, err := git.Command(context.Background(), root, "fetch", "-q", remote).CombinedOutput(); err != nil {
		return "", fmt.Errorf("git fetch %s: %v: %s", remote, err, strings.TrimSpace(string(out)))
	}
	for _, ref := range []string{"refs/remotes/" + remote + "/HEAD", "refs/remotes/" + remote + "/main"} {
		if commit, err := git.Output(root, "rev-parse", "--verify", "-q", ref+"^{commit}"); err == nil {
			return commit, nil
		}
	}
	// ls-remote asks the remote itself: a fetch without --prune keeps stale
	// tracking refs of branches the remote has deleted.
	branches, err := git.RemoteHeads(root, remote)
	if err != nil {
		return "", err
	}
	if len(branches) == 0 {
		return "", fmt.Errorf("%s has no commits; push the first commit to %s before you start a session", remote, remote)
	}
	// set-head --auto fails when the remote's HEAD names a missing branch,
	// so the advice names a branch that exists.
	return "", fmt.Errorf("%s has neither a default branch nor a main branch; its branches are %s; run: git remote set-head %s <branch>", remote, strings.Join(branches, ", "), remote)
}

// addWorktree creates the session's worktree, detached at base, and records
// the session.
func addWorktree(root string, s session, base string) error {
	if out, err := git.Command(context.Background(), root, "worktree", "add", "-q", "--detach", s.dir, base).CombinedOutput(); err != nil {
		return fmt.Errorf("git worktree add %s: %v: %s", s.dir, err, strings.TrimSpace(string(out)))
	}
	err := updateSessions(func(r []sessionRecord) ([]sessionRecord, error) {
		// checkWorktreePath let only a record with an unknown mode through.
		// Left in place, it would share the path, and prune or end would
		// remove the new session's worktree with it.
		r = slices.DeleteFunc(r, func(old sessionRecord) bool { return samePath(old.Worktree, s.dir) })
		return append(r, sessionRecord{Issue: s.issue, Mode: s.mode, Worktree: s.dir, Started: now()}), nil
	})
	if err != nil {
		// An unrecorded worktree would block the next start.
		if out, rerr := git.Command(context.Background(), root, "worktree", "remove", "--force", s.dir).CombinedOutput(); rerr != nil {
			err = errors.Join(err, fmt.Errorf("git worktree remove %s: %v: %s", s.dir, rerr, strings.TrimSpace(string(out))))
		}
	}
	return err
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

// saveApproved renames issue n's draft to its plan file when bot-sessions
// approve recorded the draft's current hash. The plan file takes the
// approval's time, so an issue that changed after approval goes back to
// planning. A draft that changed after approval stays as it is.
func saveApproved(root string, n int, stdout io.Writer) error {
	path := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	approval := path(approvalFile(n))
	data, err := os.ReadFile(approval)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	info, err := os.Stat(approval)
	if err != nil {
		return err
	}
	approved := strings.TrimSpace(string(data))
	current, err := blobHash(path(draftFile(n)))
	if errors.Is(err, fs.ErrNotExist) {
		// Without the draft, the approval can never apply.
		if err := os.Remove(approval); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "#%d's approved plan is gone: %s is missing; removed %s\n", n, draftFile(n), approvalFile(n))
		return nil
	}
	if err != nil {
		return err
	}
	if current != approved {
		fmt.Fprintf(stdout, "#%d's plan changed after approval; run %s again\n", n, selfCommand("approve", strconv.Itoa(n)))
		return nil
	}
	plan := path(planFile(n))
	if err := os.Rename(path(draftFile(n)), plan); err != nil {
		return err
	}
	if err := os.Chtimes(plan, info.ModTime(), info.ModTime()); err != nil {
		return err
	}
	return os.Remove(approval)
}

// sessionDir is the worktree that start opens for issue n.
func sessionDir(root string, n int) string {
	return filepath.Join(root, filepath.FromSlash(worktreesFolder), "issue-"+strconv.Itoa(n))
}

// claudeArgs is the command line that starts Claude Code for session s.
func claudeArgs(s session) []string {
	return claude.Args(s.name, s.prompt)
}

// sessionArgs runs Claude Code through the session wrapper, which records
// the session and cleans up after it.
func sessionArgs(self string, s session) []string {
	argv := []string{self, "session"}
	if s.mode != "draft" {
		argv = append(argv, "--issue", strconv.Itoa(s.issue))
	}
	argv = append(argv, "--mode", s.mode)
	if s.promptFile != "" {
		argv = append(argv, "--prompt-file", s.promptFile)
	}
	if s.replace {
		argv = append(argv, "--replace")
	}
	if s.fresh != "" {
		argv = append(argv, "--fresh", s.fresh)
	}
	argv = append(argv, "--")
	return append(argv, claudeArgs(s)...)
}

// planDir is the folder in the main worktree that holds the plan files.
const planDir = "plans"

// planFile is issue n's plan file, relative to the main worktree.
func planFile(n int) string {
	return planDir + "/" + strconv.Itoa(n) + ".md"
}

// draftFile is the plan that issue n's plan session showed last, relative
// to the main worktree.
func draftFile(n int) string {
	return planDir + "/" + strconv.Itoa(n) + ".draft.md"
}

// approvalFile records a hash of the draft that bot-sessions approve
// approved, relative to the main worktree.
func approvalFile(n int) string {
	return planDir + "/" + strconv.Itoa(n) + ".approved"
}

// blobHash is Git's blob hash of the file at path, the value that git
// hash-object --no-filters prints. Computing it in Go keeps it the same on
// every platform, whatever Git's line ending settings are.
func blobHash(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	h := sha1.New()
	fmt.Fprintf(h, "blob %d", len(data))
	h.Write([]byte{0})
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ensurePlanFolder creates a missing plan folder and gitignores it, because
// plan files stay out of Git.
func ensurePlanFolder(root, folder string, stdout io.Writer) error {
	abs := filepath.Join(root, filepath.FromSlash(folder))
	if _, err := os.Stat(abs); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(abs, 0o755); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "created "+abs)
	} else if err != nil {
		return err
	}
	return ensureIgnored(root, folder, stdout)
}

// ensureIgnored gitignores folder unless Git already ignores it.
func ensureIgnored(root, folder string, stdout io.Writer) error {
	written, err := ignoreFolder(root, folder)
	if err == nil && written != "" {
		fmt.Fprintf(stdout, "created %s\n", written)
	}
	return err
}

// ignoreFolder writes a .gitignore that holds * into folder unless Git
// already ignores the folder, and returns the file's path relative to root.
// The file ignores itself as well, so the root .gitignore and every tracked
// file stay as they are. A .gitignore already in folder stays as it is, and
// when it leaves the folder's files unignored, ignoreFolder fails.
func ignoreFolder(root, folder string) (string, error) {
	// Git reports a tracked file as unignored, so it checks a sample
	// file instead of the .gitignore itself.
	sample := folder + "/x"
	err := git.Command(context.Background(), root, "check-ignore", "-q", sample).Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return "", nil
	case !errors.As(err, &exit) || exit.ExitCode() != 1:
		return "", fmt.Errorf("git check-ignore %s: %v", sample, err)
	}
	file := folder + "/.gitignore"
	abs := filepath.Join(root, filepath.FromSlash(file))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", err
	}
	f, err := os.OpenFile(abs, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("%s leaves the files in %s/ unignored; add /%s/ to the root .gitignore", file, folder, folder)
	}
	if err != nil {
		return "", err
	}
	_, err = f.WriteString("*\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		// A partial file would pass for the maintainer's own on the next
		// start.
		os.Remove(abs)
		return "", err
	}
	return file, nil
}

// optInDeclined is the file in sessionsDir that records a no to the opt-in
// question, so start asks only once in each repository.
const optInDeclined = "opt-in-declined"

// offerOptIn asks once whether to write the opt-in hooks into root's
// .claude/settings.json. A yes writes them, and an empty line or any other
// answer records a no. When input ends before an answer, as in a script,
// nothing is written or recorded, so the question comes back in a terminal.
func offerOptIn(root string, stdout io.Writer) error {
	if hasManagedHooks(root) {
		return nil
	}
	dir, err := sessionsDir()
	if err != nil {
		return err
	}
	marker := filepath.Join(dir, optInDeclined)
	if _, err := os.Stat(marker); err == nil {
		return nil
	}
	fmt.Fprint(stdout, "Cover every Claude session in this repo? This writes .claude/settings.json. [y/N] ")
	answer, ok := readLine(stdin)
	if !ok {
		fmt.Fprintln(stdout)
		return nil
	}
	if a := strings.ToLower(strings.TrimSpace(answer)); a == "y" || a == "yes" {
		if _, err := writeOptIn(root); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "wrote %s; review and commit it\n", claude.SettingsFile)
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(marker, nil, 0o644)
}

// readLine reads one line a byte at a time, so the questions that start
// asks later still get the input that follows it. ok is false when input
// ends before a line does.
func readLine(r io.Reader) (line string, ok bool) {
	var b strings.Builder
	buf := make([]byte, 1)
	for {
		n, err := r.Read(buf)
		if n == 1 {
			if buf[0] == '\n' {
				return b.String(), true
			}
			b.WriteByte(buf[0])
		}
		if err != nil {
			return b.String(), b.Len() > 0
		}
	}
}
