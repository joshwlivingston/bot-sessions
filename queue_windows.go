package main

import (
	"os/exec"
	"syscall"
)

const (
	createBreakawayFromJob = 0x01000000
	createNoWindow         = 0x08000000
)

// startDetached starts the command on a hidden console of its own, outside
// this process's job, so that closing the terminal leaves it running. Each
// program that the command runs shares that console and opens no window. A
// job that forbids breakaway fails the start, and the command then starts
// inside the job.
func startDetached(newCmd func() *exec.Cmd) (*exec.Cmd, error) {
	flags := uint32(createNoWindow | syscall.CREATE_NEW_PROCESS_GROUP)
	cmd := newCmd()
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags | createBreakawayFromJob}
	if err := cmd.Start(); err == nil {
		return cmd, nil
	}
	cmd = newCmd()
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
	return cmd, cmd.Start()
}
