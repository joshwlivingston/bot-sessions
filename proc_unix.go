//go:build !windows

package main

import (
	"errors"
	"syscall"
	"time"
)

// processAlive reports whether pid runs. started only matters on Windows,
// which reuses PIDs soon after a process ends.
func processAlive(pid int, started time.Time) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// killTree ends pid's process group when pid leads one, which is the case
// for the command that tmux runs in a window, and waits for pid to end.
// SIGHUP is what closing the window sends. It leaves alone a process that
// processAlive rejects for started.
func killTree(pid int, started time.Time) error {
	if !processAlive(pid, started) {
		return nil
	}
	target := pid
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid {
		target = -pid
	}
	if err := syscall.Kill(target, syscall.SIGHUP); err != nil && !errors.Is(err, syscall.ESRCH) {
		return &killError{pid, err, ""}
	}
	if waitDead(pid, started) == nil {
		return nil
	}
	if err := syscall.Kill(target, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return &killError{pid, err, ""}
	}
	return waitDead(pid, started)
}

// otherProcesses returns nil, because git removes a worktree that a
// process works in on Linux and macOS.
func otherProcesses(rec sessionRecord) []process { return nil }
