package main

import (
	"io"

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/spf13/cobra"
)

func newApprovalCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:    "approval",
		Short:  "show a bot-sessions command in the permission prompt",
		Long:   "show a bot-sessions command in the permission prompt\n\nClaude Code runs this command as a PreToolUse hook. It reads the hook's JSON from standard input.",
		Hidden: true,
		RunE: runE(func(_ []string, stdout, stderr io.Writer) int {
			return approval.Run(e.stdin, stdout, stderr)
		}),
	}
}
