package main

import (
	_ "embed"
	"fmt"
	"io"
	"os"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/codex"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

// setupPrompt is the first prompt of the session that bot-sessions setup
// opens.
//
//go:embed setupprompt.md
var setupPrompt string

func newSetupCmd(e *env) *cobra.Command {
	const summary = "open a session that checks this repository before it adopts bot-sessions"
	cmd := &cobra.Command{
		Use:         "setup",
		Short:       summary,
		Long:        summary + "\n\nThe session runs the selected provider in this terminal and folder. It reports the bot-sessions doctor warnings and failures, the rules and hooks that conflict with bot-sessions, the repository's issue settings and labels, the token's access to blockers and parents, the issue templates that conflict with the shared rules, and the open issues without the bot-sessions label. It changes no file and makes no GitHub write. It ends with one bot-sessions draft command for each change that it proposes. In Claude Code, bot-sessions approval asks before each one runs.",
		Args:        cobra.NoArgs,
		Annotations: toolsAnnotation("git", "claude"),
		RunE: runE(func(_ []string, stdout, stderr io.Writer) int {
			return e.runSetup(stdout, stderr)
		}),
	}
	addProviderFlags(cmd, e)
	return cmd
}

// runSetup runs the setup session in this terminal, in the folder that
// bot-sessions runs in. Its preflight leaves gh out, because the session's
// bot-sessions doctor check reports a gh problem with its fix.
func (e *env) runSetup(stdout, stderr io.Writer) int {
	if err := validateProvider(e.selectedProvider(0)); err != nil {
		fmt.Fprintf(stderr, "bot-sessions setup: %v\n", err)
		return 1
	}
	if !e.preflight("setup", stderr) {
		return 1
	}
	// wrapSession moves the process to the main worktree. The process
	// returns to its folder afterward, so a caller in the same process,
	// such as a test, keeps its folder.
	if prev, err := os.Getwd(); err == nil {
		defer func() { _ = os.Chdir(prev) }()
	}
	argv := append(append([]string{claude.Program}, e.extra...), setupPrompt)
	if e.selectedProvider(0) == codex.Program {
		argv = codex.Args(setupPrompt, e.extra...)
	}
	opts := opening{Session: &session.Session{Mode: session.SetupMode}}
	if err := e.wrapSession(opts, argv, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "bot-sessions setup: %v\n", err)
		return 1
	}
	return 0
}
