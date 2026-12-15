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

func TestProcessTableNamesHost(t *testing.T) {
	base := time.Date(2026, 12, 13, 16, 0, 0, 0, time.UTC)
	table := processTable{
		entries: map[int]processEntry{
			1:  {"WindowsTerminal.exe", 0},
			10: {"cmd.exe", 1},
			20: {"reused.exe", 0},
			21: {"cmd.exe", 20},
			31: {"cmd.exe", 30},
			41: {"cmd.exe", 1},
		},
		created: func(pid int) (time.Time, bool) {
			created := map[int]time.Time{1: base, 10: base.Add(time.Minute), 20: base.Add(2 * time.Minute), 21: base.Add(time.Minute), 31: base}
			c, ok := created[pid]
			return c, ok
		},
	}
	tests := []struct {
		name string
		pid  int
		want process
	}{
		{"running parent", 10, process{pid: 10, name: "cmd.exe", host: "WindowsTerminal.exe", started: base.Add(time.Minute)}},
		{"parent created later", 21, process{pid: 21, name: "cmd.exe", started: base.Add(time.Minute)}},
		{"ended parent", 31, process{pid: 31, name: "cmd.exe", started: base}},
		{"unknown start time", 41, process{pid: 41, name: "cmd.exe"}},
	}
	for _, tt := range tests {
		if got := table.process(tt.pid); got != tt.want {
			t.Errorf("%s: process = %+v, want %+v", tt.name, got, tt.want)
		}
	}
}

func TestIdleShell(t *testing.T) {
	base := time.Date(2026, 12, 13, 16, 0, 0, 0, time.UTC)
	// tree lists each process as its PID, parent and name. A process
	// starts one minute after the one before it, unless its start time is
	// unknown.
	type node struct {
		pid, parent int
		name        string
		unknown     bool
	}
	tests := []struct {
		name string
		tree []node
		want bool
	}{
		{"shell without children", []node{{10, 1, "cmd.exe", false}}, true},
		{"shell in a console window", []node{{10, 1, "CMD.EXE", false}, {11, 10, "conhost.exe", false}}, true},
		{"Git Bash launcher", []node{{10, 1, "bash.exe", false}, {11, 10, "bash.exe", false}}, true},
		{"shell that runs git", []node{{10, 1, "pwsh.exe", false}, {11, 10, "conhost.exe", false}, {12, 10, "git.exe", false}}, false},
		{"Git Bash that runs git", []node{{10, 1, "bash.exe", false}, {11, 10, "bash.exe", false}, {12, 11, "git.exe", false}}, false},
		{"child created before the shell", []node{{11, 10, "git.exe", false}, {10, 1, "cmd.exe", false}}, true},
		{"child whose start time is unknown", []node{{10, 1, "cmd.exe", false}, {11, 10, "git.exe", true}}, false},
		{"other program", []node{{10, 1, "notepad.exe", false}}, false},
	}
	for _, tt := range tests {
		table := processTable{entries: map[int]processEntry{}, children: map[int][]int{}}
		created := map[int]time.Time{}
		for i, n := range tt.tree {
			table.entries[n.pid] = processEntry{n.name, n.parent}
			table.children[n.parent] = append(table.children[n.parent], n.pid)
			if !n.unknown {
				created[n.pid] = base.Add(time.Duration(i) * time.Minute)
			}
		}
		table.created = func(pid int) (time.Time, bool) {
			c, ok := created[pid]
			return c, ok
		}
		if got := idleShell(10, table); got != tt.want {
			t.Errorf("%s: idleShell = %v, want %v", tt.name, got, tt.want)
		}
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

// startShell starts cmd.exe with args in dir, with its input held open, and
// returns its PID. A helper that cmd.exe starts sleeps.
func startShell(t *testing.T, dir string, args ...string) int {
	t.Helper()
	shell := exec.Command("cmd.exe", args...)
	shell.Dir = dir
	shell.Env = envWithout("sleep")
	in, err := shell.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := shell.Start(); err != nil {
		t.Fatal(err)
	}
	pid := shell.Process.Pid
	started, _ := runner.Created(pid)
	t.Cleanup(func() {
		in.Close()
		runner.Force(pid, started)
		shell.Wait()
	})
	return pid
}

// waitForIdleShell waits until pid works in dir as an idle shell.
func waitForIdleShell(t *testing.T, dir string, pid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		found := otherProcesses(sessionRecord{Worktree: dir})
		if slices.ContainsFunc(found, func(p process) bool { return p.pid == pid && p.idle }) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("otherProcesses = %+v, want the idle shell %d", found, pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// closedPlanSession starts a plan session for #14, whose issue is closed,
// and returns its worktree.
func closedPlanSession(t *testing.T) string {
	t.Helper()
	newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runPlanCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	setIssueStates(t, map[int]string{14: "CLOSED"})
	return worktreeOf(t, 14)
}

func TestPruneStopsIdleShell(t *testing.T) {
	wt := closedPlanSession(t)
	shell := startShell(t, wt, "/k")
	waitForIdleShell(t, wt, shell)

	code, stdout, stderr := runPruneCode(t)
	if want := fmt.Sprintf("ended cmd.exe (process %d) in %s\nremoved %s\n", shell, wt, wt); code != 0 || !strings.Contains(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("the worktree still exists: %v", err)
	}
}

func TestPruneKeepsShellWithAChild(t *testing.T) {
	wt := closedPlanSession(t)
	shell := startShell(t, wt, "/c", os.Args[0])
	self := filepath.Base(os.Args[0])
	deadline := time.Now().Add(10 * time.Second)
	for {
		found := otherProcesses(sessionRecord{Worktree: wt})
		if slices.ContainsFunc(found, func(p process) bool { return p.name == self }) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("otherProcesses = %+v, want the helper that cmd.exe started", found)
		}
		time.Sleep(50 * time.Millisecond)
	}

	code, _, stderr := runPruneCode(t)
	shellNamed := fmt.Sprintf("cmd.exe (process %d)", shell)
	if code != 1 || !strings.Contains(stderr, shellNamed) || !strings.Contains(stderr, self+" (process ") {
		t.Errorf("exit code = %d, stderr = %q, want 1 and an error that names %s and %s", code, stderr, shellNamed, self)
	}
	if !runner.Alive(shell, time.Time{}) {
		t.Error("the shell was ended")
	}
	if _, err := os.Stat(filepath.Join(wt, ".git")); err != nil {
		t.Errorf("the worktree is gone: %v", err)
	}
}

func TestEndStopsIdleShell(t *testing.T) {
	newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runPlanCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	wrapper, _ := startHelper(t, "sleep")
	setWrapper(t, wt, wrapper, time.Now())
	shell := startShell(t, wt, "/k")
	waitForIdleShell(t, wt, shell)

	code, stdout, stderr := runEndCode(t, "14")
	if want := fmt.Sprintf("ended cmd.exe (process %d) in %s\n", shell, wt); code != 0 || !strings.Contains(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("the worktree still exists: %v", err)
	}
}

func TestSessionFreshStopsIdleShell(t *testing.T) {
	wt := startedSession(t)
	base := strings.TrimSpace(mustGit(t, wt, "rev-parse", "origin/main"))
	mustGit(t, wt, "checkout", "-q", "-b", "feat/x")
	setWrapper(t, wt, 999999, time.Now().Add(-time.Hour))
	shell := startShell(t, wt, "/k")
	waitForIdleShell(t, wt, shell)
	t.Chdir(wt)
	t.Setenv("BOT_SESSIONS_HELPER", "claude-closing")

	var stdout, stderr strings.Builder
	argv := []string{"session", "--issue", "14", "--mode", "plan", "--replace", "--fresh", base, "--", os.Args[0]}
	if code := run(argv, &stdout, &stderr); code != 0 || stderr.String() != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr.String())
	}
	if want := fmt.Sprintf("ended cmd.exe (process %d) in %s\n", shell, wt); !strings.Contains(stdout.String(), want) {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
	if got := strings.TrimSpace(mustGit(t, wt, "rev-parse", "HEAD")); got != base {
		t.Errorf("HEAD = %q, want %q", got, base)
	}
	if err := exec.Command("git", "-C", wt, "symbolic-ref", "-q", "HEAD").Run(); err == nil {
		t.Error("the worktree has a branch checked out, want it recreated detached")
	}
}
