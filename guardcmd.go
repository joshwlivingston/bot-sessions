package main

import (
	"io"

	"github.com/joshwlivingston/bot-sessions/internal/guard"
	"github.com/spf13/cobra"
)

func newGuardCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "guard",
		Short:  "Claude Code hook that shows a GitHub write in the permission prompt",
		Long:   "Claude Code hook that shows a GitHub write in the permission prompt\n\nClaude Code runs this command as a PreToolUse hook. It reads the hook's JSON from standard input.",
		Hidden: true,
		RunE: runE(func(_ []string, stdout, stderr io.Writer) int {
			return guard.Run(stdin, stdout, stderr)
		}),
	}
}
