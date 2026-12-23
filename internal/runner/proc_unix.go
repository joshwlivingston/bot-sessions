//go:build !windows

package runner

import (
	"errors"
	"syscall"
	"time"
)

// Alive reports whether pid runs. started only matters on Windows, which
// reuses PIDs soon after a process ends.
func Alive(pid int, started time.Time) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// killTree ends pid's process group when pid leads one, which is the case
// for the command that tmux runs in a window, and waits for pid to end.
// SIGHUP is what closing the window sends. It leaves alone a process that
// Alive rejects for started.
func killTree(pid int, started time.Time, wait time.Duration) error {
	if !Alive(pid, started) {
		return nil
	}
	target := pid
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid {
		target = -pid
	}
	if err := syscall.Kill(target, syscall.SIGHUP); err != nil && !errors.Is(err, syscall.ESRCH) {
		return &KillError{pid, err, ""}
	}
	if WaitDead(pid, started, wait) == nil {
		return nil
	}
	if err := syscall.Kill(target, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return &KillError{pid, err, ""}
	}
	return WaitDead(pid, started, wait)
}

// SharesConsole is false, because only Windows has consoles.
func SharesConsole(int) bool { return false }
