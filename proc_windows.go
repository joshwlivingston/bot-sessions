package main

import (
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

const (
	processQueryLimitedInformation = 0x1000
	stillActive                    = 259
)

// processAlive reports whether pid runs. With a nonzero started, a process
// created after started has reused the PID and doesn't count, because
// Windows hands out PIDs again soon after a process ends.
func processAlive(pid int, started time.Time) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil || code != stillActive {
		return false
	}
	if !started.IsZero() {
		var created, exited, kernel, user syscall.Filetime
		if err := syscall.GetProcessTimes(h, &created, &exited, &kernel, &user); err == nil &&
			time.Unix(0, created.Nanoseconds()).After(started) {
			return false
		}
	}
	return true
}

// killTree ends pid and every process it started, and waits for pid to end.
func killTree(pid int) error {
	out, err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).CombinedOutput()
	if err != nil && processAlive(pid, time.Time{}) {
		return &killError{pid, err, string(out)}
	}
	return waitDead(pid)
}
