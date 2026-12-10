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
		run: func(_ []string, stdout, stderr io.Writer) int {
			return guard.Run(stdin, stdout, stderr)
		},
	})
}
