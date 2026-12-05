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
		run:     runSession,
	})
}

// runSession is the program in each tab that start opens. It records its
// own PID and Claude Code's, waits for Claude Code to exit and cleans up. It
// exits with status 0 so the terminal closes the tab.
func runSession(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("bot-sessions session", flag.ContinueOnError)
	flags.SetOutput(stderr)
	issue := flags.Int("issue", 0, "the session's issue")
	mode := flags.String("mode", "", "the session's mode: plan or execute")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *issue < 1 || flags.NArg() == 0 {
		fmt.Fprintln(stderr, "usage: bot-sessions session -issue N -mode plan|execute -- claude ARGS...")
		return 2
	}
	if err := wrapSession(*issue, *mode, flags.Args(), stdout, stderr); err != nil {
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
	argv = withSessionSettings(argv, self, mode == "execute")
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
// review-gate Stop hook. The wrapper adds them, instead of claudeArgs, so the
// JSON skips the quoting that wt and tmux do.
func withSessionSettings(argv []string, self string, execute bool) []string {
	program := fmt.Sprintf("%q", filepath.ToSlash(self))
	gate := ""
	if execute {
		gate = program + " review-gate"
	}
	out := []string{argv[0], "--settings", sessionSettings(program+" guard", gate)}
	return append(out, argv[1:]...)
}

// sessionSettings holds only ask rules and hooks, which Claude Code merges
// into every other settings level instead of replacing them. The Stop hook
// runs gateCommand and is left out when gateCommand is empty.
func sessionSettings(guardCommand, gateCommand string) string {
	settings := managedSettings(guardCommand)
	if gateCommand != "" {
		settings["hooks"].(map[string]any)["Stop"] = []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": gateCommand}},
		}}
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
