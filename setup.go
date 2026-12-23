package main

import (
	_ "embed"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

// setupPrompt is the first prompt of the session that bot-sessions setup
// opens, with {{agent}} in place of the session's agent.
//
//go:embed setupprompt.md
var setupPrompt string

// setupText is the setup prompt for the agent named agent.
func setupText(agent string) string {
	return strings.ReplaceAll(setupPrompt, "{{agent}}", agent)
}

func newSetupCmd(e *env) *cobra.Command {
	const summary = "open a session that checks this repository before it adopts bot-sessions"
	cmd := &cobra.Command{
		Use:         "setup",
		Short:       summary,
		Long:        summary + "\n\nThe session runs the selected agent in this terminal and folder. It reports the bot-sessions doctor warnings and failures, the rules and hooks that conflict with bot-sessions, the repository's issue settings and labels, the token's access to blockers and parents, the issue templates that conflict with the shared rules, and the open issues without the bot-sessions label. It changes no file and makes no GitHub write. Claude Code runs with its file-editing tools turned off. Codex CLI runs in its workspace-write sandbox, and its automatic reviewer answers Codex's approval requests. The prompt limits the session to commands that read. It ends with one bot-sessions draft command for each change that it proposes. The selected agent asks for approval before each one runs.",
		Args:        cobra.NoArgs,
		Annotations: withoutApproval(toolsAnnotation("git")),
		RunE: runE(func(_ []string, stdout, stderr io.Writer) int {
			return e.runSetup(stdout, stderr)
		}),
	}
	addAgentFlags(cmd, e)
	return cmd
}

// runSetup runs the setup session in this terminal, in the folder that
// bot-sessions runs in. Its preflight leaves gh out, because the session's
// bot-sessions doctor check reports a gh problem with its fix.
func (e *env) runSetup(stdout, stderr io.Writer) int {
	c, _, err := e.sessionChoice(0, session.SetupMode)
	if err == nil {
		err = e.requireAgents(c.Agent)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions setup: %v\n", err)
		return 1
	}
	if !e.preflight("setup", stderr) {
		return 1
	}
	a, err := e.agentNamed(c.Agent)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions setup: %v\n", err)
		return 1
	}
	extra, used := e.modelArgs(c)
	if !used {
		c.Model, c.Effort = "", ""
	}
	if err := e.wrapSetupSession(c, a.Args("", setupText(a.Name()), extra), stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "bot-sessions setup: %v\n", err)
		return 1
	}
	return 0
}

// wrapSetupSession runs a setup session with argv. Its record keeps c's
// model and effort, because each issue that the session files takes its
// last choice from that record. wrapSession moves the process to the main
// worktree. The process returns to its folder afterward, so a caller in the
// same process, such as a test, keeps its folder.
func (e *env) wrapSetupSession(c choice, argv []string, stdout, stderr io.Writer) error {
	if prev, err := os.Getwd(); err == nil {
		defer func() { _ = os.Chdir(prev) }()
	}
	opts := opening{Session: &session.Session{Mode: session.SetupMode, Model: c.Model, Effort: c.Effort}}
	return e.wrapSession(&opts, argv, stdout, stderr)
}
