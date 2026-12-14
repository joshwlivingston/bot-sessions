package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/guard"
	"github.com/spf13/cobra"
)

func newSessionCmd() *cobra.Command {
	var opts sessionOptions
	const summary = "run Claude Code in a session's tab and clean up when it exits"
	cmd := &cobra.Command{
		Use:    strings.TrimPrefix(sessionSynopsis, "bot-sessions "),
		Short:  summary,
		Long:   summary + "\n\nEach tab that bot-sessions start or bot-sessions issue draft opens runs this command.",
		Hidden: true,
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return runSession(opts, args, stdout, stderr)
		}),
	}
	flags := cmd.Flags()
	// Claude Code's own flags follow its name.
	flags.SetInterspersed(false)
	flags.IntVar(&opts.issue, "issue", 0, "the session's issue")
	flags.StringVar(&opts.mode, "mode", "", "the session's mode: plan, build, review or draft")
	flags.StringVar(&opts.promptFile, "prompt-file", "", "in draft mode, the file that holds the first prompt")
	return cmd
}

const sessionSynopsis = "bot-sessions session (--issue N --mode plan|build|review | --mode draft --prompt-file PATH) -- claude ARGS..."

type sessionOptions struct {
	issue int
	mode  string
	// promptFile holds a draft session's first prompt. The wrapper reads
	// it, instead of taking the prompt as an argument, so a message with
	// newlines skips the quoting that wt and tmux do.
	promptFile string
}

// modeEnv holds the session's mode, which guard reads.
const modeEnv = guard.ModeEnv

// runSession is the program in each tab that start or issue draft opens. It
// records its own PID and Claude Code's, waits for Claude Code to exit and
// cleans up. It exits with status 0 so the terminal closes the tab.
func runSession(opts sessionOptions, args []string, stdout, stderr io.Writer) int {
	valid := opts.issue >= 1 && opts.promptFile == ""
	if opts.mode == "draft" {
		valid = opts.issue == 0 && opts.promptFile != ""
	}
	if !valid || len(args) == 0 {
		fmt.Fprintln(stderr, "usage: "+sessionSynopsis)
		return 2
	}
	if !slices.Contains(sessionModes, opts.mode) {
		fmt.Fprintf(stderr, "bot-sessions session: --mode is %q; use plan, build, review or draft\n", opts.mode)
		return 2
	}
	if err := wrapSession(opts, args, stdout, stderr); err != nil {
		if _, serr := os.Stat(opts.promptFile); opts.promptFile != "" && serr == nil {
			err = fmt.Errorf("%v; the first prompt stays in %s", err, opts.promptFile)
		}
		fmt.Fprintf(stderr, "bot-sessions session: %v\n", err)
		pause(stdout)
	}
	return 0
}

func wrapSession(opts sessionOptions, argv []string, stdout, stderr io.Writer) error {
	if opts.promptFile != "" {
		prompt, err := os.ReadFile(opts.promptFile)
		if err != nil {
			return err
		}
		argv = append(argv, string(prompt))
	}
	worktree, err := os.Getwd()
	if err != nil {
		return err
	}
	worktrees, err := git.WorktreePaths("")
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
	argv = withSessionSettings(argv, self, opts.mode, repoGuard, repoRules)
	cmd := sessionCommand(argv)
	cmd.Dir = worktree
	// A later value wins, so a mode inherited from an outer session is
	// replaced.
	cmd.Env = append(os.Environ(), modeEnv+"="+opts.mode)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	// The file stays until Claude Code starts, so a failed start keeps the
	// message.
	if opts.promptFile != "" {
		os.Remove(opts.promptFile)
	}
	rec := sessionRecord{
		Issue:      opts.issue,
		Mode:       opts.mode,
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

// sessionCommand builds the command that runs argv. Claude Code starts
// through internal/claude. Tests put a fake Claude Code in argv[0].
func sessionCommand(argv []string) *exec.Cmd {
	if argv[0] == claude.Program {
		return claude.Command(context.Background(), argv[1:]...)
	}
	return exec.Command(argv[0], argv[1:]...)
}

// withSessionSettings adds the session's settings right after argv[0]: the
// guard hooks, one SessionStart hook per rules call, and in a build session
// the review-gate Stop hook, which a review session runs with --branch. When
// the repository's settings already run guard or a rules call, the session
// leaves out its own, so each runs once. The wrapper adds
// the settings, instead of claudeArgs, so the JSON skips the quoting that wt
// and tmux do.
func withSessionSettings(argv []string, self, mode string, repoGuard bool, repoRules map[string]bool) []string {
	program := fmt.Sprintf("%q", filepath.ToSlash(self))
	guard, gate := program+" guard", ""
	if repoGuard {
		guard = ""
	}
	var rules []string
	for _, call := range rulesCalls() {
		if !repoRules[call] {
			rules = append(rules, program+" "+call)
		}
	}
	switch mode {
	case "build":
		gate = program + " review-gate"
	case "review":
		gate = program + " review-gate --branch"
	}
	if guard == "" && len(rules) == 0 && gate == "" {
		return argv
	}
	out := []string{argv[0], "--settings", sessionSettings(guard, rules, gate)}
	return append(out, argv[1:]...)
}

// sessionSettings holds only hooks, which Claude Code merges into every
// other settings level instead of replacing them. The guard hooks run
// guardCommand, the SessionStart hooks run rulesCommands, and the Stop hook
// runs gateCommand. Each is left out when it is empty.
func sessionSettings(guardCommand string, rulesCommands []string, gateCommand string) string {
	hooks := map[string]any{}
	if guardCommand != "" {
		hooks = managedSettings(guardCommand)["hooks"].(map[string]any)
	}
	if len(rulesCommands) > 0 {
		hooks["SessionStart"] = rulesHooks(rulesCommands)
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
