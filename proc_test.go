package main

import (
	"bufio"
	"strconv"
	"strings"
	"testing"
	"time"
)

// startHelper starts a helper process in its own process group and reaps it
// when it ends, so a dead process never lingers as a zombie.
func startHelper(t *testing.T, mode string) (int, *bufio.Reader) {
	t.Helper()
	cmd := helperCommand(mode)
	cmd.SysProcAttr = groupAttr()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait()
	t.Cleanup(func() { cmd.Process.Kill() })
	return cmd.Process.Pid, bufio.NewReader(out)
}

func TestKillTree(t *testing.T) {
	control, _ := startHelper(t, "sleep")
	parent, out := startHelper(t, "tree")
	line, err := out.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if processAlive(child, time.Time{}) {
			killTree(child, time.Time{})
		}
	})
	for _, pid := range []int{control, parent, child} {
		if !processAlive(pid, time.Time{}) {
			t.Fatalf("process %d is not running before killTree", pid)
		}
	}
	if err := killTree(parent, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if processAlive(parent, time.Time{}) {
		t.Error("parent still runs")
	}
	if err := waitDead(child, time.Time{}); err != nil {
		t.Errorf("child: %v", err)
	}
	if !processAlive(control, time.Time{}) {
		t.Error("control process ended")
	}
}

func TestProcessAliveRejectsLaterProcess(t *testing.T) {
	before := time.Now().Add(-time.Hour)
	pid, _ := startHelper(t, "sleep")
	if !processAlive(pid, time.Now().Add(time.Hour)) {
		t.Error("processAlive = false for a process created before started")
	}
	if got, want := processAlive(pid, before), !isWindows(); got != want {
		t.Errorf("processAlive for a process created after started = %v, want %v", got, want)
	}
	oldWait := killWait
	killWait = 100 * time.Millisecond
	t.Cleanup(func() { killWait = oldWait })
	if err := waitDead(pid, time.Time{}); err == nil {
		t.Error("waitDead = nil for a running process")
	}
	if err := waitDead(pid, before); (err == nil) != isWindows() {
		t.Errorf("waitDead for a later process = %v, want nil only on Windows", err)
	}
	killWait = oldWait
	if err := killTree(pid, before); err != nil || processAlive(pid, time.Time{}) != isWindows() {
		t.Errorf("after killTree for a later process: err = %v, running = %v, want running only on Windows", err, processAlive(pid, time.Time{}))
	}
	if processAlive(0, time.Time{}) {
		t.Error("processAlive(0) = true")
	}
}
