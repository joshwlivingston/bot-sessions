//go:build !windows

package codex

import (
	"context"
	"os/exec"
)

// Command builds the command that runs argv.
func (Codex) Command(argv []string) *exec.Cmd {
	return command(context.Background(), argv)
}

// command is Command with a context that kills the process when it ends.
func command(ctx context.Context, argv []string) *exec.Cmd {
	return exec.CommandContext(ctx, argv[0], argv[1:]...)
}
