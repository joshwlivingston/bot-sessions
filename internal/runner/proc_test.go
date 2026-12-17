package runner

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestKillTree(t *testing.T) {
	t.Parallel()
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
		if Alive(child, time.Time{}) {
			_ = killTree(child, time.Time{}, interruptHelper, DefaultKillWait)
		}
	})
	for _, pid := range []int{control, parent, child} {
		if !Alive(pid, time.Time{}) {
			t.Fatalf("process %d is not running before killTree", pid)
		}
	}
	if err := killTree(parent, time.Time{}, interruptHelper, DefaultKillWait); err != nil {
		t.Fatal(err)
	}
	if Alive(parent, time.Time{}) {
		t.Error("parent still runs")
	}
	if err := WaitDead(child, time.Time{}, DefaultKillWait); err != nil {
		t.Errorf("child: %v", err)
	}
	if !Alive(control, time.Time{}) {
		t.Error("control process ended")
	}
}

func TestAliveRejectsLaterProcess(t *testing.T) {
	t.Parallel()
	before := time.Now().Add(-time.Hour)
	pid, _ := startHelper(t, "sleep")
	if !Alive(pid, time.Now().Add(time.Hour)) {
		t.Error("Alive = false for a process created before started")
	}
	if got, want := Alive(pid, before), !isWindows(); got != want {
		t.Errorf("Alive for a process created after started = %v, want %v", got, want)
	}
	if err := WaitDead(pid, time.Time{}, 100*time.Millisecond); err == nil {
		t.Error("WaitDead = nil for a running process")
	}
	if err := WaitDead(pid, before, 100*time.Millisecond); (err == nil) != isWindows() {
		t.Errorf("WaitDead for a later process = %v, want nil only on Windows", err)
	}
	if err := killTree(pid, before, interruptHelper, DefaultKillWait); err != nil || Alive(pid, time.Time{}) != isWindows() {
		t.Errorf("after killTree for a later process: err = %v, running = %v, want running only on Windows", err, Alive(pid, time.Time{}))
	}
	if Alive(0, time.Time{}) {
		t.Error("Alive(0) = true")
	}
}
