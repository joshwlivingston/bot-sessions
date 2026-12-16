//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// startDetached starts the command in its own session, so that closing the
// terminal leaves it running.
func startDetached(newCmd func() *exec.Cmd) (*exec.Cmd, error) {
	cmd := newCmd()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd, cmd.Start()
}
