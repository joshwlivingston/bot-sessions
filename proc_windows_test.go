package main

import (
	"os"
	"path/filepath"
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
// waits until it handles Ctrl+C. The returned path is its marker file.
func startConsoleHelper(t *testing.T, mode string) (int, string) {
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
	if _, err := out.Read(make([]byte, 5)); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid, marker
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
	pid, marker := startConsoleHelper(t, "interruptible")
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
	pid, marker := startConsoleHelper(t, "deaf")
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
