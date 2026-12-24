package runner

import (
	"os/exec"
	"slices"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

const (
	processQueryLimitedInformation = 0x1000
	synchronize                    = 0x00100000
	waitTimeout                    = 0x102
)

// SharesConsole reports whether pid runs on this process's console, where
// Ctrl+C would reach this process too, as Claude Code does when a session
// ends itself.
func SharesConsole(pid int) bool {
	return slices.Contains(consoleProcesses(), uint32(pid))
}

// Alive reports whether pid runs. With a nonzero started, a process
// created after started has reused the PID and doesn't count, because
// Windows hands out PIDs again soon after a process ends.
func Alive(pid int, started time.Time) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation|synchronize, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() { _ = syscall.CloseHandle(h) }()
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

// killTree ends pid and every process it started at once, and waits for
// pid to end. It leaves alone a process that Alive rejects for started.
// taskkill finds the process by PID, so a PID reused between the check and
// taskkill would still be ended; the window is the few milliseconds between
// them. The caller sends Ctrl+C first, through the multiplexer, when the
// process should end cleanly.
func killTree(pid int, started time.Time, _ time.Duration) error {
	return force(pid, started, "/T")
}

// Force ends pid and every process it started at once, without Ctrl+C, and
// waits for pid to end. It leaves alone a process that Alive rejects for
// started.
func Force(pid int, started time.Time) error {
	return force(pid, started, "/T")
}

func force(pid int, started time.Time, flags ...string) error {
	if !Alive(pid, started) {
		return nil
	}
	args := append(flags, "/F", "/PID", strconv.Itoa(pid))
	out, err := exec.Command("taskkill", args...).CombinedOutput()
	if err != nil && Alive(pid, started) {
		return &KillError{pid, err, string(out)}
	}
	return WaitDead(pid, started, DefaultKillWait)
}

// Descendants lists the processes that pid started, and theirs in turn,
// with the time each was created. A process that outlives its parent keeps
// the parent's PID, so a child must be created after its parent to count.
func Descendants(pid int) map[int]time.Time {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer func() { _ = syscall.CloseHandle(snap) }()
	children := map[int][]int{}
	e := syscall.ProcessEntry32{Size: uint32(unsafe.Sizeof(syscall.ProcessEntry32{}))}
	for err := syscall.Process32First(snap, &e); err == nil; err = syscall.Process32Next(snap, &e) {
		children[int(e.ParentProcessID)] = append(children[int(e.ParentProcessID)], int(e.ProcessID))
	}
	return walkTree(pid, children, processCreated)
}

// walkTree lists pid's descendants in children, keeping a child only if
// created reports it and it was created at or after its parent.
func walkTree(pid int, children map[int][]int, created func(int) (time.Time, bool)) map[int]time.Time {
	root, ok := created(pid)
	if !ok {
		return nil
	}
	found := map[int]time.Time{}
	var walk func(parent int, parentCreated time.Time)
	walk = func(parent int, parentCreated time.Time) {
		for _, c := range children[parent] {
			t, ok := created(c)
			if _, seen := found[c]; seen || c == pid || !ok || t.Before(parentCreated) {
				continue
			}
			found[c] = t
			walk(c, t)
		}
	}
	walk(pid, root)
	return found
}

// Created returns the time pid was created, and false when pid can't be
// opened, for example because it has ended.
func Created(pid int) (time.Time, bool) {
	return processCreated(pid)
}

func processCreated(pid int) (time.Time, bool) {
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return time.Time{}, false
	}
	defer func() { _ = syscall.CloseHandle(h) }()
	var created, exited, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return time.Time{}, false
	}
	return time.Unix(0, created.Nanoseconds()), true
}
