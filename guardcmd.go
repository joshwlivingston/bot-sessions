package main

import (
	"io"

	"github.com/joshwlivingston/bot-sessions/internal/guard"
	"github.com/spf13/cobra"
)

func newGuardCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:    "guard",
		Short:  "show a bot-sessions command in the permission prompt",
		Long:   "show a bot-sessions command in the permission prompt\n\nClaude Code runs this command as a PreToolUse hook. It reads the hook's JSON from standard input.",
		Hidden: true,
		RunE: runE(func(_ []string, stdout, stderr io.Writer) int {
			return guard.Run(e.stdin, stdout, stderr)
		}),
	}
}
