package main

import (
	"bufio"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

const createNoWindow = 0x08000000

func TestEndSendsCtrlCThroughInterruptCommand(t *testing.T) {
	old := selfPath
	t.Cleanup(func() { selfPath = old })
	selfPath = func() (string, error) { return os.Args[0], nil }
	t.Setenv("BOT_SESSIONS_HELPER", "main")
	marker := filepath.Join(t.TempDir(), "interrupted")
	cmd := helperCommand("interruptible")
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
	if _, err := bufio.NewReader(out).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	if err := newRunner().End(pid, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if runner.Alive(pid, time.Time{}) {
		t.Error("process still runs")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the process ended without Ctrl+C: %v", err)
	}
}
