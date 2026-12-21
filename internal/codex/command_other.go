//go:build !windows

package codex

import "os/exec"

// Command builds the command that runs argv.
func (Codex) Command(argv []string) *exec.Cmd {
	return exec.Command(argv[0], argv[1:]...)
}
