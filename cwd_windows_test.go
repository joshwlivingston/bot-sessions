package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

// waitForProcessIn waits until processesIn(dir) lists pid, because a process
// sets its current folder as it starts.
func waitForProcessIn(t *testing.T, dir string, pid int) []process {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		found := processesIn(dir)
		if slices.ContainsFunc(found, func(p process) bool { return p.pid == pid }) || time.Now().After(deadline) {
			return found
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestProcessesIn(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	inside := helperCommand("sleep")
	inside.Dir = sub
	if err := inside.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { inside.Process.Kill(); inside.Wait() })
	outside, _ := startHelper(t, "sleep")

	found := waitForProcessIn(t, dir, inside.Process.Pid)
	want := process{inside.Process.Pid, filepath.Base(os.Args[0])}
	if !slices.Contains(found, want) {
		t.Errorf("processesIn = %v, want it to hold %v", found, want)
	}
	if slices.ContainsFunc(found, func(p process) bool { return p.pid == outside }) {
		t.Errorf("processesIn = %v, want it without the helper outside, %d", found, outside)
	}

	ping := `C:\Windows\SysWOW64\PING.EXE`
	if _, err := os.Stat(ping); err != nil {
		t.Skip("32-bit Windows programs are missing")
	}
	cmd := exec.Command(ping, "-n", "60", "127.0.0.1")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	found = waitForProcessIn(t, dir, cmd.Process.Pid)
	if want := (process{cmd.Process.Pid, "PING.EXE"}); !slices.Contains(found, want) {
		t.Errorf("processesIn = %v, want it to hold the 32-bit %v", found, want)
	}
}

func TestOtherProcessesAsksTheRunner(t *testing.T) {
	dir := t.TempDir()
	wrapper := helperCommand("sleep")
	wrapper.Dir = dir
	if err := wrapper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wrapper.Process.Kill(); wrapper.Wait() })
	pid := wrapper.Process.Pid
	waitForProcessIn(t, dir, pid)
	rec := sessionRecord{Worktree: dir, WrapperPID: pid, ClaudePID: pid}
	listed := func(p process) bool { return p.pid == pid }

	oldRunner := newRunner
	t.Cleanup(func() { newRunner = oldRunner })
	newRunner = func() runner.Runner { return &countdownRunner{checks: 1 << 30} }
	if got := otherProcesses(rec); slices.ContainsFunc(got, listed) {
		t.Errorf("otherProcesses = %v with the wrapper running, want it without %d", got, pid)
	}
	newRunner = func() runner.Runner { return &countdownRunner{} }
	if got := otherProcesses(rec); !slices.ContainsFunc(got, listed) {
		t.Errorf("otherProcesses = %v with the wrapper ended, want it to hold %d", got, pid)
	}
}

func TestCurrentDirChars(t *testing.T) {
	for length, want := range map[uint16]int{0: 0, 1: 0, 3: 1, 8: 4, maxCurrentDirectoryLength: 32767, maxCurrentDirectoryLength + 1: 0} {
		if got := currentDirChars(length); got != want {
			t.Errorf("currentDirChars(%d) = %d, want %d", length, got, want)
		}
	}
}
