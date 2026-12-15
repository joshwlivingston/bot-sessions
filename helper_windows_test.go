package main

import (
	"syscall"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

func groupAttr() *syscall.SysProcAttr { return nil }

// allowCtrlC undoes an ignore of Ctrl+C inherited from the process that
// runs the tests.
func allowCtrlC() { kernel32.NewProc("SetConsoleCtrlHandler").Call(0, 0) }

// processStarted returns the time pid was created.
func processStarted(pid int) time.Time {
	started, _ := runner.Created(pid)
	return started
}
