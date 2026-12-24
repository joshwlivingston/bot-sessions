package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// waitForProcessIn waits until processesIn lists pid, because a process
// sets its current folder as it starts.
func waitForProcessIn(t *testing.T, e *env, dir string, pid int) []process {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		found := e.processesIn(dir)
		if slices.ContainsFunc(found, func(p process) bool { return p.pid == pid }) || time.Now().After(deadline) {
			return found
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestNextSavedCodexPlan(t *testing.T) {
	server, helper := copyTestBinary(t, "codex"), copyTestBinary(t, "node_repl")
	for _, tc := range []struct {
		name      string
		handedOff bool
		blocker   string
	}{
		{"two helpers", false, ""},
		{"another thread", false, "node_repl.exe"},
		{"completed handoff", true, "node_repl.exe"},
		{"wrapper timeout", false, "plan wrapper"},
		{"unrelated program", false, filepath.Base(os.Args[0])},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, dir, terminals, argvs := buildPlans(t, []int{14}, []int{14})
			setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14)})
			wt := worktreeOf(t, e, 14)
			e.codexUnloadWait = 0
			terminal := terminals[14]
			// The wrapper finishes unsubscribing after the terminal exits.
			delay := "100ms"
			if tc.blocker == "plan wrapper" {
				delay = "stay"
				e.killWait = 500 * time.Millisecond
			}
			wrapper := helperCommand("thread-helper", strconv.Itoa(terminal.pid), delay)
			if err := wrapper.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = wrapper.Process.Kill(); _ = wrapper.Wait() })
			if _, err := e.updateRecord(wt, func(r *session.Session) {
				r.Agent = "codex"
				r.WrapperPID, r.AgentPID, r.Started = wrapper.Process.Pid, terminal.pid, time.Now()
				if tc.handedOff {
					r.TakeNext()
				}
			}); err != nil {
				t.Fatal(err)
			}
			args := []string{helper, wt, strconv.Itoa(wrapper.Process.Pid), "0s", "1s"}
			if tc.handedOff {
				args = args[:3]
			}
			if tc.blocker == "node_repl.exe" {
				args = append(args, "stay")
				e.killWait = 1500 * time.Millisecond
			}
			cmd := helperCommand("codex-server", args...)
			cmd.Path = server
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			started := time.Now()
			t.Cleanup(func() { _ = runner.Force(cmd.Process.Pid, started); _ = cmd.Wait() })
			reader := bufio.NewReader(out)
			var pid int
			for range args[3:] {
				if _, err := fmt.Fscan(reader, &pid); err != nil {
					t.Fatal(err)
				}
			}
			if tc.blocker == "plan wrapper" {
				pid = wrapper.Process.Pid
			} else if tc.blocker == filepath.Base(os.Args[0]) {
				other := helperCommand("sleep")
				other.Dir = wt
				if err := other.Start(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
				pid = other.Process.Pid
			}
			if tc.blocker != "plan wrapper" {
				waitForProcessIn(t, e, wt, pid)
			}
			code, stdout, stderr := runNextCode(e, "14")
			if !runner.Alive(cmd.Process.Pid, started) {
				t.Error("the shared server exited")
			}
			if tc.blocker == "" {
				if code != 0 || prompts(*argvs) != "build 14" || terminal.running() {
					t.Fatalf("exit %d, commands %q, stdout %q, stderr %q", code, *argvs, stdout, stderr)
				}
				return
			}
			want := fmt.Sprintf("%s (process %d)", tc.blocker, pid)
			if !tc.handedOff && terminal.running() != (tc.blocker == filepath.Base(os.Args[0])) {
				t.Errorf("unexpected terminal state for %s", tc.blocker)
			}
			if code == 0 || !strings.Contains(stderr, want) || len(*argvs) != 0 || !runner.Alive(pid, time.Time{}) {
				t.Errorf("exit %d, commands %q, stderr %q, want live blocker %s", code, *argvs, stderr, want)
			}
			if registered, err := e.worktreeRegistered(dir, wt); err != nil || !registered {
				t.Errorf("registered = %t, %v", registered, err)
			}
			if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].Closing() {
				t.Errorf("records = %+v, %v, want an unclaimed plan", records, err)
			}
		})
	}
}

func TestCloseCodexSessionLeavesHelpers(t *testing.T) {
	server, helper := copyTestBinary(t, "codex"), copyTestBinary(t, "node_repl")
	unrelated := filepath.Base(os.Args[0])
	type closing struct{ command, mode string }
	commands := []closing{{"end", "draft"}, {"end", "plan"}, {"end", "build"}, {"end", "review"}, {"prune", "plan"}}
	for _, c := range commands {
		for _, blocker := range []string{"", "node_repl.exe", unrelated} {
			name := c.command + " " + c.mode
			if blocker != "" {
				name += " blocked by " + blocker
			}
			t.Run(name, func(t *testing.T) {
				e, dir, terminals, _ := buildPlans(t, []int{14}, []int{14})
				wt := worktreeOf(t, e, 14)
				terminal := terminals[14]
				// The helpers exit after the wrapper, as Codex's do after unsubscribe.
				delays := []string{"0s", "1s"}
				// The helpers sleep their delays after the awaited process ends.
				var awaited, wrapperPID, agentPID int
				started := time.Now()
				if c.command == "prune" {
					gone := helperCommand("sleep")
					if err := gone.Start(); err != nil {
						t.Fatal(err)
					}
					_ = gone.Process.Kill()
					_ = gone.Wait()
					awaited, started = gone.Process.Pid, time.Now().Add(-time.Hour)
					delays = []string{"2s", "3s"}
					setIssueStates(t, e, map[int]string{14: "OPEN"})
				} else {
					wrapper := helperCommand("thread-helper", strconv.Itoa(terminal.pid), "100ms")
					if err := wrapper.Start(); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = wrapper.Process.Kill(); _ = wrapper.Wait() })
					awaited, wrapperPID, agentPID = wrapper.Process.Pid, wrapper.Process.Pid, terminal.pid
				}
				e.codexUnloadWait = 5 * time.Second
				if blocker != "" {
					e.codexUnloadWait, e.killWait = 0, 1500*time.Millisecond
				}
				if _, err := e.updateRecord(wt, func(r *session.Session) {
					r.Agent, r.Mode = "codex", c.mode
					r.WrapperPID, r.AgentPID, r.Started = wrapperPID, agentPID, started
				}); err != nil {
					t.Fatal(err)
				}
				args := append([]string{helper, wt, strconv.Itoa(awaited)}, delays...)
				if blocker == "node_repl.exe" {
					args = append(args, "stay")
				}
				cmd := helperCommand("codex-server", args...)
				cmd.Path = server
				out, err := cmd.StdoutPipe()
				if err != nil {
					t.Fatal(err)
				}
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				serverStarted := time.Now()
				t.Cleanup(func() { _ = runner.Force(cmd.Process.Pid, serverStarted); _ = cmd.Wait() })
				reader := bufio.NewReader(out)
				var pid int
				for range args[3:] {
					if _, err := fmt.Fscan(reader, &pid); err != nil {
						t.Fatal(err)
					}
				}
				if blocker == unrelated {
					other := helperCommand("sleep")
					other.Dir = wt
					if err := other.Start(); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
					pid = other.Process.Pid
				}
				waitForProcessIn(t, e, wt, pid)
				var code int
				var stdout, stderr string
				if c.command == "prune" {
					code, stdout, stderr = runPruneCode(t, e)
				} else {
					code, stdout, stderr = runEndCode(t, e, "14")
				}
				if !runner.Alive(cmd.Process.Pid, serverStarted) {
					t.Error("the shared server exited")
				}
				_, statErr := os.Stat(wt)
				if blocker == "" {
					if code != 0 || !errors.Is(statErr, fs.ErrNotExist) {
						t.Fatalf("exit %d, worktree error %v, stdout %q, stderr %q", code, statErr, stdout, stderr)
					}
					return
				}
				want := fmt.Sprintf("%s (process %d)", blocker, pid)
				if code != 1 || !strings.Contains(stderr, want) || !runner.Alive(pid, time.Time{}) {
					t.Errorf("exit %d, stderr %q, want live blocker %s", code, stderr, want)
				}
				if registered, err := e.worktreeRegistered(dir, wt); err != nil || !registered {
					t.Errorf("registered = %t, %v", registered, err)
				}
				if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].Closing() {
					t.Errorf("records = %+v, %v, want an unclaimed %s session", records, err, c.mode)
				}
			})
		}
	}
}

func TestProcessesIn(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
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
	t.Cleanup(func() { _ = inside.Process.Kill(); _ = inside.Wait() })
	outside, _ := startHelper(t, "sleep")

	found := waitForProcessIn(t, e, dir, inside.Process.Pid)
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
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	found = waitForProcessIn(t, e, dir, cmd.Process.Pid)
	if !slices.ContainsFunc(found, func(p process) bool { return p.pid == cmd.Process.Pid && p.name == "PING.EXE" }) {
		t.Errorf("processesIn = %v, want it to hold the 32-bit PING.EXE, process %d", found, cmd.Process.Pid)
	}
}

func TestProcessTableNamesHost(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := t.TempDir()
	wrapper := helperCommand("sleep")
	wrapper.Dir = dir
	if err := wrapper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wrapper.Process.Kill(); _ = wrapper.Wait() })
	pid := wrapper.Process.Pid
	waitForProcessIn(t, e, dir, pid)
	rec := session.Session{Worktree: dir, WrapperPID: pid, AgentPID: pid}
	listed := func(p process) bool { return p.pid == pid }

	e.newRunner = func(*env) runner.Runner { return &countdownRunner{checks: 1 << 30} }
	if got := e.otherProcesses(rec); slices.ContainsFunc(got, listed) {
		t.Errorf("otherProcesses = %v with the wrapper running, want it without %d", got, pid)
	}
	e.newRunner = func(*env) runner.Runner { return &countdownRunner{} }
	if got := e.otherProcesses(rec); !slices.ContainsFunc(got, listed) {
		t.Errorf("otherProcesses = %v with the wrapper ended, want it to hold %d", got, pid)
	}
}

func TestUnicodeStringChars(t *testing.T) {
	t.Parallel()
	for length, want := range map[uint16]int{0: 0, 1: 0, 3: 1, 8: 4, maxUnicodeStringLength: 32767, maxUnicodeStringLength + 1: 0} {
		if got := unicodeStringChars(length); got != want {
			t.Errorf("unicodeStringChars(%d) = %d, want %d", length, got, want)
		}
	}
}

func TestReadCommandLine(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := t.TempDir()
	cmd := helperCommand("sleep", "a b", `c"d`, "")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	waitForProcessIn(t, e, dir, cmd.Process.Pid)
	if got, ok := processArgs(cmd.Process.Pid); !ok || !slices.Equal(got, cmd.Args) {
		t.Errorf("processArgs = %q, %v, want %q, true", got, ok, cmd.Args)
	}
}

// startWrapper starts a helper whose command line is the wrapper's of a
// session for issue in mode, and whose child sleeps in dir as the session's
// Claude Code. It returns both PIDs, and a time taken after both processes
// started.
func startWrapper(t *testing.T, e *env, dir string, issue int, mode string) (wrapper, child int, started time.Time) {
	t.Helper()
	return startAgentWrapper(t, e, dir, issue, mode, "claude")
}

func startAgentWrapper(t *testing.T, e *env, dir string, issue int, mode, choice string) (wrapper, child int, started time.Time) {
	t.Helper()
	cmd := helperCommand("wrapper", sessionArgs(dir, os.Args[0], opening{Session: &session.Session{Issue: issue, Mode: mode, Agent: choice}})[1:]...)
	cmd.Env = append(cmd.Env, "BOT_SESSIONS_HELPER_DIR="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	// The helper prints the child's PID after the child starts, so this time is later than the child's creation.
	started = time.Now()
	child, err = strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runner.Force(child, started) })
	waitForProcessIn(t, e, dir, child)
	return cmd.Process.Pid, child, started
}

func TestProcessesInNamesSession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := t.TempDir()
	wrapper, child, _ := startWrapper(t, e, dir, 422, "plan")
	plain := helperCommand("sleep")
	plain.Dir = dir
	if err := plain.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = plain.Process.Kill(); _ = plain.Wait() })

	found := waitForProcessIn(t, e, dir, plain.Process.Pid)
	want := map[int]*session.Session{child: {Issue: 422, Mode: "plan", WrapperPID: wrapper}, plain.Process.Pid: nil}
	for pid, s := range want {
		i := slices.IndexFunc(found, func(p process) bool { return p.pid == pid })
		if i < 0 || !reflect.DeepEqual(found[i].session, s) {
			t.Errorf("processesIn = %+v, want process %d with session %+v", found, pid, s)
		}
	}
}

func TestOtherProcessesKeepsAnotherSession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := t.TempDir()
	_, child, _ := startWrapper(t, e, dir, 14, "plan")
	recorded := startSleeper(t)
	rec := session.Session{Worktree: dir, WrapperPID: recorded.pid, Started: recorded.started}
	listed := func(p process) bool { return p.pid == child }

	if got := e.otherProcesses(rec); !slices.ContainsFunc(got, listed) {
		t.Errorf("otherProcesses = %+v, want it to hold the other session's process %d", got, child)
	}
	if got := e.ownProcesses(rec); slices.ContainsFunc(got, listed) {
		t.Errorf("ownProcesses = %+v, want it without the other session's process %d", got, child)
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
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := t.TempDir()
	start := func(cmd *exec.Cmd) int {
		t.Helper()
		cmd.Dir = dir
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		waitForProcessIn(t, e, dir, cmd.Process.Pid)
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
	t.Parallel()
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
	t.Parallel()
	for size, want := range map[uint64]int{0: 0, 1: 0, 8: 4, maxEnvironmentSize: maxEnvironmentSize / 2, maxEnvironmentSize + 1: 0, 1 << 40: 0} {
		if got := environmentChars(size); got != want {
			t.Errorf("environmentChars(%d) = %d, want %d", size, got, want)
		}
	}
}

// TestEndStopsTheSessionsOwnCommands sits next to the Windows process
// checks, because git removes a busy worktree elsewhere.
func TestEndStopsTheSessionsOwnCommands(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	wrapper := startSleeper(t)
	setWrapper(t, e, wt, wrapper.pid, wrapper.started)
	spawn := helperCommand("spawn")
	spawn.Dir = wt
	spawn.Env = append(spawn.Env, worktreeEnv+"="+wt)
	out, err := spawn.Output()
	if err != nil {
		t.Fatal(err)
	}
	// spawn exits after the orphan starts, so this time is later than the orphan's creation.
	started := time.Now()
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	orphan := sleeper{pid, started}
	t.Cleanup(func() { _ = runner.Force(orphan.pid, orphan.started) })
	waitForProcessIn(t, e, wt, orphan.pid)

	code, stdout, stderr := runEndCode(t, e, "14")
	ended := fmt.Sprintf("ended %s (process %d) in %s\n", filepath.Base(os.Args[0]), orphan.pid, wt)
	if code != 0 || !strings.Contains(stdout, ended) || !strings.Contains(stdout, "removed "+wt) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and removed %s", code, stdout, stderr, ended, wt)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("worktree still exists: %v", err)
	}
	if orphan.running() {
		t.Errorf("the session's command, process %d, still runs", orphan.pid)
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
		_ = runner.Force(pid, started)
		_ = shell.Wait()
	})
	return pid
}

// waitForIdleShell waits until pid works in dir as an idle shell.
func waitForIdleShell(t *testing.T, e *env, dir string, pid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		found := e.otherProcesses(session.Session{Worktree: dir})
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
func closedPlanSession(t *testing.T) (*env, string) {
	t.Helper()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	setIssueStates(t, e, map[int]string{14: "CLOSED"})
	return e, worktreeOf(t, e, 14)
}

func TestPruneStopsIdleShell(t *testing.T) {
	t.Parallel()
	e, wt := closedPlanSession(t)
	shell := startShell(t, wt, "/k")
	waitForIdleShell(t, e, wt, shell)

	code, stdout, stderr := runPruneCode(t, e)
	if want := fmt.Sprintf("ended cmd.exe (process %d) in %s\nremoved %s\n", shell, wt, wt); code != 0 || !strings.Contains(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("the worktree still exists: %v", err)
	}
}

func TestPruneKeepsShellWithAChild(t *testing.T) {
	t.Parallel()
	e, wt := closedPlanSession(t)
	shell := startShell(t, wt, "/c", os.Args[0])
	self := filepath.Base(os.Args[0])
	deadline := time.Now().Add(10 * time.Second)
	for {
		found := e.otherProcesses(session.Session{Worktree: wt})
		if slices.ContainsFunc(found, func(p process) bool { return p.name == self }) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("otherProcesses = %+v, want the helper that cmd.exe started", found)
		}
		time.Sleep(50 * time.Millisecond)
	}

	code, _, stderr := runPruneCode(t, e)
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
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	wrapper := startSleeper(t)
	setWrapper(t, e, wt, wrapper.pid, wrapper.started)
	shell := startShell(t, wt, "/k")
	waitForIdleShell(t, e, wt, shell)

	code, stdout, stderr := runEndCode(t, e, "14")
	if want := fmt.Sprintf("ended cmd.exe (process %d) in %s\n", shell, wt); code != 0 || !strings.Contains(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("the worktree still exists: %v", err)
	}
}

func TestSessionFreshStopsIdleShell(t *testing.T) {
	e, wt := startedSession(t)
	base := strings.TrimSpace(mustGit(t, wt, "rev-parse", "origin/main"))
	mustGit(t, wt, "checkout", "-q", "-b", "feat/x")
	setWrapper(t, e, wt, 999999, time.Now().Add(-time.Hour))
	shell := startShell(t, wt, "/k")
	waitForIdleShell(t, e, wt, shell)
	e.moveTo(wt)
	t.Setenv("BOT_SESSIONS_HELPER", "claude-closing")

	var stdout, stderr strings.Builder
	argv := []string{"session", "--issue", "14", "--mode", "plan", "--replace", "--fresh", base, "--", os.Args[0]}
	if code := e.run(argv, &stdout, &stderr); code != 0 || stderr.String() != "" {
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

func TestAdoptCodexSession(t *testing.T) {
	t.Parallel()
	e, wt := startedSession(t)
	if err := e.dropRecord(wt); err != nil {
		t.Fatal(err)
	}
	wrapper, child, _ := startAgentWrapper(t, e, wt, 14, "build", "codex")
	// The wrapper runs in a multiplexer session that lacks a record.
	fakeRunnerOf(t, e).add(t, runner.Info{Name: "app#14-2", PanePID: wrapper})
	if err := e.adoptSessions(e.dir, 14, io.Discard); err != nil {
		t.Fatal(err)
	}
	records, err := e.loadSessions()
	if err != nil || len(records) != 1 || records[0].Agent != "codex" || records[0].WrapperPID != wrapper || records[0].AgentPID != child {
		t.Fatalf("adopted %+v, %v", records, err)
	}
	unrelated := startSleeper(t)
	rec := records[0]
	rec.AgentPID, rec.Started = unrelated.pid, unrelated.started.Add(-time.Hour)
	if err := e.endAgent(rec); err != nil || !unrelated.running() {
		t.Fatalf("stale PID affected a later process, error %v", err)
	}
	if err := e.endAgent(records[0]); err != nil || runner.Alive(child, records[0].Started) || !runner.Alive(wrapper, records[0].Started) || !unrelated.running() {
		t.Fatalf("wrong processes after hand-off, error %v", err)
	}
	if err := e.endSession(records[0]); err != nil || runner.Alive(child, records[0].Started) || runner.Alive(wrapper, records[0].Started) || !unrelated.running() {
		t.Fatalf("wrong processes after end, error %v", err)
	}
}

func TestEndStopsUnrecordedSession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	if err := e.dropRecord(wt); err != nil {
		t.Fatal(err)
	}
	wrapper, child, started := startWrapper(t, e, wt, 14, "plan")

	code, stdout, stderr := runEndCode(t, e, "14")
	found := fmt.Sprintf("found the plan session for #14 in %s, which lacks a record\n", wt)
	if code != 0 || !strings.Contains(stdout, found) || !strings.Contains(stdout, "removed "+wt) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and removed %s", code, stdout, stderr, found, wt)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("the worktree still exists: %v", err)
	}
	for _, pid := range []int{wrapper, child} {
		if runner.Alive(pid, started) {
			t.Errorf("the session's process %d still runs", pid)
		}
	}
}

func TestEndStopsSessionWithStaleRecord(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	setWrapper(t, e, wt, 999999, time.Now().Add(-time.Hour))
	wrapper, child, started := startWrapper(t, e, wt, 14, "build")

	code, stdout, stderr := runEndCode(t, e, "14")
	found := fmt.Sprintf("found the build session for #14 in %s, whose record names a wrapper that has ended\n", wt)
	if code != 0 || !strings.Contains(stdout, found) || !strings.Contains(stdout, "removed "+wt) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and removed %s", code, stdout, stderr, found, wt)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("the worktree still exists: %v", err)
	}
	for _, pid := range []int{wrapper, child} {
		if runner.Alive(pid, started) {
			t.Errorf("the session's process %d still runs", pid)
		}
	}
}

func TestEndKeepsAnotherIssuesSession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	setWrapper(t, e, wt, 999999, time.Now().Add(-time.Hour))
	wrapper, child, _ := startWrapper(t, e, wt, 15, "plan")

	code, stdout, stderr := runEndCode(t, e, "14")
	blocked := wt + " stays, because other programs work in it"
	if code != 1 || strings.Contains(stdout, "found") || !strings.Contains(stderr, blocked) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1, nothing found and %q", code, stdout, stderr, blocked)
	}
	for _, pid := range []int{wrapper, child} {
		if !runner.Alive(pid, time.Time{}) {
			t.Errorf("the session for #15, process %d, was ended", pid)
		}
	}
	if _, err := os.Stat(filepath.Join(wt, ".git")); err != nil {
		t.Errorf("the worktree is gone: %v", err)
	}
}

func TestEndNamesBlockingSession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	root := filepath.Dir(filepath.Dir(filepath.Dir(wt)))
	recorded := startSleeper(t)
	setWrapper(t, e, wt, recorded.pid, recorded.started)
	_, child, _ := startWrapper(t, e, wt, 15, "plan")

	code, _, stderr := runEndCode(t, e, "14")
	want := fmt.Sprintf("bot-sessions end: %s stays, because other programs work in it: %s (process %d), the plan session for #15; run bot-sessions -C %s end 15 to stop the session, then run the command again\n", wt, filepath.Base(os.Args[0]), child, shellQuote(root))
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if !recorded.running() {
		t.Error("the recorded session was ended")
	}
}

func TestEndStopsSecondSessionForIssue(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	recorded := startSleeper(t)
	setWrapper(t, e, wt, recorded.pid, recorded.started)
	wrapper, child, started := startWrapper(t, e, wt, 14, "build")

	code, stdout, stderr := runEndCode(t, e, "14")
	if code != 0 || !strings.Contains(stdout, "removed "+wt) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and removed %s", code, stdout, stderr, wt)
	}
	if recorded.running() {
		t.Errorf("the recorded session, process %d, still runs", recorded.pid)
	}
	for _, pid := range []int{wrapper, child} {
		if runner.Alive(pid, started) {
			t.Errorf("process %d still runs", pid)
		}
	}
}

func TestSessionFreshNamesBlockingSession(t *testing.T) {
	e, wt := startedSession(t)
	root := filepath.Dir(filepath.Dir(filepath.Dir(wt)))
	base := strings.TrimSpace(mustGit(t, wt, "rev-parse", "origin/main"))
	setWrapper(t, e, wt, 999999, time.Now().Add(-time.Hour))
	setStdin(e, "")
	again := "bot-sessions -C " + shellQuote(root) + " --mode plan 14"
	for _, tt := range []struct {
		issue int
		then  string
	}{
		{14, again},
		{15, fmt.Sprintf("git -C %s worktree remove --force %s, then %s", shellQuote(root), shellQuote(wt), again)},
	} {
		_, child, started := startWrapper(t, e, wt, tt.issue, "plan")
		e.moveTo(wt)
		t.Setenv("BOT_SESSIONS_HELPER", "claude-closing")
		var stdout, errOut strings.Builder
		code := e.run([]string{"session", "--issue", "14", "--mode", "plan", "--replace", "--fresh", base, "--", os.Args[0]}, &stdout, &errOut)
		stderr := errOut.String()
		want := fmt.Sprintf("bot-sessions session: %s stays, because other programs work in it: %s (process %d), the plan session for #%d; run bot-sessions -C %s end %d to stop the session, then run %s\n", wt, filepath.Base(os.Args[0]), child, tt.issue, shellQuote(root), tt.issue, tt.then)
		if code != 0 || stderr != want {
			t.Errorf("#%d: exit code = %d, stderr = %q, want 0 and %q", tt.issue, code, stderr, want)
		}
		_ = runner.Force(child, started)
	}
}

func TestPruneKeepsSessionForIssue(t *testing.T) {
	t.Parallel()
	e, wt := closedPlanSession(t)
	_, child, _ := startWrapper(t, e, wt, 14, "plan")

	code, _, stderr := runPruneCode(t, e)
	if hint := "end 14 to stop the session"; code != 1 || !strings.Contains(stderr, hint) {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, hint)
	}
	if !runner.Alive(child, time.Time{}) {
		t.Error("the session for #14 was ended")
	}
}

func TestEndKeepsAnEndedWorktreeThatAProgramUses(t *testing.T) {
	t.Parallel()
	e, wt := startedSession(t)
	setPRs(t, e, nil, nil)
	// The session's multiplexer session ends without bot-sessions.
	if err := fakeRunnerOf(t, e).update(func([]runner.Info) []runner.Info { return nil }); err != nil {
		t.Fatal(err)
	}
	plain := helperCommand("sleep")
	plain.Dir = wt
	if err := plain.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = plain.Process.Kill(); _ = plain.Wait() })
	waitForProcessIn(t, e, wt, plain.Process.Pid)
	code, _, stderr := runEndCode(t, e, "14")
	if want := wt + " stays, because other programs work in it"; code != 1 || !strings.Contains(stderr, want) {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("%s went while a program worked in it: %v", wt, err)
	}
}

func TestMultiplexerProcess(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		p    process
		want bool
	}{
		{process{name: "tmux.exe"}, true},
		{process{name: "psmux.exe"}, true},
		{process{name: "conhost.exe", host: "tmux.exe"}, true},
		{process{name: "conhost.exe", host: "WindowsTerminal.exe"}, false},
		{process{name: "pwsh.exe", host: "tmux.exe"}, false},
		{process{name: "git.exe"}, false},
	} {
		if got := multiplexerProcess(tc.p); got != tc.want {
			t.Errorf("multiplexerProcess(%+v) = %v, want %v", tc.p, got, tc.want)
		}
	}
}

func TestWaitMultiplexerGone(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := t.TempDir()
	cmd := exec.Command(copyTestBinary(t, "psmux"))
	cmd.Env = append(os.Environ(), "BOT_SESSIONS_HELPER=sleep")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	found := waitForProcessIn(t, e, dir, cmd.Process.Pid)
	if !slices.ContainsFunc(found, func(p process) bool { return p.pid == cmd.Process.Pid && multiplexerProcess(p) }) {
		t.Fatalf("processes in the folder = %+v, want psmux.exe as process %d", found, cmd.Process.Pid)
	}
	start := time.Now()
	e.waitMultiplexerGone(dir, 300*time.Millisecond)
	if d := time.Since(start); d < 300*time.Millisecond {
		t.Errorf("waitMultiplexerGone returned after %s while psmux works in the folder, want 300ms", d)
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		_ = cmd.Process.Kill()
	}()
	start = time.Now()
	e.waitMultiplexerGone(dir, 10*time.Second)
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("waitMultiplexerGone returned after %s, want it soon after psmux exited", d)
	}
}
