package runner

import (
	"maps"
	"syscall"
	"testing"
	"time"
)

func groupAttr() *syscall.SysProcAttr { return nil }

func isWindows() bool { return true }

func TestSharesConsole(t *testing.T) {
	if len(consoleProcesses()) == 0 {
		t.Skip("the test process lacks a console")
	}
	// A process joins its console as it starts, after Start returns.
	pid, out := startHelper(t, "ready")
	if _, err := out.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	if !SharesConsole(pid) {
		t.Error("SharesConsole = false for a helper on the test's console")
	}
	if SharesConsole(0) {
		t.Error("SharesConsole(0) = true")
	}
}

func TestWalkTreeSkipsOrphansOfReusedPIDs(t *testing.T) {
	t.Parallel()
	base := time.Now()
	at := func(s int) time.Time { return base.Add(time.Duration(s) * time.Second) }
	// 3 outlived an earlier holder of PID 1, and 4 is its child.
	times := map[int]time.Time{1: at(10), 2: at(11), 3: at(5), 4: at(12), 5: at(13)}
	children := map[int][]int{1: {2, 3}, 2: {5}, 3: {4}}
	got := walkTree(1, children, func(pid int) (time.Time, bool) {
		c, ok := times[pid]
		return c, ok
	})
	want := map[int]time.Time{2: at(11), 5: at(13)}
	if !maps.Equal(got, want) {
		t.Errorf("walkTree = %v, want %v", got, want)
	}
}
