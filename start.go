package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() {
	commands = append(commands, command{
		name:    "start",
		summary: "open a plan or execute session for each issue, or for the issues a pull request closes",
		tools:   []string{"git", "gh", "roborev", "claude", "wt", "tmux"},
		usage:   startSynopsis,
		notes:   numbersHelp,
		flags:   func() *flag.FlagSet { return newStartFlags(new(startOptions)) },
		run:     runStart,
	})
}

// These are variables so tests can run start without opening terminals.
var (
	goos         = runtime.GOOS
	startCommand = func(argv []string) error {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}
	// hasTmuxSession hides tmux's error, which only says no server is running.
	hasTmuxSession = func() bool {
		return exec.Command("tmux", "has-session", "-t", "="+tmuxSession).Run() == nil
	}
	// selfPath is the bot-sessions program that each tab runs.
	selfPath = os.Executable
)

const startSynopsis = "bot-sessions start [-mode plan|execute] [-yes] (-all | N...)"

const startUsage = "usage: " + startSynopsis + "\n" + numbersHelp

type startOptions struct {
	mode string
	all  bool
	yes  bool
}

func newStartFlags(opts *startOptions) *flag.FlagSet {
	flags := flag.NewFlagSet("start", flag.ContinueOnError)
	flags.StringVar(&opts.mode, "mode", "", "start every issue in this mode: plan or execute")
	flags.BoolVar(&opts.all, "all", false, "start every issue that bot-sessions status lists under \"Ready now\"")
	flags.BoolVar(&opts.yes, "yes", false, fmt.Sprintf("with -all, start more than %d sessions without asking", askAbove))
	return flags
}

// askAbove is the most sessions that start -all opens without asking.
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
}

func runStart(args []string, stdout, stderr io.Writer) int {
	var opts startOptions
	flags := newStartFlags(&opts)
	if code, ok := parseCommandFlags("start", flags, args, stdout, stderr); !ok {
		return code
	}
	if opts.mode != "" && opts.mode != "plan" && opts.mode != "execute" {
		fmt.Fprintf(stderr, "bot-sessions start: -mode is %q; use plan or execute\n", opts.mode)
		return 2
	}
	if opts.yes && !opts.all {
		fmt.Fprintf(stderr, "bot-sessions start: -yes needs -all\n%s\n", startUsage)
		return 2
	}
	if opts.all && flags.NArg() > 0 {
		fmt.Fprintf(stderr, "bot-sessions start: -all can't be used with numbers\n%s\n", startUsage)
		return 2
	}
	if !opts.all && flags.NArg() == 0 {
		fmt.Fprintf(stderr, "bot-sessions start: name at least one issue or pull request number, or use -all\n%s\n", startUsage)
		return 2
	}
	var issues []int
	seen := map[int]bool{}
	for _, a := range flags.Args() {
		n, err := strconv.Atoi(a)
		switch {
		case err != nil && strings.HasPrefix(a, "-"):
			// The flag package stops at the first number.
			fmt.Fprintf(stderr, "bot-sessions start: put %s before the numbers\n%s\n", a, startUsage)
			return 2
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

// startRoot returns the main worktree and its config.
func startRoot() (string, Config, error) {
	// Plan files are gitignored, so they live in the main worktree only.
	worktrees, err := worktreePaths()
	if err != nil {
		return "", Config{}, err
	}
	root := filepath.FromSlash(worktrees[0])
	cfg, err := loadConfig(root)
	if errors.Is(err, fs.ErrNotExist) {
		return "", Config{}, fmt.Errorf("%s is missing; run bot-sessions init", configFile)
	}
	return root, cfg, err
}

// startAll starts every issue that bot-sessions status lists under "Ready
// now". It skips an issue with a recorded session, including a plan session
// that start N would replace, because -all only opens new sessions. It asks
// before it opens more than askAbove sessions, unless yes is set.
func startAll(ctx context.Context, mode string, yes bool, stdout io.Writer) error {
	// The config check comes first, so a missing config fails before any
	// call to GitHub.
	root, cfg, err := startRoot()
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
		if i := slices.IndexFunc(records, func(r sessionRecord) bool { return r.Issue == n }); i >= 0 {
			fmt.Fprintf(stdout, "skipping #%d: it has a %s session; end it or run bot-sessions prune\n", n, records[i].Mode)
			continue
		}
		issues = append(issues, n)
	}
	if len(issues) == 0 {
		return nil
	}
	if len(issues) > askAbove && !yes {
		sessions, err := plannedSessions(root, cfg, issues, mode)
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
	return start(issues, mode, stdout)
}

// startNumbers starts the issues that the numbers name. The config check
// comes first, so a missing config fails before any call to GitHub.
func startNumbers(numbers []int, mode string, stdout io.Writer) error {
	root, cfg, err := startRoot()
	if err != nil {
		return err
	}
	issues, err := expandPRs(root, cfg.UpstreamRemote, numbers, numbers, stdout)
	if err != nil || len(issues) == 0 {
		return err
	}
	return start(issues, mode, stdout)
}

func start(issues []int, mode string, stdout io.Writer) (err error) {
	root, cfg, err := startRoot()
	if err != nil {
		return err
	}
	sessions, err := plannedSessions(root, cfg, issues, mode)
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

	if err := ensurePlanFolder(root, planFolder(cfg.PlanFile), stdout); err != nil {
		return err
	}
	if err := ensureIgnored(root, worktreesFolder, stdout); err != nil {
		return err
	}
	self, err := selfPath()
	if err != nil {
		return err
	}
	base, err := freshBase(root, cfg.UpstreamRemote)
	if err != nil {
		return err
	}
	if err := closePlanSessions(root, plans, stdout); err != nil {
		return err
	}
	created, launched := 0, 0
	defer func() {
		// A worktree whose tab never opened would block the next start.
		for _, s := range sessions[launched:created] {
			// closeSession says why a worktree stays.
			if _, cerr := closeSession(root, sessionRecord{Worktree: s.dir}, false, func(string) bool { return false }, stdout); cerr != nil {
				err = errors.Join(err, fmt.Errorf("removing %s: %v", s.dir, cerr))
			}
		}
	}()
	for _, s := range sessions {
		if err := addWorktree(root, s, base); err != nil {
			return err
		}
		created++
	}

	var argvs [][]string
	detached := false
	switch {
	case goos == "windows":
		argvs = wtCommands(self, sessions)
	case os.Getenv("TMUX") != "":
		argvs = tmuxCommands(self, sessions, "", false)
	default:
		detached = true
		argvs = tmuxCommands(self, sessions, "="+tmuxSession+":", !hasTmuxSession())
	}
	for i, argv := range argvs {
		if err := startCommand(argv); err != nil {
			return fmt.Errorf("%s: %v", argv[0], err)
		}
		launched++
		fmt.Fprintf(stdout, "started %s: %s\n", sessions[i].name, sessions[i].prompt)
	}
	if detached {
		fmt.Fprintf(stdout, "to see the sessions, run: tmux attach -t %s\n", tmuxSession)
	}
	return nil
}

// planToReplace returns the recorded plan session that s replaces. An
// execute session replaces the plan session once the plan file exists,
// because the plan is done.
func planToReplace(s session, records []sessionRecord) (sessionRecord, bool) {
	for _, r := range records {
		if s.mode == "execute" && s.planned && r.Issue == s.issue && r.Mode == "plan" && samePath(r.Worktree, s.dir) {
			return r, true
		}
	}
	return sessionRecord{}, false
}

// checkOutside refuses to close a plan session that start runs inside,
// because ending the session would end start too. It compares only the
// working directory.
func checkOutside(plans []sessionRecord) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	for _, r := range plans {
		if within(r.Worktree, wd) {
			return fmt.Errorf("run bot-sessions start outside %s, because starting the execute session for #%d ends the plan session there", r.Worktree, r.Issue)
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

// closePlanSessions closes the plan sessions that execute sessions replace.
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
			return fmt.Errorf("%s stays, so the execute session for #%d can't start there", r.Worktree, r.Issue)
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
			return fmt.Errorf("%s stays, so the execute session for #%d can't start there", r.Worktree, r.Issue)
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
		if samePath(r.Worktree, s.dir) {
			return fmt.Errorf("issue %d already has a %s session in %s; end it or run bot-sessions prune", r.Issue, r.Mode, s.dir)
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
	if out, err := exec.Command("git", "-C", root, "fetch", "-q", remote).CombinedOutput(); err != nil {
		return "", fmt.Errorf("git fetch %s (upstreamRemote in %s): %v: %s", remote, configFile, err, strings.TrimSpace(string(out)))
	}
	for _, ref := range []string{"refs/remotes/" + remote + "/HEAD", "refs/remotes/" + remote + "/main"} {
		out, err := exec.Command("git", "-C", root, "rev-parse", "--verify", "-q", ref+"^{commit}").Output()
		if err == nil {
			return strings.TrimSpace(string(out)), nil
		}
	}
	// ls-remote asks the remote itself: a fetch without --prune keeps stale
	// tracking refs of branches the remote has deleted.
	out, err := exec.Command("git", "-C", root, "ls-remote", "--heads", remote).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git ls-remote %s (upstreamRemote in %s): %v: %s", remote, configFile, err, strings.TrimSpace(string(out)))
	}
	var branches []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if _, ref, ok := strings.Cut(line, "\t"); ok {
			branches = append(branches, strings.TrimPrefix(ref, "refs/heads/"))
		}
	}
	if len(branches) == 0 {
		return "", fmt.Errorf("%s (upstreamRemote in %s) has no commits; push the first commit to %s before you start a session", remote, configFile, remote)
	}
	// set-head --auto fails when the remote's HEAD names a missing branch,
	// so the advice names a branch that exists.
	return "", fmt.Errorf("%s (upstreamRemote in %s) has neither a default branch nor a main branch; its branches are %s; run: git remote set-head %s <branch>", remote, configFile, strings.Join(branches, ", "), remote)
}

// addWorktree creates the session's worktree, detached at base, and records
// the session.
func addWorktree(root string, s session, base string) error {
	if out, err := exec.Command("git", "-C", root, "worktree", "add", "-q", "--detach", s.dir, base).CombinedOutput(); err != nil {
		return fmt.Errorf("git worktree add %s: %v: %s", s.dir, err, strings.TrimSpace(string(out)))
	}
	err := updateSessions(func(r []sessionRecord) ([]sessionRecord, error) {
		return append(r, sessionRecord{Issue: s.issue, Mode: s.mode, Worktree: s.dir, Started: now()}), nil
	})
	if err != nil {
		// An unrecorded worktree would block the next start.
		if out, rerr := exec.Command("git", "-C", root, "worktree", "remove", "--force", s.dir).CombinedOutput(); rerr != nil {
			err = errors.Join(err, fmt.Errorf("git worktree remove %s: %v: %s", s.dir, rerr, strings.TrimSpace(string(out))))
		}
	}
	return err
}

// tmuxSession is the detached session that holds the windows when start runs
// outside tmux.
const tmuxSession = "bot-sessions"

// tmuxCommands opens one tmux window per session in target, or in the
// current tmux session when target is empty. With create, the first window
// creates the detached session tmuxSession instead, so it holds no extra
// window with a shell.
func tmuxCommands(self string, sessions []session, target string, create bool) [][]string {
	var argvs [][]string
	for i, s := range sessions {
		argv := []string{"tmux", "new-window"}
		if target != "" {
			argv = append(argv, "-t", target)
		}
		if create && i == 0 {
			argv = []string{"tmux", "new-session", "-d", "-s", tmuxSession}
		}
		argvs = append(argvs, append(append(argv, "-n", s.name, "-c", s.dir), sessionArgs(self, s)...))
	}
	return argvs
}

// plannedSessions picks each issue's mode: execute when its plan file exists
// in root, the main worktree, and was saved after the issue last changed,
// plan otherwise, and mode for every issue when mode is set. Each session
// opens in its own worktree under root.
func plannedSessions(root string, cfg Config, issues []int, mode string) ([]session, error) {
	repo := filepath.Base(root)
	saved := map[int]time.Time{}
	var withPlan []int
	for _, n := range issues {
		planFile := filepath.Join(root, filepath.FromSlash(strings.ReplaceAll(cfg.PlanFile, "{n}", strconv.Itoa(n))))
		info, err := os.Stat(planFile)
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
		if changed, err = fetchChanged(root, cfg.UpstreamRemote, withPlan); err != nil {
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
			m = "execute"
		default:
			m = "plan"
		}
		prompt := cfg.PlanPrompt
		if m == "execute" {
			prompt = cfg.ExecutePrompt
		}
		sessions = append(sessions, session{
			issue:   n,
			mode:    m,
			planned: ok,
			name:    fmt.Sprintf("%s/%s (%s)", repo, num, m),
			prompt:  strings.ReplaceAll(prompt, "{n}", num),
			dir:     sessionDir(root, n),
		})
	}
	return sessions, nil
}

// sessionDir is the worktree that start opens for issue n.
func sessionDir(root string, n int) string {
	return filepath.Join(root, filepath.FromSlash(worktreesFolder), "issue-"+strconv.Itoa(n))
}

// claudeArgs uses --remote-control=name because the flag's value is optional
// and would otherwise take the prompt.
func claudeArgs(s session) []string {
	return []string{"claude", "--remote-control=" + s.name, "--name", s.name, s.prompt}
}

// sessionArgs runs Claude Code through the session wrapper, which records
// the session and cleans up after it.
func sessionArgs(self string, s session) []string {
	return append([]string{self, "session", "-issue", strconv.Itoa(s.issue), "-mode", s.mode, "--"}, claudeArgs(s)...)
}

// wtWindow names the Windows Terminal window that holds every tab, so a new
// tab never opens a new window.
const wtWindow = "bot-sessions"

// wtCommands opens one Windows Terminal tab per session. wt splits its
// command line into commands at each ;, so a literal ; is written \;.
func wtCommands(self string, sessions []session) [][]string {
	var argvs [][]string
	for _, s := range sessions {
		argv := append([]string{"wt", "-w", wtWindow, "new-tab", "--title", s.name, "-d", s.dir, "--"}, sessionArgs(self, s)...)
		for i, a := range argv {
			argv[i] = strings.ReplaceAll(a, ";", `\;`)
		}
		argvs = append(argvs, argv)
	}
	return argvs
}

// planFolder is the part of planFile before the first segment that contains
// {n}. It is empty when the first segment contains {n}. Cleaning the path
// keeps ./ out of the .gitignore entry, where Git would not match it.
func planFolder(planFile string) string {
	segments := strings.Split(path.Clean(planFile), "/")
	for i, s := range segments {
		if strings.Contains(s, "{n}") {
			return strings.Join(segments[:i], "/")
		}
	}
	return ""
}

// ensurePlanFolder creates a missing plan folder and gitignores it, because
// plan files stay out of Git.
func ensurePlanFolder(root, folder string, stdout io.Writer) error {
	if folder == "" {
		return nil
	}
	abs := filepath.Join(root, filepath.FromSlash(folder))
	if _, err := os.Stat(abs); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// The folder comes last, so a failed .gitignore step runs again next time.
	added, err := gitignore(root, folder)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return err
	}
	msg := "created " + abs
	if added != "" {
		msg += ", added " + added + " to .gitignore"
	}
	fmt.Fprintln(stdout, msg)
	return nil
}

// ensureIgnored gitignores folder unless Git already ignores it.
func ensureIgnored(root, folder string, stdout io.Writer) error {
	added, err := gitignore(root, folder)
	if err == nil && added != "" {
		fmt.Fprintf(stdout, "added %s to .gitignore\n", added)
	}
	return err
}

// gitignore adds folder to the root .gitignore unless Git already ignores
// it, and returns the entry it added.
func gitignore(root, folder string) (string, error) {
	err := exec.Command("git", "-C", root, "check-ignore", "-q", folder+"/").Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return "", nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		entry := "/" + folder + "/"
		return entry, appendGitignore(filepath.Join(root, ".gitignore"), entry)
	default:
		return "", fmt.Errorf("git check-ignore %s/: %v", folder, err)
	}
}

// appendGitignore adds entry as the last line and matches the file's line
// endings.
func appendGitignore(path, entry string) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	text := string(data)
	nl := "\n"
	if strings.Contains(text, "\r\n") {
		nl = "\r\n"
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += nl
	}
	return os.WriteFile(path, []byte(text+entry+nl), 0o644)
}
