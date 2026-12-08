package main

import (
	"bufio"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func groupAttr() *syscall.SysProcAttr { return nil }

func isWindows() bool { return true }

// allowCtrlC undoes an ignore of Ctrl+C inherited from the process that
// runs the tests.
func allowCtrlC() { procSetConsoleCtrlHandler.Call(0, 0) }

const createNoWindow = 0x08000000

// startConsoleHelper starts a helper on a hidden console of its own and
// waits until it handles Ctrl+C. It returns the helper's PID, its marker
// file and the first line it printed.
func startConsoleHelper(t *testing.T, mode string) (int, string, string) {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "interrupted")
	cmd := helperCommand(mode)
	cmd.Env = append(cmd.Env, "BOT_SESSIONS_MARKER="+marker)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait()
	t.Cleanup(func() { cmd.Process.Kill() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid, marker, strings.TrimSpace(line)
}

// useInterruptCommand makes killTree run the test binary's interrupt
// command.
func useInterruptCommand(t *testing.T) {
	old := selfPath
	t.Cleanup(func() { selfPath = old })
	selfPath = func() (string, error) { return os.Args[0], nil }
	t.Setenv("BOT_SESSIONS_HELPER", "main")
}

func TestKillTreeInterruptsFirst(t *testing.T) {
	useInterruptCommand(t)
	pid, marker, _ := startConsoleHelper(t, "interruptible")
	start := time.Now()
	if err := killTree(pid, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if processAlive(pid, time.Time{}) {
		t.Error("process still runs")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the process ended without Ctrl+C: %v", err)
	}
	if d := time.Since(start); d >= killWait {
		t.Errorf("killTree took %s, want less than killWait %s", d, killWait)
	}
}

func TestKillTreeForcesAfterInterrupt(t *testing.T) {
	useInterruptCommand(t)
	old := killWait
	killWait = time.Second
	t.Cleanup(func() { killWait = old })
	pid, marker, _ := startConsoleHelper(t, "deaf")
	if err := killTree(pid, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if processAlive(pid, time.Time{}) {
		t.Error("process still runs")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the process got no Ctrl+C before the forced kill: %v", err)
	}
}

func TestKillTreeEndsChildrenAfterCleanExit(t *testing.T) {
	useInterruptCommand(t)
	pid, marker, line := startConsoleHelper(t, "deaf-parent")
	child, err := strconv.Atoi(line)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { force(child, time.Time{}, "/T") })
	if err := killTree(pid, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if processAlive(pid, time.Time{}) {
		t.Error("parent still runs")
	}
	if processAlive(child, time.Time{}) {
		t.Error("child still runs")
	}
	// The parent exits on the first Ctrl+C, so the second stays unsent.
	if data, err := os.ReadFile(marker); err != nil || string(data) != "interrupted\n" {
		t.Errorf("child's marker = %q, %v, want one Ctrl+C", data, err)
	}
}

func TestKillTreeSkipsInterruptOnOwnConsole(t *testing.T) {
	if len(consoleProcesses()) == 0 {
		t.Skip("the test process lacks a console")
	}
	old := interrupt
	t.Cleanup(func() { interrupt = old })
	calls := 0
	interrupt = func(int) error { calls++; return nil }
	t.Setenv("BOT_SESSIONS_MARKER", filepath.Join(t.TempDir(), "interrupted"))
	// A process joins its console as it starts, after Start returns.
	pid, out := startHelper(t, "interruptible")
	if _, err := out.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	if !sharesConsole(pid) {
		t.Fatal("sharesConsole = false for a helper on the test's console")
	}
	if err := killTree(pid, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if processAlive(pid, time.Time{}) {
		t.Error("process still runs")
	}
	if calls != 0 {
		t.Errorf("interrupt ran %d times, want 0", calls)
	}
}

func TestWalkTreeSkipsOrphansOfReusedPIDs(t *testing.T) {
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
