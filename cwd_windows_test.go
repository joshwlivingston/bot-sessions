package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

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
	launched := time.Now()
	if err := inside.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { inside.Process.Kill(); inside.Wait() })
	outside, _ := startHelper(t, "sleep")

	found := waitForProcessIn(t, dir, inside.Process.Pid)
	self := filepath.Base(os.Args[0])
	i := slices.IndexFunc(found, func(p process) bool { return p.pid == inside.Process.Pid })
	if i < 0 {
		t.Fatalf("processesIn = %v, want it to hold the helper %d", found, inside.Process.Pid)
	}
	if p := found[i]; p.name != self || p.host != self || p.started.Sub(launched).Abs() > time.Minute {
		t.Errorf("processesIn = %+v, want %s in %s, started within a minute of %v", p, self, self, launched)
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
	if !slices.ContainsFunc(found, func(p process) bool { return p.pid == cmd.Process.Pid && p.name == "PING.EXE" }) {
		t.Errorf("processesIn = %v, want it to hold the 32-bit PING.EXE, process %d", found, cmd.Process.Pid)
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

// envWithout is the test's environment without the session's worktree
// variable, with BOT_SESSIONS_HELPER set to mode.
func envWithout(mode string) []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(strings.ToUpper(kv), worktreeEnv+"=")
	})
	return append(env, "BOT_SESSIONS_HELPER="+mode)
}

func TestSessionWorktree(t *testing.T) {
	dir := t.TempDir()
	start := func(cmd *exec.Cmd) int {
		t.Helper()
		cmd.Dir = dir
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
		waitForProcessIn(t, dir, cmd.Process.Pid)
		return cmd.Process.Pid
	}
	want := filepath.Join(dir, "issue-14")

	marked := helperCommand("sleep")
	marked.Env = append(envWithout("sleep"), worktreeEnv+"="+want)
	if got, ok := sessionWorktree(start(marked)); !ok || got != want {
		t.Errorf("sessionWorktree = %q, %v, want %q, true", got, ok, want)
	}
	unmarked := helperCommand("sleep")
	unmarked.Env = envWithout("sleep")
	if got, ok := sessionWorktree(start(unmarked)); ok {
		t.Errorf("sessionWorktree without the variable = %q, true, want false", got)
	}

	ping := `C:\Windows\SysWOW64\PING.EXE`
	if _, err := os.Stat(ping); err != nil {
		t.Skip("32-bit Windows programs are missing")
	}
	cmd := exec.Command(ping, "-n", "60", "127.0.0.1")
	cmd.Env = append(envWithout(""), worktreeEnv+"="+want)
	if got, ok := sessionWorktree(start(cmd)); !ok || got != want {
		t.Errorf("sessionWorktree of the 32-bit PING.EXE = %q, %v, want %q, true", got, ok, want)
	}
}

func TestEnvValue(t *testing.T) {
	block := utf16.Encode([]rune("=C:=C:\\x\x00Path=C:\\bin\x00bot_sessions_worktree=C:\\wt\x00\x00"))
	if got, ok := envValue(block, worktreeEnv); !ok || got != `C:\wt` {
		t.Errorf("envValue = %q, %v, want %q, true", got, ok, `C:\wt`)
	}
	if got, ok := envValue(block, "C:"); ok {
		t.Errorf("envValue(C:) = %q, true, want false", got)
	}
	if got, ok := envValue(block, "Missing"); ok {
		t.Errorf("envValue(Missing) = %q, true, want false", got)
	}
}

func TestEnvironmentChars(t *testing.T) {
	for size, want := range map[uint64]int{0: 0, 1: 0, 8: 4, maxEnvironmentSize: maxEnvironmentSize / 2, maxEnvironmentSize + 1: 0, 1 << 40: 0} {
		if got := environmentChars(size); got != want {
			t.Errorf("environmentChars(%d) = %d, want %d", size, got, want)
		}
	}
}

// TestEndStopsTheSessionsOwnCommands sits next to the Windows process
// checks, because git removes a busy worktree elsewhere.
func TestEndStopsTheSessionsOwnCommands(t *testing.T) {
	newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runPlanCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	wrapper, _ := startHelper(t, "sleep")
	setWrapper(t, wt, wrapper, time.Now())
	spawn := helperCommand("spawn")
	spawn.Dir = wt
	spawn.Env = append(spawn.Env, worktreeEnv+"="+wt)
	out, err := spawn.Output()
	if err != nil {
		t.Fatal(err)
	}
	orphan, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if p, err := os.FindProcess(orphan); err == nil {
			p.Kill()
		}
	})
	waitForProcessIn(t, wt, orphan)

	code, stdout, stderr := runEndCode(t, "14")
	ended := fmt.Sprintf("ended %s (process %d) in %s\n", filepath.Base(os.Args[0]), orphan, wt)
	if code != 0 || !strings.Contains(stdout, ended) || !strings.Contains(stdout, "removed "+wt) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and removed %s", code, stdout, stderr, ended, wt)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("worktree still exists: %v", err)
	}
	if runner.Alive(orphan, time.Time{}) {
		t.Errorf("the session's command, process %d, still runs", orphan)
	}
}
