package main

import (
	"io"

	"github.com/joshwlivingston/bot-sessions/internal/guard"
)

func init() {
	commands = append(commands, command{
		name:    "guard",
		summary: "Claude Code hook that shows a GitHub write in the permission prompt",
		hidden:  true,
		usage:   "bot-sessions guard",
		notes:   "Claude Code runs this command as a PreToolUse hook. It reads the hook's JSON from standard input.",
		run: func(_ []string, stdout, stderr io.Writer) int {
			return guard.Run(stdin, stdout, stderr)
		},
	})
}
