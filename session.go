package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

func newSessionCmd() *cobra.Command {
	var opts sessionOptions
	const summary = "run Claude Code in a session's tab and clean up when it exits"
	cmd := &cobra.Command{
		Use:    strings.TrimPrefix(sessionSynopsis, "bot-sessions "),
		Short:  summary,
		Long:   summary + "\n\nEach tab that start opens runs this command.",
		Hidden: true,
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return runSession(opts, args, stdout, stderr)
		}),
	}
	flags := cmd.Flags()
	// Claude Code's own flags follow its name.
	flags.SetInterspersed(false)
	flags.IntVar(&opts.issue, "issue", 0, "the session's issue")
	flags.StringVar(&opts.mode, "mode", "", "the session's mode: plan or execute")
	return cmd
}

const sessionSynopsis = "bot-sessions session --issue N --mode plan|execute -- claude ARGS..."

type sessionOptions struct {
	issue int
	mode  string
}

// runSession is the program in each tab that start opens. It records its
// own PID and Claude Code's, waits for Claude Code to exit and cleans up. It
// exits with status 0 so the terminal closes the tab.
func runSession(opts sessionOptions, args []string, stdout, stderr io.Writer) int {
	if opts.issue < 1 || len(args) == 0 {
		fmt.Fprintln(stderr, "usage: "+sessionSynopsis)
		return 2
	}
	if err := wrapSession(opts.issue, opts.mode, args, stdout, stderr); err != nil {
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
	repoGuard, repoRules := repoHooks(worktree, self)
	argv = withSessionSettings(argv, self, mode == "execute", repoGuard, repoRules)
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
// guard hooks, one SessionStart hook per part of the shared rules, and in an
// execute session the review-gate Stop hook. When the repository's settings
// already run guard or the rules, the session leaves out its own, so each
// runs once. The wrapper adds the settings, instead of claudeArgs, so the
// JSON skips the quoting that wt and tmux do.
func withSessionSettings(argv []string, self string, execute, repoGuard, repoRules bool) []string {
	program := fmt.Sprintf("%q", filepath.ToSlash(self))
	guard, rules, gate := program+" guard", program, ""
	if repoGuard {
		guard = ""
	}
	if repoRules {
		rules = ""
	}
	if execute {
		gate = program + " review-gate"
	}
	if guard == "" && rules == "" && gate == "" {
		return argv
	}
	out := []string{argv[0], "--settings", sessionSettings(guard, rules, gate)}
	return append(out, argv[1:]...)
}

// sessionSettings holds only hooks, which Claude Code merges into every
// other settings level instead of replacing them. The guard hooks run
// guardCommand, the SessionStart hooks run rulesProgram with rules N, and
// the Stop hook runs gateCommand. Each is left out when its command is
// empty.
func sessionSettings(guardCommand, rulesProgram, gateCommand string) string {
	hooks := map[string]any{}
	if guardCommand != "" {
		hooks = managedSettings(guardCommand)["hooks"].(map[string]any)
	}
	if rulesProgram != "" {
		hooks["SessionStart"] = rulesHooks(func(n int) string { return fmt.Sprintf("%s rules %d", rulesProgram, n) })
	}
	if gateCommand != "" {
		hooks["Stop"] = []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": gateCommand}},
		}}
	}
	settings := map[string]any{}
	if len(hooks) > 0 {
		settings["hooks"] = hooks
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
