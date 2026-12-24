package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/roborev"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// countdownRunner reports a process as running for its first checks.
type countdownRunner struct {
	runner.Multiplexer
	checks int
}

func (c *countdownRunner) Running(int, time.Time) bool {
	c.checks--
	return c.checks >= 0
}

func TestDescribeProcesses(t *testing.T) {
	t.Parallel()
	started := time.Date(2026, 12, 13, 16, 59, 30, 0, time.Local)
	tests := []struct {
		name   string
		others []process
		want   string
	}{
		{"host and start time", []process{{pid: 14716, name: "cmd.exe", host: "WindowsTerminal.exe", started: started}}, "cmd.exe (process 14716) in WindowsTerminal.exe, started 12/13/2026 4:59 PM"},
		{"without a host", []process{{pid: 7, name: "git.exe", started: started}}, "git.exe (process 7), started 12/13/2026 4:59 PM"},
		{"without a start time", []process{{pid: 7, name: "git.exe", host: "bash.exe"}}, "git.exe (process 7) in bash.exe"},
		{"several", []process{{pid: 7, name: "git.exe"}, {pid: 8, name: "pwsh.exe", host: "explorer.exe"}}, "git.exe (process 7), pwsh.exe (process 8) in explorer.exe"},
		{"plan session", []process{{pid: 25876, name: "claude.exe", host: "bot-sessions.exe", started: started, session: &session.Session{Issue: 422, Mode: "plan", WrapperPID: 22480}}}, "claude.exe (process 25876), the plan session for #422"},
		{"draft session", []process{{pid: 9, name: "claude.exe", session: &session.Session{Mode: "draft", WrapperPID: 8}}}, "claude.exe (process 9), a draft session"},
		{"older release's session", []process{{pid: 9, name: "claude.exe", session: &session.Session{Issue: 7, Mode: "execute", WrapperPID: 8}}}, "claude.exe (process 9), the execute session for #7"},
	}
	for _, tt := range tests {
		if got := describeProcesses(tt.others); got != tt.want {
			t.Errorf("%s: describeProcesses = %q, want %q", tt.name, got, tt.want)
		}
	}
	older := process{session: &session.Session{Issue: 7, Mode: "execute", WrapperPID: 8}}
	if got := older.sessionIssue(); got != 7 {
		t.Errorf("sessionIssue in an older release's mode = %d, want 7", got)
	}
}

func TestStopHint(t *testing.T) {
	t.Parallel()
	root := `C:\My repo`
	plan := process{pid: 2, name: "claude.exe", session: &session.Session{Issue: 422, Mode: "plan", WrapperPID: 1}}
	wrapper := process{pid: 1, name: "bot-sessions.exe", session: &session.Session{Issue: 422, Mode: "plan", WrapperPID: 1}}
	build := process{pid: 4, name: "claude.exe", session: &session.Session{Issue: 14, Mode: "build", WrapperPID: 3}}
	draft := process{pid: 6, name: "claude.exe", session: &session.Session{Mode: "draft", WrapperPID: 5}}
	shell := process{pid: 7, name: "cmd.exe"}
	tests := []struct {
		name   string
		others []process
		want   string
	}{
		{"no session", []process{shell}, "close them"},
		{"one session", []process{wrapper, plan}, `run bot-sessions -C "C:\My repo" end 422 to stop the session`},
		{"two sessions", []process{plan, build}, `run bot-sessions -C "C:\My repo" end 422 14 to stop the sessions`},
		{"a session and a shell", []process{shell, plan}, `close the other programs, and run bot-sessions -C "C:\My repo" end 422 to stop the session`},
		{"a draft session", []process{draft}, "close them"},
		{"a draft session and a plan session", []process{draft, plan}, `close the other programs, and run bot-sessions -C "C:\My repo" end 422 to stop the session`},
	}
	for _, tt := range tests {
		if got := stopHint(root, tt.others); got != tt.want {
			t.Errorf("%s: stopHint = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestWaitEndedAsksTheRunner(t *testing.T) {
	t.Parallel()
	r := &countdownRunner{checks: 2}
	if !waitEnded(r, 1, time.Time{}, time.Minute) {
		t.Error("waitEnded = false for a process that ended, want true")
	}
	if r.checks != -1 {
		t.Errorf("checks left = %d, want -1", r.checks)
	}
	if waitEnded(&countdownRunner{checks: 1 << 30}, 1, time.Time{}, 0) {
		t.Error("waitEnded = true for a process that still runs, want false")
	}
}

func setCloser(t *testing.T, e *env, worktree string, pid int, claimed time.Time) {
	t.Helper()
	err := e.updateSessions(func(records []session.Session) ([]session.Session, error) {
		for i := range records {
			if e.samePath(records[i].Worktree, worktree) {
				records[i].ClosingPID, records[i].ClosingStarted = pid, claimed
			}
		}
		return records, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCloseSessionLeavesUnrecordedWorktree(t *testing.T) {
	t.Parallel()
	e, wt := startedSession(t)
	if err := e.updateSessions(func([]session.Session) ([]session.Session, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	root, err := e.git.Root(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	var stdout strings.Builder
	removed, err := e.closeSession(root, session.Session{Worktree: wt}, false, false, func(string) bool { return true }, &stdout)
	if err != nil || removed {
		t.Fatalf("closeSession = %v, %v, want false", removed, err)
	}
	if want := wt + " has no session record; to remove it, run: git worktree remove \"" + wt + "\"\n"; stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("the unrecorded worktree is gone: %v", err)
	}

	mustGit(t, root, "worktree", "remove", wt)
	stdout.Reset()
	removed, err = e.closeSession(root, session.Session{Worktree: wt}, false, false, func(string) bool { return true }, &stdout)
	if err != nil || removed || stdout.String() != "" {
		t.Errorf("after the folder is gone: closeSession = %v, %v, stdout = %q, want false and no output", removed, err, stdout.String())
	}
}

func TestCloseSessionClaim(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name        string
		closerEnded bool
		wantRemoved bool
	}{
		{"closer runs", false, false},
		{"closer ended", true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e, wt := startedSession(t)
			root, err := e.git.Root(e.dir)
			if err != nil {
				t.Fatal(err)
			}
			closer, claimed := os.Getpid(), time.Now()
			if tt.closerEnded {
				// The claim predates the closer, so on Windows a process that
				// reuses its PID is newer than the claim and doesn't count.
				dead := helperCommand("exit")
				if err := dead.Run(); err != nil {
					t.Fatal(err)
				}
				closer = dead.Process.Pid
			}
			setCloser(t, e, wt, closer, claimed)
			removed, err := e.closeSession(root, session.Session{Worktree: wt}, false, false, func(string) bool { return false }, io.Discard)
			if err != nil || removed != tt.wantRemoved {
				t.Fatalf("closeSession = %v, %v, want %v", removed, err, tt.wantRemoved)
			}
			if _, err := os.Stat(wt); (err == nil) == tt.wantRemoved {
				t.Errorf("worktree exists = %v, want %v", err == nil, !tt.wantRemoved)
			}
			if records, err := e.loadSessions(); err != nil || (len(records) == 0) != tt.wantRemoved {
				t.Errorf("records = %+v, %v", records, err)
			}
		})
	}
}

// fakeReviews makes roborev list the jobs and makes roborev wait run finish
// with the ids it got. It fails the test when roborev wait runs but finish is
// nil.
func fakeReviews(t *testing.T, e *env, jobs *[]roborev.Job, listErr error, finish func(ids []int)) {
	t.Helper()
	e.listReviews = func(_ *env, _ string, args ...string) ([]roborev.Job, error) {
		if !slices.Contains(args, "--all-branches") {
			t.Errorf("roborev list args = %q, want --all-branches", args)
		}
		if listErr != nil {
			return nil, listErr
		}
		return *jobs, nil
	}
	e.waitReviews = func(_ *env, _ string, ids []int, timeout time.Duration) {
		if finish == nil {
			t.Errorf("roborev wait ran for %v", ids)
			return
		}
		if timeout != reviewWait {
			t.Errorf("timeout = %v, want %v", timeout, reviewWait)
		}
		finish(ids)
	}
}

func closeStarted(t *testing.T, e *env, wt string) (bool, string, error) {
	t.Helper()
	root, err := e.git.Root(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	var stdout strings.Builder
	removed, err := e.closeSession(root, session.Session{Worktree: wt}, false, false, func(string) bool { return true }, &stdout)
	return removed, stdout.String(), err
}

func TestCloseSessionWaitsForReviews(t *testing.T) {
	t.Parallel()
	e, wt := startedSession(t)
	jobs := []roborev.Job{{ID: 7, Status: "running", WorktreePath: wt}}
	var waited []int
	fakeReviews(t, e, &jobs, nil, func(ids []int) {
		waited = ids
		jobs[0].Status = "done"
	})
	removed, stdout, err := closeStarted(t, e, wt)
	if err != nil || !removed {
		t.Fatalf("closeSession = %v, %v, want true", removed, err)
	}
	if !slices.Equal(waited, []int{7}) {
		t.Errorf("roborev wait got %v, want [7]", waited)
	}
	if want := "waiting for roborev review 7 in " + wt + "\nremoved " + wt + "\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if _, err := os.Stat(wt); err == nil {
		t.Error("the worktree stays")
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 0 {
		t.Errorf("records = %+v, %v, want none", records, err)
	}
}

func TestCloseSessionWaitsForReviewThatWorksInTheWorktree(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("git removes a worktree that a process works in outside Windows")
	}
	e, wt := startedSession(t)
	_, reviewEnds := runIn(t, wt)
	jobs := []roborev.Job{{ID: 7, Status: "running", WorktreePath: wt}}
	fakeReviews(t, e, &jobs, nil, func([]int) {
		reviewEnds()
		jobs[0].Status = "done"
	})
	removed, stdout, err := closeStarted(t, e, wt)
	if err != nil || !removed {
		t.Fatalf("closeSession = %v, %v, want true", removed, err)
	}
	if want := "waiting for roborev review 7 in " + wt + "\nremoved " + wt + "\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if _, err := os.Stat(wt); err == nil {
		t.Error("the worktree stays")
	}
}

func TestCloseSessionAsksBeforeWaitingForReviews(t *testing.T) {
	t.Parallel()
	e, wt := startedSession(t)
	writeFile(t, filepath.Join(wt, "notes.txt"), "draft\n")
	jobs := []roborev.Job{{ID: 7, Status: "running", WorktreePath: wt}}
	var steps []string
	fakeReviews(t, e, &jobs, nil, func([]int) {
		steps = append(steps, "wait")
		jobs[0].Status = "done"
	})
	root, err := e.git.Root(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	confirm := func(string) bool { steps = append(steps, "question"); return true }
	if removed, err := e.closeSession(root, session.Session{Worktree: wt}, false, false, confirm, io.Discard); err != nil || !removed {
		t.Fatalf("closeSession = %v, %v, want true", removed, err)
	}
	if want := []string{"question", "wait"}; !slices.Equal(steps, want) {
		t.Errorf("steps = %q, want %q", steps, want)
	}
}

func TestCloseSessionReportsRunningReview(t *testing.T) {
	t.Parallel()
	e, wt := startedSession(t)
	jobs := []roborev.Job{{ID: 7, Status: "running", WorktreePath: wt}, {ID: 8, Status: "queued", WorktreePath: wt}}
	fakeReviews(t, e, &jobs, nil, func([]int) { jobs[1].Status = "running" })
	removed, _, err := closeStarted(t, e, wt)
	want := "roborev review 7 8 still runs in " + wt + "; run the command again after it finishes"
	if removed || err == nil || err.Error() != want {
		t.Fatalf("closeSession = %v, %v, want false and %q", removed, err, want)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("the worktree is gone: %v", err)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != 0 {
		t.Errorf("records = %+v, %v, want one released record", records, err)
	}
}

func TestCloseSessionIgnoresOtherReviews(t *testing.T) {
	t.Parallel()
	e, wt := startedSession(t)
	jobs := []roborev.Job{
		{ID: 5, Status: "running", WorktreePath: t.TempDir()},
		{ID: 6, Status: "queued"},
		{ID: 7, Status: "done", WorktreePath: wt},
		{ID: 8, Status: "failed", WorktreePath: wt},
	}
	fakeReviews(t, e, &jobs, nil, nil)
	removed, stdout, err := closeStarted(t, e, wt)
	if err != nil || !removed || stdout != "removed "+wt+"\n" {
		t.Fatalf("closeSession = %v, %v, stdout %q, want true and only the removal", removed, err, stdout)
	}
}

func TestCloseSessionRemovesWithoutRoborev(t *testing.T) {
	t.Parallel()
	e, wt := startedSession(t)
	fakeReviews(t, e, nil, errors.New("exec: \"roborev\": executable file not found"), nil)
	removed, stdout, err := closeStarted(t, e, wt)
	if err != nil || !removed || stdout != "removed "+wt+"\n" {
		t.Fatalf("closeSession = %v, %v, stdout %q, want true and only the removal", removed, err, stdout)
	}
}

// endingRunner records the processes that its End ends and the Ctrl+C
// that its Interrupt sends. It runs one multiplexer session.
type endingRunner struct {
	runner.Multiplexer
	session     runner.Info
	ended       []int
	interrupted []string
	killed      []string
	killErr     error
}

func (r *endingRunner) End(pid int, _ time.Time) error {
	r.ended = append(r.ended, pid)
	return nil
}

func (r *endingRunner) List(string) ([]runner.Info, error) {
	return []runner.Info{r.session}, nil
}

func (r *endingRunner) Kill(name string) error {
	r.killed = append(r.killed, name)
	return r.killErr
}

func (r *endingRunner) Interrupt(name string, pid int, _ time.Time) error {
	r.interrupted = append(r.interrupted, fmt.Sprintf("%s %d", name, pid))
	return nil
}

func TestEndSessionSkipsCtrlCForCodex(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	e.goos = "windows"
	fake := &endingRunner{session: runner.Info{Name: "app#14", Options: map[string]string{"worktree": "/w/14"}}}
	e.newRunner = func(*env) runner.Runner { return fake }
	e.sharesConsole = func(int) bool { return false }
	sleeper := startSleeper(t)
	rec := session.Session{Agent: "codex", AgentPID: sleeper.pid, Started: sleeper.started, Worktree: "/w/14", Name: "app#14"}
	if err := e.endSession(rec); err != nil || len(fake.interrupted) != 0 {
		t.Errorf("endSession for Codex = %v and interrupted %q, want no Ctrl+C", err, fake.interrupted)
	}
}

func TestEndSessionInterruptsClaudeCodeThroughTheMultiplexer(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Claude Code gets Ctrl+C before it ends only on Windows")
	}
	t.Parallel()
	e := testEnv(t, t.TempDir())
	e.goos = "windows"
	e.killWait = 100 * time.Millisecond
	fake := &endingRunner{session: runner.Info{Name: "app#14", Options: map[string]string{"worktree": "/w/14"}}}
	e.newRunner = func(*env) runner.Runner { return fake }
	shared := false
	e.sharesConsole = func(int) bool { return shared }
	agent := startSleeper(t)
	rec := session.Session{AgentPID: agent.pid, Started: agent.started, Worktree: "/w/14", Name: "app#14"}
	if err := e.endSession(rec); err != nil || !slices.Equal(fake.interrupted, []string{fmt.Sprintf("app#14 %d", agent.pid)}) || agent.running() {
		t.Errorf("endSession = %v, interrupted %q, agent running %v, want Ctrl+C to app#14 for %d and the agent ended", err, fake.interrupted, agent.running(), agent.pid)
	}
	// A session that ends itself shares the agent's console.
	shared = true
	fake.interrupted = nil
	agent = startSleeper(t)
	rec.AgentPID, rec.Started = agent.pid, agent.started
	if err := e.endSession(rec); err != nil || len(fake.interrupted) != 0 || agent.running() {
		t.Errorf("endSession of a session that ends itself = %v, interrupted %q, agent running %v, want the agent ended without Ctrl+C", err, fake.interrupted, agent.running())
	}
}

func TestEndAgentInterruptsOnTheWrappersConsole(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Claude Code gets Ctrl+C before it ends only on Windows")
	}
	t.Parallel()
	e := testEnv(t, t.TempDir())
	e.goos = "windows"
	e.killWait = 100 * time.Millisecond
	fake := &endingRunner{session: runner.Info{Name: "app#14", Options: map[string]string{"worktree": "/w/14"}}}
	e.newRunner = func(*env) runner.Runner { return fake }
	// The wrapper shares Claude Code's console on a hand-off, and ignores
	// the Ctrl+C.
	e.sharesConsole = func(int) bool { return true }
	agent := startSleeper(t)
	rec := session.Session{AgentPID: agent.pid, Started: agent.started, Worktree: "/w/14", Name: "app#14"}
	if err := e.endAgent(rec); err != nil || !slices.Equal(fake.interrupted, []string{fmt.Sprintf("app#14 %d", agent.pid)}) {
		t.Errorf("endAgent = %v and interrupted %q, want Ctrl+C to app#14 for %d", err, fake.interrupted, agent.pid)
	}
}

func TestEndSessionSendsNoCtrlCOnLinux(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	e.goos = "linux"
	fake := &endingRunner{session: runner.Info{Name: "app#14", Options: map[string]string{"worktree": "/w/14"}}}
	e.newRunner = func(*env) runner.Runner { return fake }
	e.sharesConsole = func(int) bool { return false }
	rec := session.Session{WrapperPID: 41, AgentPID: 42, Worktree: "/w/14", Name: "app#14"}
	if err := e.endSession(rec); err != nil || len(fake.interrupted) != 0 || !slices.Equal(fake.ended, []int{41}) || !slices.Equal(fake.killed, []string{"app#14"}) {
		t.Errorf("endSession on Linux = %v, interrupted %q, ended %v, killed %q, want only the wrapper ended and app#14 killed", err, fake.interrupted, fake.ended, fake.killed)
	}
}

func TestEndSessionReportsAFailedKill(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	e.goos = "linux"
	fake := &endingRunner{session: runner.Info{Name: "app#14"}, killErr: errors.New("tmux kill-session: exit status 1")}
	e.newRunner = func(*env) runner.Runner { return fake }
	rec := session.Session{WrapperPID: 41, Worktree: "/w/14", Name: "app#14"}
	if err := e.endSession(rec); err == nil || err.Error() != "tmux kill-session: exit status 1" {
		t.Errorf("endSession with a session that stays = %v, want the kill's error", err)
	}
	// A session that ended with its wrapper is gone, and the kill's error
	// counts for nothing.
	fake.session.Name = "app#16"
	if err := e.endSession(rec); err != nil {
		t.Errorf("endSession with a session that ended = %v, want nil", err)
	}
}
