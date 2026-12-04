package main

import (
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
	"strconv"
	"strings"
)

func init() {
	commands = append(commands, command{
		name:    "start",
		summary: "open a plan or execute session for each issue",
		tools:   []string{"git", "gh", "roborev", "claude", "wt", "tmux"},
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
)

const startUsage = "usage: bot-sessions start [-mode plan|execute] N..."

type session struct {
	name   string
	prompt string
	dir    string
}

func runStart(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("start", flag.ContinueOnError)
	flags.SetOutput(stderr)
	mode := flags.String("mode", "", "start every issue in this mode: plan or execute")
	flags.Usage = func() {
		fmt.Fprintln(stderr, startUsage)
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *mode != "" && *mode != "plan" && *mode != "execute" {
		fmt.Fprintf(stderr, "bot-sessions start: -mode is %q; use plan or execute\n", *mode)
		return 2
	}
	if flags.NArg() == 0 {
		fmt.Fprintf(stderr, "bot-sessions start: name at least one issue number\n%s\n", startUsage)
		return 2
	}
	var issues []int
	seen := map[int]bool{}
	for _, a := range flags.Args() {
		n, err := strconv.Atoi(a)
		switch {
		case err != nil && strings.HasPrefix(a, "-"):
			// The flag package stops at the first issue number.
			fmt.Fprintf(stderr, "bot-sessions start: put %s before the issue numbers\n%s\n", a, startUsage)
			return 2
		case err != nil || n < 1:
			fmt.Fprintf(stderr, "bot-sessions start: %q is not an issue number\n", a)
			return 2
		case !seen[n]:
			seen[n] = true
			issues = append(issues, n)
		}
	}
	if !preflight("start", stderr) {
		return 1
	}
	if err := start(issues, *mode, stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions start: %v\n", err)
		return 1
	}
	return 0
}

func start(issues []int, mode string, stdout io.Writer) error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	root = filepath.FromSlash(root)
	cfg, err := loadConfig(root)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is missing; run bot-sessions init", configFile)
	}
	if err != nil {
		return err
	}
	// Plan files live in the main worktree, so every worktree shares them.
	worktrees, err := worktreePaths()
	if err != nil {
		return err
	}
	planRoot := filepath.FromSlash(worktrees[0])
	sessions, err := plannedSessions(root, planRoot, cfg, issues, mode)
	if err != nil {
		return err
	}

	if err := ensurePlanFolder(planRoot, planFolder(cfg.PlanFile), stdout); err != nil {
		return err
	}
	var argvs [][]string
	detached := false
	switch {
	case goos == "windows":
		argvs = wtCommands(sessions)
	case os.Getenv("TMUX") != "":
		argvs = tmuxCommands(sessions, "", false)
	default:
		detached = true
		argvs = tmuxCommands(sessions, "="+tmuxSession+":", !hasTmuxSession())
	}
	for i, argv := range argvs {
		if err := startCommand(argv); err != nil {
			return fmt.Errorf("%s: %v", argv[0], err)
		}
		fmt.Fprintf(stdout, "started %s: %s\n", sessions[i].name, sessions[i].prompt)
	}
	if detached {
		fmt.Fprintf(stdout, "to see the sessions, run: tmux attach -t %s\n", tmuxSession)
	}
	return nil
}

// tmuxSession is the detached session that holds the windows when start runs
// outside tmux.
const tmuxSession = "bot-sessions"

// tmuxCommands opens one tmux window per session in target, or in the
// current tmux session when target is empty. With create, the first window
// creates the detached session tmuxSession instead, so it holds no extra
// window with a shell.
func tmuxCommands(sessions []session, target string, create bool) [][]string {
	var argvs [][]string
	for i, s := range sessions {
		argv := []string{"tmux", "new-window"}
		if target != "" {
			argv = append(argv, "-t", target)
		}
		if create && i == 0 {
			argv = []string{"tmux", "new-session", "-d", "-s", tmuxSession}
		}
		argvs = append(argvs, append(append(argv, "-n", s.name, "-c", s.dir), claudeArgs(s)...))
	}
	return argvs
}

// plannedSessions picks each issue's mode: execute when its plan file exists
// in planRoot, the main worktree, plan when it is missing, and mode for every
// issue when mode is set. Each session opens in root.
func plannedSessions(root, planRoot string, cfg Config, issues []int, mode string) ([]session, error) {
	repo := filepath.Base(root)
	var sessions []session
	for _, n := range issues {
		num := strconv.Itoa(n)
		m := mode
		if m == "" {
			planFile := filepath.Join(planRoot, filepath.FromSlash(strings.ReplaceAll(cfg.PlanFile, "{n}", num)))
			_, err := os.Stat(planFile)
			switch {
			case err == nil:
				m = "execute"
			case errors.Is(err, fs.ErrNotExist):
				m = "plan"
			default:
				return nil, err
			}
		}
		prompt := cfg.PlanPrompt
		if m == "execute" {
			prompt = cfg.ExecutePrompt
		}
		sessions = append(sessions, session{
			name:   fmt.Sprintf("%s/%s (%s)", repo, num, m),
			prompt: strings.ReplaceAll(prompt, "{n}", num),
			dir:    root,
		})
	}
	return sessions, nil
}

// claudeArgs uses --remote-control=name because the flag's value is optional
// and would otherwise take the prompt.
func claudeArgs(s session) []string {
	return []string{"claude", "--remote-control=" + s.name, "--name", s.name, s.prompt}
}

// wtCommands opens one Windows Terminal tab per session. wt splits its
// command line into commands at each ;, so a literal ; is written \;.
func wtCommands(sessions []session) [][]string {
	var argvs [][]string
	for _, s := range sessions {
		argv := append([]string{"wt", "-w", "0", "new-tab", "--title", s.name, "-d", s.dir, "--"}, claudeArgs(s)...)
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
	msg := "created " + abs
	err := exec.Command("git", "-C", root, "check-ignore", "-q", folder+"/").Run()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		entry := "/" + folder + "/"
		if err := appendGitignore(filepath.Join(root, ".gitignore"), entry); err != nil {
			return err
		}
		msg += ", added " + entry + " to .gitignore"
	case err != nil:
		return fmt.Errorf("git check-ignore %s/: %v", folder, err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return err
	}
	fmt.Fprintln(stdout, msg)
	return nil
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
