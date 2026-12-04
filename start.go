package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

func init() {
	commands = append(commands, command{
		name:    "start",
		summary: "open a plan or execute session for each issue",
		run:     runStart,
	})
}

// These are variables so tests can run start without opening terminals.
var (
	goos         = runtime.GOOS
	lookPath     = exec.LookPath
	startCommand = func(argv []string) error {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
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
	for _, a := range flags.Args() {
		n, err := strconv.Atoi(a)
		if err != nil || n < 1 {
			fmt.Fprintf(stderr, "bot-sessions start: %q is not an issue number\n", a)
			return 2
		}
		issues = append(issues, n)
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
	sessions, err := plannedSessions(root, cfg, issues, mode)
	if err != nil {
		return err
	}

	var tool string
	var argvs [][]string
	switch goos {
	case "windows":
		tool, argvs = "wt", wtCommands(sessions)
	default:
		return fmt.Errorf("starting sessions on %s is not supported", goos)
	}
	for _, t := range []string{"claude", tool} {
		if _, err := lookPath(t); err != nil {
			return fmt.Errorf("%s is not installed or not on PATH", t)
		}
	}
	for i, argv := range argvs {
		if err := startCommand(argv); err != nil {
			return fmt.Errorf("%s: %v", argv[0], err)
		}
		fmt.Fprintf(stdout, "started %s: %s\n", sessions[i].name, sessions[i].prompt)
	}
	return nil
}

// plannedSessions picks each issue's mode: execute when its plan file exists,
// plan when it is missing, and mode for every issue when mode is set.
func plannedSessions(root string, cfg Config, issues []int, mode string) ([]session, error) {
	repo := filepath.Base(root)
	var sessions []session
	for _, n := range issues {
		num := strconv.Itoa(n)
		m := mode
		if m == "" {
			planFile := filepath.Join(root, filepath.FromSlash(strings.ReplaceAll(cfg.PlanFile, "{n}", num)))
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
