package main

import (
	"errors"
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
	detachedProcess                = 0x8
)

// interrupt sends Ctrl+C to pid's console from a separate bot-sessions,
// which needs no console of its own to attach to pid's.
var interrupt = func(pid int) error {
	self, err := selfPath()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, "interrupt", strconv.Itoa(pid))
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess}
	if out, err := cmd.CombinedOutput(); err != nil {
		return &killError{pid, err, string(out)}
	}
	return nil
}

// sharesConsole reports whether pid runs on this process's console, where
// Ctrl+C would reach this process too.
func sharesConsole(pid int) bool {
	return slices.Contains(consoleProcesses(), uint32(pid))
}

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
// It sends Ctrl+C to pid's console first, so Claude Code can end its Remote
// Control session, and forces the tree to end when pid still runs after
// killWait. After a clean exit it forces the processes pid started that
// still run, because one can hold the worktree open. It leaves alone a
// process that processAlive rejects for started. taskkill finds the process
// by PID, so a PID reused between the check and taskkill would still be
// ended; the window is the few milliseconds between them.
func killTree(pid int, started time.Time) error {
	if !processAlive(pid, started) {
		return nil
	}
	if !sharesConsole(pid) {
		// taskkill /T can't find the tree once pid has exited.
		children := descendants(pid)
		if interrupt(pid) == nil && waitDead(pid, started) == nil {
			var errs []error
			for c, created := range children {
				// descendants already holds the tree. /T would also
				// reach orphans that its creation-time check leaves out.
				errs = append(errs, force(c, created))
			}
			return errors.Join(errs...)
		}
	}
	return force(pid, started, "/T")
}

func force(pid int, started time.Time, flags ...string) error {
	if !processAlive(pid, started) {
		return nil
	}
	args := append(flags, "/F", "/PID", strconv.Itoa(pid))
	out, err := exec.Command("taskkill", args...).CombinedOutput()
	if err != nil && processAlive(pid, started) {
		return &killError{pid, err, string(out)}
	}
	return waitDead(pid, started)
}

// descendants lists the processes that pid started, and theirs in turn,
// with the time each was created. A process that outlives its parent keeps
// the parent's PID, so a child must be created after its parent to count.
func descendants(pid int) map[int]time.Time {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer syscall.CloseHandle(snap)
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

func processCreated(pid int) (time.Time, bool) {
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return time.Time{}, false
	}
	defer syscall.CloseHandle(h)
	var created, exited, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return time.Time{}, false
	}
	return time.Unix(0, created.Nanoseconds()), true
}
