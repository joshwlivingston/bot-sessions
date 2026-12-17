package runner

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
func allowCtrlC() { _, _, _ = procSetConsoleCtrlHandler.Call(0, 0) }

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
	go func() { _ = cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid, marker, strings.TrimSpace(line)
}

const detachedProcess = 0x8

// interruptHelper sends Ctrl+C from a separate test binary, as the
// interrupt function of bot-sessions does with bot-sessions interrupt.
func interruptHelper(pid int) error {
	cmd := helperCommand("interrupt", strconv.Itoa(pid))
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess}
	if out, err := cmd.CombinedOutput(); err != nil {
		return &KillError{pid, err, string(out)}
	}
	return nil
}

func TestKillTreeInterruptsFirst(t *testing.T) {
	t.Parallel()
	pid, marker, _ := startConsoleHelper(t, "interruptible")
	start := time.Now()
	if err := killTree(pid, time.Time{}, interruptHelper, DefaultKillWait); err != nil {
		t.Fatal(err)
	}
	if Alive(pid, time.Time{}) {
		t.Error("process still runs")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the process ended without Ctrl+C: %v", err)
	}
	if d := time.Since(start); d >= DefaultKillWait {
		t.Errorf("killTree took %s, want less than DefaultKillWait %s", d, DefaultKillWait)
	}
}

func TestKillTreeForcesAfterInterrupt(t *testing.T) {
	t.Parallel()
	pid, marker, _ := startConsoleHelper(t, "deaf")
	if err := killTree(pid, time.Time{}, interruptHelper, time.Second); err != nil {
		t.Fatal(err)
	}
	if Alive(pid, time.Time{}) {
		t.Error("process still runs")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the process got no Ctrl+C before the forced kill: %v", err)
	}
}

func TestKillTreeEndsChildrenAfterCleanExit(t *testing.T) {
	t.Parallel()
	pid, marker, line := startConsoleHelper(t, "deaf-parent")
	child, err := strconv.Atoi(line)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = force(child, time.Time{}, "/T") })
	if err := killTree(pid, time.Time{}, interruptHelper, DefaultKillWait); err != nil {
		t.Fatal(err)
	}
	if Alive(pid, time.Time{}) {
		t.Error("parent still runs")
	}
	if Alive(child, time.Time{}) {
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
	calls := 0
	interrupt := func(int) error { calls++; return nil }
	t.Setenv("BOT_SESSIONS_MARKER", filepath.Join(t.TempDir(), "interrupted"))
	// A process joins its console as it starts, after Start returns.
	pid, out := startHelper(t, "interruptible")
	if _, err := out.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	if !sharesConsole(pid) {
		t.Fatal("sharesConsole = false for a helper on the test's console")
	}
	if err := killTree(pid, time.Time{}, interrupt, DefaultKillWait); err != nil {
		t.Fatal(err)
	}
	if Alive(pid, time.Time{}) {
		t.Error("process still runs")
	}
	if calls != 0 {
		t.Errorf("interrupt ran %d times, want 0", calls)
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
