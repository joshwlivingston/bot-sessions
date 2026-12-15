package main

import (
	"os/exec"
	"strconv"
	"syscall"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

const detachedProcess = 0x8

// interrupt sends Ctrl+C to pid's console from a separate bot-sessions,
// which starts without a console of its own so that it can attach to pid's.
var interrupt = func(pid int) error {
	self, err := selfPath()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, "interrupt", strconv.Itoa(pid))
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess}
	if out, err := cmd.CombinedOutput(); err != nil {
		return &runner.KillError{PID: pid, Err: err, Output: string(out)}
	}
	return nil
}
