//go:build !windows

package main

import (
	"syscall"
	"time"
)

func groupAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

func allowCtrlC() {}

// consoleState returns an empty string, because only Windows gives a
// process a console.
func consoleState() string { return "" }

// processStarted returns the zero time, because only Windows names the
// processes that keep a worktree.
func processStarted(pid int) time.Time { return time.Time{} }
