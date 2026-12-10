package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
)

func init() {
	commands = append(commands, command{
		name:    "session",
		summary: "run Claude Code in a session's tab and clean up when it exits",
		hidden:  true,
		usage:   sessionSynopsis,
		notes:   "Each tab that start opens runs this command.",
		flags:   func() *flag.FlagSet { return newSessionFlags(new(sessionOptions)) },
		run:     runSession,
	})
}

const sessionSynopsis = "bot-sessions session -issue N -mode plan|execute -- claude ARGS..."

type sessionOptions struct {
	issue int
	mode  string
}

func newSessionFlags(opts *sessionOptions) *flag.FlagSet {
	flags := flag.NewFlagSet("bot-sessions session", flag.ContinueOnError)
	flags.IntVar(&opts.issue, "issue", 0, "the session's issue")
	flags.StringVar(&opts.mode, "mode", "", "the session's mode: plan or execute")
	return flags
}

// runSession is the program in each tab that start opens. It records its
// own PID and Claude Code's, waits for Claude Code to exit and cleans up. It
// exits with status 0 so the terminal closes the tab.
func runSession(args []string, stdout, stderr io.Writer) int {
	var opts sessionOptions
	flags := newSessionFlags(&opts)
	if code, ok := parseCommandFlags("session", flags, args, stdout, stderr); !ok {
		return code
	}
	if opts.issue < 1 || flags.NArg() == 0 {
		fmt.Fprintln(stderr, "usage: "+sessionSynopsis)
		return 2
	}
	if err := wrapSession(opts.issue, opts.mode, flags.Args(), stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "bot-sessions session: %v\n", err)
		pause(stdout)
	}
	return 0
}

func wrapSession(issue int, mode string, argv []string, stdout, stderr io.Writer) error {
	worktree, err := os.Getwd()
	if err != nil {
		return err
	}
	worktrees, err := worktreePaths()
	if err != nil {
		return err
	}
	root := filepath.FromSlash(worktrees[0])
	// Windows refuses to remove a folder that a process works in.
	if err := os.Chdir(root); err != nil {
		return err
	}

	// Ctrl+C belongs to Claude Code. Notify, unlike Ignore, leaves the
	// child's handling as it is.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)

	self, err := selfPath()
	if err != nil {
		return err
	}
	argv = withSessionSettings(argv, self, mode == "execute", repoRunsGuard(worktree, self))
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = worktree
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	rec := sessionRecord{
		Issue:      issue,
		Mode:       mode,
		WrapperPID: os.Getpid(),
		ClaudePID:  cmd.Process.Pid,
		Worktree:   worktree,
		Started:    now(),
	}
	if err := register(rec); err != nil {
		fmt.Fprintf(stderr, "bot-sessions session: %v\n", err)
	}
	cmd.Wait()
	_, err = closeSession(root, rec, false, newConfirm(stdin, stdout), stdout)
	return err
}

// withSessionSettings adds the session's settings right after argv[0]: the
// GitHub check, which a repository may lack, and in an execute session the
// review-gate Stop hook. When the repository's settings already run guard,
// the session leaves out its guard hooks, so guard runs once per command.
// The wrapper adds the settings, instead of claudeArgs, so the JSON skips
// the quoting that wt and tmux do.
func withSessionSettings(argv []string, self string, execute, repoGuard bool) []string {
	program := fmt.Sprintf("%q", filepath.ToSlash(self))
	guard, gate := program+" guard", ""
	if repoGuard {
		guard = ""
	}
	if execute {
		gate = program + " review-gate"
	}
	if guard == "" && gate == "" {
		return argv
	}
	out := []string{argv[0], "--settings", sessionSettings(guard, gate)}
	return append(out, argv[1:]...)
}

// repoRunsGuard reports whether the repository's settings run this same
// bot-sessions as guard: they hold the current check, and the bot-sessions
// on the PATH is self. The repository's hook runs only the one on the PATH.
// Git Bash puts its own folders first, so a different build there can still
// run in place of self.
func repoRunsGuard(dir, self string) bool {
	if w, err := claudeSettingsWrite(dir); err != nil || w != nil {
		return false
	}
	onPath, err := lookPath("bot-sessions")
	if err != nil {
		return false
	}
	if samePath(onPath, self) {
		return true
	}
	a, errA := os.Stat(onPath)
	b, errB := os.Stat(self)
	return errA == nil && errB == nil && os.SameFile(a, b)
}

// sessionSettings holds only hooks, which Claude Code merges into every
// other settings level instead of replacing them. The guard
// hooks run guardCommand, and the Stop hook runs gateCommand. Each is left
// out when its command is empty.
func sessionSettings(guardCommand, gateCommand string) string {
	settings := managedSettings(guardCommand)
	if guardCommand == "" {
		settings["hooks"] = map[string]any{}
	}
	if gateCommand != "" {
		settings["hooks"].(map[string]any)["Stop"] = []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": gateCommand}},
		}}
	}
	if len(settings["hooks"].(map[string]any)) == 0 {
		delete(settings, "hooks")
	}
	data, err := json.Marshal(settings)
	if err != nil {
		panic(err)
	}
	return string(data)
}

// register fills in the record that start wrote, or adds one when it is
// missing.
func register(rec sessionRecord) error {
	return updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
		for i := range records {
			if samePath(records[i].Worktree, rec.Worktree) {
				records[i] = rec
				return records, nil
			}
		}
		return append(records, rec), nil
	})
}

// pause keeps the tab open until Enter, so an error stays readable.
func pause(stdout io.Writer) {
	fmt.Fprint(stdout, "Press Enter to close this tab.")
	bufio.NewReader(stdin).ReadString('\n')
}
