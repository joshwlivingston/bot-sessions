package main

import (
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

const (
	processQueryLimitedInformation = 0x1000
	synchronize                    = 0x00100000
	waitTimeout                    = 0x102
)

// processAlive reports whether pid runs. With a nonzero started, a process
// created after started has reused the PID and doesn't count, because
// Windows hands out PIDs again soon after a process ends.
func processAlive(pid int, started time.Time) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation|synchronize, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	// A process handle is signaled once the process ends. The exit code
	// can't tell, because a process may exit with STILL_ACTIVE's value.
	if ev, err := syscall.WaitForSingleObject(h, 0); err != nil || ev != waitTimeout {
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
// It leaves alone a process that processAlive rejects for started. taskkill
// finds the process by PID, so a PID reused between the check and taskkill
// would still be ended; the window is the few milliseconds between them.
func killTree(pid int, started time.Time) error {
	if !processAlive(pid, started) {
		return nil
	}
	out, err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).CombinedOutput()
	if err != nil && processAlive(pid, started) {
		return &killError{pid, err, string(out)}
	}
	return waitDead(pid, started)
}
