package main

import (
	"fmt"
	"syscall"
	"time"
	"unsafe"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

func groupAttr() *syscall.SysProcAttr { return nil }

// allowCtrlC undoes an ignore of Ctrl+C inherited from the process that
// runs the tests.
func allowCtrlC() { _, _, _ = kernel32.NewProc("SetConsoleCtrlHandler").Call(0, 0) }

// processStarted returns the time pid was created.
func processStarted(pid int) time.Time {
	started, _ := runner.Created(pid)
	return started
}

// consoleState names how many processes share this process's console, or 0
// when it lacks one, and whether the console's window is visible.
func consoleState() string {
	var pids [16]uint32
	n, _, _ := kernel32.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	window, _, _ := kernel32.NewProc("GetConsoleWindow").Call()
	visible, _, _ := syscall.NewLazyDLL("user32.dll").NewProc("IsWindowVisible").Call(window)
	return fmt.Sprintf("processes %d, window visible %t", n, visible != 0)
}
