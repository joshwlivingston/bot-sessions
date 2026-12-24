package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func runQueueCode(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"queue"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func setQueue(t *testing.T, e *env, issues ...int) {
	t.Helper()
	if err := e.addToQueue(issues); err != nil {
		t.Fatal(err)
	}
}

func setPoller(t *testing.T, e *env, p *pollerState) {
	t.Helper()
	if err := e.updateQueue(func(q *queueState) { q.Poller = p }); err != nil {
		t.Fatal(err)
	}
}

func loadQueue(t *testing.T, e *env) queueState {
	t.Helper()
	q, err := e.loadQueue()
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func queuedIssues(t *testing.T, e *env) []int {
	t.Helper()
	return loadQueue(t, e).Issues
}

func logPath(t *testing.T, e *env) string {
	t.Helper()
	path, err := e.queueLogPath()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// fakePoller makes queue record each poller start instead of starting one.
// Each started poller gets process id 4321.
func fakePoller(e *env) *int {
	var starts int
	e.startPoller = func(*env, string, bool) (int, time.Time, error) {
		starts++
		return 4321, time.Now(), nil
	}
	return &starts
}

// newQueueEnv is an env in an adopted repository where every tool is
// installed, and GitHub reports #40 as blocked by #38, #41 with the open
// sub-issue #42, #52 as blocked by #40 with the open sub-issue #53, #60 as
// closed and #61 as open without blockers.
func newQueueEnv(t *testing.T) *env {
	t.Helper()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	fakePoller(e)
	setStages(t, e, map[int]gh.MergeTarget{
		40: openIssue,
		41: openIssue,
		52: openIssue,
		60: closedIssue,
		61: openIssue,
	}, []gh.Issue{
		issue(40, blockedBy(ref(38, "OPEN"))),
		issue(41, subIssues(ref(42, "OPEN"))),
		issue(52, blockedBy(ref(40, "OPEN")), subIssues(ref(53, "OPEN"))),
		issue(61),
	})
	return e
}

// deadProcess is the id of a process that has exited.
func deadProcess(t *testing.T) int {
	t.Helper()
	cmd := helperCommand("stdout", "done")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

func TestQueueAddsRangeAndPullRequest(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	e.rangeIssues = func(_ *env, first, last int) ([]int, error) { return []int{40, 41}, nil }
	e.fetchNumbers = func(*env, string, string, []int) (map[int][]int, error) { return map[int][]int{50: {52}}, nil }
	code, stdout, stderr := runQueueCode(e, "40:41", "50")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "PR #50 closes #52\n#40 is blocked by #38\n#41 has open sub-issues: #42\n#52 is blocked by #40 and has open sub-issues: #53\n" +
		"started the poller as process 4321; its log is " + logPath(t, e) + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if got, want := queuedIssues(t, e), []int{40, 41, 52}; !slices.Equal(got, want) {
		t.Errorf("queue = %v, want %v", got, want)
	}
}

func TestQueueLeavesOutNumbersThatArentIssues(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	code, stdout, stderr := runQueueCode(e, "40", "99")
	if want := "bot-sessions queue: #99 isn't an issue in o/r\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if want := "#40 is blocked by #38\nstarted the poller as process 4321; its log is " + logPath(t, e) + "\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if got, want := queuedIssues(t, e), []int{40}; !slices.Equal(got, want) {
		t.Errorf("queue = %v, want %v", got, want)
	}
}

func TestQueueWritesNothingWithoutIssues(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	starts := fakePoller(e)
	code, stdout, stderr := runQueueCode(e, "99")
	if want := "bot-sessions queue: #99 isn't an issue in o/r\n"; code != 1 || stdout != "" || stderr != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1, none and %q", code, stdout, stderr, want)
	}
	dir, err := e.sessionsDir(e)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, queueFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat %s: %v, want the file to be missing", queueFile, err)
	}
	if *starts != 0 {
		t.Errorf("poller starts = %d, want 0", *starts)
	}
}

func TestQueueHandsOffInsideFiledDraftSession(t *testing.T) {
	e := newQueueEnv(t)
	starts := fakePoller(e)
	wt := t.TempDir()
	addRecord(t, e, withState(session.Session{Mode: "draft", Worktree: wt}, recordState{filed: true}))
	t.Setenv(worktreeEnv, wt)
	code, stdout, stderr := runQueueCode(e, "61")
	if want := "the draft session for " + filepath.Base(wt) + " closes after this turn when it is ready, and then bot-sessions queue 61 runs in its tab\n"; code != 0 || stdout != want || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and none", code, stdout, stderr, want)
	}
	if got := queuedIssues(t, e); len(got) != 0 || *starts != 0 {
		t.Errorf("queue = %v, poller starts = %d, want an empty queue and no start", got, *starts)
	}

	os.Unsetenv(worktreeEnv)
	if _, err := e.updateRecord(wt, func(r *session.Session) { handOffTurn(r) }); err != nil {
		t.Fatal(err)
	}
	next, err := e.takeNext(wt)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(next, []string{"queue", "61"}) {
		t.Fatalf("next = %q, want queue 61", next)
	}
	if code, _, stderr := runQueueCode(e, next[1:]...); code != 0 {
		t.Fatalf("%q: exit code = %d, stderr:\n%s", next, code, stderr)
	}
	if got := queuedIssues(t, e); !slices.Equal(got, []int{61}) || *starts != 1 {
		t.Errorf("queue = %v, poller starts = %d, want [61] and 1", got, *starts)
	}
}

func TestQueueAllAsksAtOnceInsideFiledDraftSession(t *testing.T) {
	e := newQueueEnv(t)
	wt := t.TempDir()
	addRecord(t, e, withState(session.Session{Mode: "draft", Worktree: wt}, recordState{filed: true}))
	t.Setenv(worktreeEnv, wt)
	setStdin(e, "y\n")
	if code, stdout, stderr := runQueueCode(e, "--all"); code != 0 || !strings.Contains(stdout, "Queue 3 issues? [y/N] ") || stderr != "" {
		t.Fatalf("--all: exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if got := queuedIssues(t, e); !slices.Equal(got, []int{40, 41, 52}) {
		t.Errorf("queue = %v, want [40 41 52]", got)
	}
	code, stdout, stderr := runQueueCode(e, "--all", "--yes")
	if want := "the draft session for " + filepath.Base(wt) + " closes after this turn when it is ready, and then bot-sessions queue --all --yes runs in its tab\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("--all --yes: exit code = %d, stdout = %q, stderr = %q, want 0, %q and none", code, stdout, stderr, want)
	}
}

func TestQueueAfterPlanRunsAtOnceInsideDraftSession(t *testing.T) {
	e := newQueueEnv(t)
	wt := t.TempDir()
	addRecord(t, e, withState(session.Session{Mode: "draft", Worktree: wt}, recordState{filed: true}))
	t.Setenv(worktreeEnv, wt)
	if code, _, stderr := runPlanCode(e, "50"); code != 0 {
		t.Fatalf("plan 50: exit code = %d, stderr:\n%s", code, stderr)
	}
	if code, _, stderr := runQueueCode(e, "61"); code != 0 || stderr != "" {
		t.Fatalf("queue 61: exit code = %d, stderr:\n%s", code, stderr)
	}
	if got := queuedIssues(t, e); !slices.Equal(got, []int{61}) {
		t.Errorf("queue = %v, want [61]", got)
	}

	os.Unsetenv(worktreeEnv)
	if _, err := e.updateRecord(wt, func(r *session.Session) { handOffTurn(r) }); err != nil {
		t.Fatal(err)
	}
	if next, err := e.takeNext(wt); err != nil || !slices.Equal(next, []string{"plan", "50"}) {
		t.Errorf("e.takeNext(wt) = %q, %v, want plan 50", next, err)
	}
}

func TestQueueRunsAtOnceInsideUnfinishedDraftSession(t *testing.T) {
	e := newQueueEnv(t)
	wt := t.TempDir()
	addRecord(t, e, session.Session{Mode: "draft", Worktree: wt})
	t.Setenv(worktreeEnv, wt)
	if code, _, stderr := runQueueCode(e, "61"); code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got := queuedIssues(t, e); !slices.Equal(got, []int{61}) {
		t.Errorf("queue = %v, want [61]", got)
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if next := records[0].Next(); len(next) != 0 {
		t.Errorf("next = %q, want none", next)
	}
}

func TestQueueList(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	list := func(golden string) {
		t.Helper()
		code, stdout, stderr := runQueueCode(e)
		if code != 0 || stderr != "" {
			t.Errorf("exit code = %d, stderr = %q, want 0 and none", code, stderr)
		}
		assertGolden(t, golden, stdout)
	}
	list("queue-list-empty")
	setQueue(t, e, 61, 40, 52, 60, 99)
	list("queue-list")
}

func TestQueueLog(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	code, stdout, stderr := runQueueCode(e, "--log")
	if want := "the poller has written no log\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	log := "2026-01-02T03:04:05Z took #40 off the queue\n2026-01-02T03:09:05Z the queue is empty; the poller exits\n"
	path := logPath(t, e)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = runQueueCode(e, "--log")
	if code != 0 || stdout != log || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, log)
	}
}

func TestQueueIntervalWithoutIssues(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	starts := fakePoller(e)
	setQueue(t, e, 40)
	checked := time.Now().Add(-time.Minute).Truncate(time.Second)
	setPoller(t, e, &pollerState{PID: 99, Started: checked, Checked: checked})
	for _, tt := range []struct{ arg, want string }{{"2m", "2m0s"}, {"30s", "30s"}} {
		code, stdout, stderr := runQueueCode(e, "--interval", tt.arg)
		if want := "the poller checks GitHub every " + tt.want + "\n"; code != 0 || stdout != want || stderr != "" {
			t.Errorf("--interval %s: exit code = %d, stdout = %q, stderr = %q, want 0 and %q", tt.arg, code, stdout, stderr, want)
		}
		q := loadQueue(t, e)
		if q.Interval != tt.want || !slices.Equal(q.Issues, []int{40}) || q.Poller == nil || q.Poller.PID != 99 || !q.Poller.Checked.Equal(checked) {
			t.Errorf("--interval %s: queue = %+v, want interval %s, issue 40 and process 99 checked at %v", tt.arg, q, tt.want, checked)
		}
	}
	if *starts != 0 {
		t.Errorf("poller starts = %d, want 0", *starts)
	}
}

func TestQueueSavesIntervalBeforeStartingPoller(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"40", "--interval", "2m"}, {"--all", "--yes", "--interval", "2m"}} {
		e := newQueueEnv(t)
		var saved []string
		e.startPoller = func(e *env, _ string, _ bool) (int, time.Time, error) {
			// startPoller runs under the records' lock, so it reads the file
			// directly.
			dir, err := e.sessionsDir(e)
			if err != nil {
				t.Fatal(err)
			}
			q, err := readQueue(dir)
			if err != nil {
				t.Fatal(err)
			}
			saved = append(saved, q.Interval)
			return 4321, time.Now(), nil
		}
		code, stdout, stderr := runQueueCode(e, args...)
		if code != 0 || stderr != "" {
			t.Fatalf("%q: exit code = %d, stderr:\n%s", args, code, stderr)
		}
		if want := []string{"2m0s"}; !slices.Equal(saved, want) {
			t.Errorf("%q: interval when the poller started = %q, want %q", args, saved, want)
		}
		if !strings.Contains(stdout, "the poller checks GitHub every 2m0s\n") {
			t.Errorf("%q: stdout = %q, want the saved interval", args, stdout)
		}
	}
}

func TestQueueRemove(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	setQueue(t, e, 40, 41, 52, 60)
	code, stdout, stderr := runQueueCode(e, "--remove", "41", "45", "50:59")
	if want := "took #41 off the queue\ntook #52 off the queue\n#45 isn't on the queue\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if got, want := queuedIssues(t, e), []int{40, 60}; !slices.Equal(got, want) {
		t.Errorf("queue = %v, want %v", got, want)
	}
	code, stdout, stderr = runQueueCode(e, "--remove", "--all")
	if want := "took #40 off the queue\ntook #60 off the queue\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if got := queuedIssues(t, e); len(got) != 0 {
		t.Errorf("queue = %v, want it empty", got)
	}
}

func TestQueueAll(t *testing.T) {
	t.Parallel()
	const list = "#40 is blocked by #38\n#41 has open sub-issues: #42\n"
	tests := []struct {
		name, input string
		args        []string
		want        string
		queued      []int
	}{
		{"no", "n\n", []string{"--all"}, list + "Queue 2 issues? [y/N] queued no issue\n", nil},
		{"yes", "y\n", []string{"--all"}, list + "Queue 2 issues? [y/N] started the poller", []int{40, 41}},
		{"--yes", "", []string{"--all", "--yes"}, list + "started the poller", []int{40, 41}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newQueueEnv(t)
			// #52 has a recorded session, and bot-sessions --all doesn't skip it.
			addRecord(t, e, session.Session{Issue: 52, Mode: "plan", Worktree: filepath.Join(e.dir, "wt-52")})
			setStdin(e, tt.input)
			code, stdout, stderr := runQueueCode(e, tt.args...)
			want := tt.want
			if tt.queued != nil {
				want += " as process 4321; its log is " + logPath(t, e) + "\n"
			}
			if code != 0 || stdout != want || stderr != "" {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
			}
			if got := queuedIssues(t, e); !slices.Equal(got, tt.queued) {
				t.Errorf("queue = %v, want %v", got, tt.queued)
			}
		})
	}
}

func TestQueueRejectsArguments(t *testing.T) {
	t.Parallel()
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"--yes"}, "--yes needs --all"},
		{[]string{"--remove"}, "--remove needs at least one number or range, or --all"},
		{[]string{"--remove", "--all", "3"}, "--all can't be used with numbers"},
		{[]string{"--remove", "--all", "--yes"}, "--yes can't be used with --remove"},
		{[]string{"--remove", "x"}, `"x" is neither an issue number nor a range FIRST:LAST`},
		{[]string{"--all", "3"}, "--all can't be used with numbers"},
		{[]string{"--stop", "3"}, "--stop can't be used with other flags or numbers"},
		{[]string{"--stop", "--remove", "--all"}, "--stop can't be used with other flags or numbers"},
		{[]string{"--poll", "--stop"}, "--poll can't be used with other flags or numbers"},
		{[]string{"--poll", "--refresh"}, "--poll can't be used with other flags or numbers"},
		{[]string{"--refresh", "3"}, "--refresh can't be used with other flags or numbers"},
		{[]string{"--refresh", "--all"}, "--refresh can't be used with other flags or numbers"},
		{[]string{"--refresh", "--remove", "--all"}, "--refresh can't be used with other flags or numbers"},
		{[]string{"--refresh", "--stop"}, "--refresh can't be used with other flags or numbers"},
		{[]string{"--interval", "0"}, "--interval must be more than 0, got 0s"},
		{[]string{"--interval", "-1m"}, "--interval must be more than 0, got -1m0s"},
		{[]string{"--interval", "1m", "--stop"}, "--stop can't be used with other flags or numbers"},
		{[]string{"--interval", "1m", "--remove", "3"}, "--interval can't be used with --remove"},
		{[]string{"--interval", "1m", "--poll"}, "--poll can't be used with other flags or numbers"},
		{[]string{"--interval", "1m", "--refresh"}, "--refresh can't be used with other flags or numbers"},
		{[]string{"--log", "3"}, "--log can't be used with other flags or numbers"},
		{[]string{"--log", "--all"}, "--log can't be used with other flags or numbers"},
		{[]string{"--log", "--stop"}, "--log can't be used with other flags or numbers"},
		{[]string{"--log", "--interval", "1m"}, "--log can't be used with other flags or numbers"},
	}
	for _, tt := range tests {
		e := testEnv(t, newStartRepo(t))
		code, stdout, stderr := runQueueCode(e, tt.args...)
		want := "bot-sessions queue: " + tt.want + "\n" + queueUsage + "\n"
		if code != 2 || stdout != "" || stderr != want {
			t.Errorf("%q: exit code = %d, stdout = %q, stderr = %q, want 2, none and %q", tt.args, code, stdout, stderr, want)
		}
	}
	e := testEnv(t, newStartRepo(t))
	want := `bot-sessions queue: invalid argument "x" for "--interval" flag: time: invalid duration "x"`
	if code, stdout, stderr := runQueueCode(e, "--interval", "x"); code != 2 || stdout != "" || !strings.HasPrefix(stderr, want) {
		t.Errorf("--interval x: exit code = %d, stdout = %q, stderr = %q, want 2, none and %q", code, stdout, stderr, want)
	}
	if code, stdout, stderr := runQueueCode(e); code != 0 || stdout != "the queue is empty\n" || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and an empty queue", code, stdout, stderr)
	}
}

func TestQueueStartsOnePoller(t *testing.T) {
	t.Parallel()
	pid, _ := startHelper(t, "sleep")
	tests := []struct {
		name   string
		poller func(t *testing.T) *pollerState
		starts int
	}{
		{"running", func(*testing.T) *pollerState {
			return &pollerState{PID: pid, Started: time.Now(), Checked: time.Now()}
		}, 0},
		{"dead process", func(t *testing.T) *pollerState {
			return &pollerState{PID: deadProcess(t), Started: time.Now(), Checked: time.Now()}
		}, 1},
		{"old check", func(*testing.T) *pollerState {
			return &pollerState{PID: pid, Started: time.Now(), Checked: time.Now().Add(-time.Hour)}
		}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newQueueEnv(t)
			starts := fakePoller(e)
			setPoller(t, e, tt.poller(t))
			code, stdout, stderr := runQueueCode(e, "40")
			if code != 0 || stderr != "" {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			if *starts != tt.starts {
				t.Errorf("poller starts = %d, want %d", *starts, tt.starts)
			}
			wantPID := pid
			if tt.starts == 1 {
				wantPID = 4321
			}
			if got := loadQueue(t, e).Poller; got == nil || got.PID != wantPID {
				t.Errorf("poller = %+v, want process %d", got, wantPID)
			}
			if tt.starts == 0 && !strings.Contains(stdout, fmt.Sprintf("the poller runs as process %d;", pid)) {
				t.Errorf("stdout = %q, want the running poller", stdout)
			}
		})
	}
}

func TestQueueStartFailureKeepsIssues(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	e.startPoller = func(*env, string, bool) (int, time.Time, error) { return 0, time.Time{}, errors.New("boom") }
	code, _, stderr := runQueueCode(e, "40")
	if want := "bot-sessions queue: can't start the poller: boom\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if got, want := queuedIssues(t, e), []int{40}; !slices.Equal(got, want) {
		t.Errorf("queue = %v, want %v", got, want)
	}
}

func TestQueueStop(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	setQueue(t, e, 40, 41)
	pid, _ := startHelper(t, "sleep")
	started := time.Now()
	setPoller(t, e, &pollerState{PID: pid, Started: started, Checked: started})
	code, stdout, stderr := runQueueCode(e, "--stop")
	if want := fmt.Sprintf("stopped the poller, process %d\n", pid); code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if err := runner.WaitDead(pid, started, 10*time.Second); err != nil {
		t.Errorf("the poller's process still runs: %v", err)
	}
	q := loadQueue(t, e)
	if q.Poller != nil || !slices.Equal(q.Issues, []int{40, 41}) {
		t.Errorf("queue = %+v, want issues [40 41] without a poller", q)
	}
	code, stdout, stderr = runQueueCode(e, "--stop")
	if want := "the poller is not running\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
}

func TestQueueStopLeavesStaleProcessAlone(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	setQueue(t, e, 40)
	pid, _ := startHelper(t, "sleep")
	started := time.Now()
	setPoller(t, e, &pollerState{PID: pid, Started: started, Checked: started.Add(-time.Hour)})
	code, stdout, stderr := runQueueCode(e, "--stop")
	if want := "the poller is not running\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if !runner.Alive(pid, started) {
		t.Error("--stop ended a process whose poller entry is stale")
	}
	if q := loadQueue(t, e); q.Poller != nil {
		t.Errorf("poller = %+v, want none", q.Poller)
	}
}

// runPoll runs the poller until the queue is empty or it has slept checks
// times. Each sleep is the saved interval, or queueInterval without one.
func runPoll(t *testing.T, e *env, checks int) (int, string, string) {
	t.Helper()
	q := loadQueue(t, e)
	if q.Poller == nil {
		setPoller(t, e, &pollerState{PID: os.Getpid(), Started: time.Now(), Checked: time.Now()})
	}
	want := q.interval(queueInterval)
	slept := 0
	e.sleep = func(_ context.Context, d time.Duration) bool {
		if d != want {
			t.Errorf("the poller sleeps %s, want %s", d, want)
		}
		slept++
		return slept < checks
	}
	return runQueueCode(e, "--poll")
}

func TestPollRunsUnblockedIssues(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	ran := recordCommands(t, e)
	setQueue(t, e, 40, 60, 61)
	code, stdout, stderr := runPoll(t, e, 1)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := []string{"plan 61 without asking"}; !slices.Equal(*ran, want) {
		t.Errorf("commands = %q, want %q", *ran, want)
	}
	for _, want := range []string{" took #60, #61 off the queue\n", " #60 is done\n", " bot-sessions plan 61\n"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want it to hold %q", stdout, want)
		}
	}
	q := loadQueue(t, e)
	if !slices.Equal(q.Issues, []int{40}) || q.Poller == nil || q.Poller.PID != os.Getpid() {
		t.Errorf("queue = %+v, want issue 40 and this process as the poller", q)
	}
}

func TestPollExitsWhenQueueEmpties(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	recordCommands(t, e)
	setQueue(t, e, 61)
	code, stdout, stderr := runPoll(t, e, 5)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !strings.HasSuffix(stdout, " the queue is empty; the poller exits\n") {
		t.Errorf("stdout = %q, want the poller to exit", stdout)
	}
	if q := loadQueue(t, e); len(q.Issues) != 0 || q.Poller != nil {
		t.Errorf("queue = %+v, want it empty without a poller", q)
	}
}

func TestPollReadsIntervalBeforeEachWait(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	setQueue(t, e, 40)
	setPoller(t, e, &pollerState{PID: os.Getpid(), Started: time.Now(), Checked: time.Now()})
	if code := e.saveInterval(30*time.Second, io.Discard, io.Discard); code != 0 {
		t.Fatalf("saveInterval: exit code = %d", code)
	}
	var waits []time.Duration
	e.sleep = func(_ context.Context, d time.Duration) bool {
		waits = append(waits, d)
		if len(waits) == 1 {
			if code := e.saveInterval(time.Minute, io.Discard, io.Discard); code != 0 {
				t.Fatalf("saveInterval: exit code = %d", code)
			}
		}
		return len(waits) < 2
	}
	if code, _, stderr := runQueueCode(e, "--poll"); code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := []time.Duration{30 * time.Second, time.Minute}; !slices.Equal(waits, want) {
		t.Errorf("waits = %v, want %v", waits, want)
	}
	if p := loadQueue(t, e).Poller; p == nil || p.Interval != "1m0s" {
		t.Errorf("poller = %+v, want interval 1m0s", p)
	}
}

func TestPollKeepsIntervalAfterExit(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	recordCommands(t, e)
	setQueue(t, e, 61)
	if code := e.saveInterval(2*time.Minute, io.Discard, io.Discard); code != 0 {
		t.Fatalf("saveInterval: exit code = %d", code)
	}
	code, stdout, stderr := runPoll(t, e, 5)
	if code != 0 || stderr != "" || !strings.HasSuffix(stdout, " the queue is empty; the poller exits\n") {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0 and the poller to exit", code, stdout, stderr)
	}
	if q := loadQueue(t, e); q.Interval != "2m0s" || q.Poller != nil {
		t.Errorf("queue = %+v, want interval 2m0s without a poller", q)
	}
}

func TestQueueSeesSlowPollerRunning(t *testing.T) {
	t.Parallel()
	pid, _ := startHelper(t, "sleep")
	tests := []struct {
		name, interval string
		checked        time.Duration
	}{
		// The poller started a 1-hour wait, and the saved interval changed
		// to 30 seconds after that.
		{"long wait", "1h0m0s", 2 * time.Hour},
		// A check that runs steps outlasts three 10-second waits.
		{"long check", "10s", time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newQueueEnv(t)
			starts := fakePoller(e)
			setPoller(t, e, &pollerState{PID: pid, Started: time.Now(), Checked: time.Now().Add(-tt.checked), Interval: tt.interval})
			if code := e.saveInterval(30*time.Second, io.Discard, io.Discard); code != 0 {
				t.Fatalf("saveInterval: exit code = %d", code)
			}
			code, stdout, stderr := runQueueCode(e, "40")
			if code != 0 || stderr != "" {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			if *starts != 0 || !strings.Contains(stdout, fmt.Sprintf("the poller runs as process %d;", pid)) {
				t.Errorf("poller starts = %d, stdout = %q, want 0 and the running poller", *starts, stdout)
			}
		})
	}
}

func TestPollExitsWhenAnotherPollerRuns(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	ran := recordCommands(t, e)
	setQueue(t, e, 61)
	pid, _ := startHelper(t, "sleep")
	setPoller(t, e, &pollerState{PID: pid, Started: time.Now(), Checked: time.Now()})
	code, stdout, _ := runPoll(t, e, 5)
	if want := fmt.Sprintf(" the poller in process %d replaced this one; this poller exits\n", pid); code != 0 || !strings.HasSuffix(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q, want 0 and %q", code, stdout, want)
	}
	if len(*ran) != 0 {
		t.Errorf("commands = %q, want none", *ran)
	}
}

func TestPollRestartsForNewerCopy(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	ran := recordCommands(t, e)
	setQueue(t, e, 61)
	setPoller(t, e, &pollerState{PID: os.Getpid(), Started: time.Now(), Checked: time.Now(), Interval: "1m0s"})
	var starts []bool
	e.startPoller = func(_ *env, _ string, restarted bool) (int, time.Time, error) {
		starts = append(starts, restarted)
		return 4321, time.Now(), nil
	}
	ne := raiseCopyVersion(t, e)
	code, stdout, stderr := runPoll(t, e, 5)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	for _, want := range []string{
		fmt.Sprintf(" the local copy has schema version 99, and this bot-sessions has schema version %d; starting the installed bot-sessions in its place\n", ne.Binary),
		" started the poller as process 4321; this poller exits\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want it to hold %q", stdout, want)
		}
	}
	if !slices.Equal(starts, []bool{true}) {
		t.Errorf("starts = %v, want one restarted start", starts)
	}
	if len(*ran) != 0 {
		t.Errorf("commands = %q, want none", *ran)
	}
	q := loadQueue(t, e)
	if !slices.Equal(q.Issues, []int{61}) || q.Poller == nil || q.Poller.PID != 4321 || q.Poller.Interval != "1m0s" {
		t.Errorf("queue = %+v, want issue 61 and process 4321 as the poller", q)
	}
}

func TestRestartedPollRestartsForLaterNewerCopy(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	e.restarted = true
	recordCommands(t, e)
	starts := fakePoller(e)
	setQueue(t, e, 40)
	setPoller(t, e, &pollerState{PID: os.Getpid(), Started: time.Now(), Checked: time.Now()})
	e.sleep = func(context.Context, time.Duration) bool {
		_ = raiseCopyVersion(t, e)
		return true
	}
	if code, _, stderr := runQueueCode(e, "--poll"); code != 0 || *starts != 1 {
		t.Errorf("exit code = %d, starts = %d, stderr = %q, want 0 and 1", code, *starts, stderr)
	}
}

func TestRestartedPollExitsForNewerCopy(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	e.restarted = true
	ran := recordCommands(t, e)
	starts := fakePoller(e)
	setQueue(t, e, 61)
	ne := raiseCopyVersion(t, e)
	code, _, stderr := runPoll(t, e, 5)
	if want := " bot-sessions queue: " + ne.Error() + "\n"; code != 1 || !strings.HasSuffix(stderr, want) {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if *starts != 0 || len(*ran) != 0 {
		t.Errorf("starts = %d, commands = %q, want none", *starts, *ran)
	}
	if q := loadQueue(t, e); !slices.Equal(q.Issues, []int{61}) || q.Poller == nil || q.Poller.PID != os.Getpid() {
		t.Errorf("queue = %+v, want issue 61 and this process as the poller", q)
	}
}

func TestPollExitsAfterStop(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	ran := recordCommands(t, e)
	setQueue(t, e, 61)
	e.sleep = func(context.Context, time.Duration) bool { return true }
	code, stdout, _ := runQueueCode(e, "--poll")
	if want := " the poller was stopped; this poller exits\n"; code != 0 || !strings.HasSuffix(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q, want 0 and %q", code, stdout, want)
	}
	if q := loadQueue(t, e); len(*ran) != 0 || q.Poller != nil {
		t.Errorf("commands = %q, poller = %+v, want none and none", *ran, q.Poller)
	}
}

func TestPollLogsFailedStep(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	recordCommands(t, e, "plan 61")
	setQueue(t, e, 40, 61)
	code, _, stderr := runPoll(t, e, 1)
	if code != 0 || !strings.HasSuffix(stderr, " bot-sessions plan: boom\n") {
		t.Errorf("exit code = %d, stderr = %q, want 0 and the failure", code, stderr)
	}
	if got, want := queuedIssues(t, e), []int{40}; !slices.Equal(got, want) {
		t.Errorf("queue = %v, want %v", got, want)
	}
}

func TestPollKeepsIssuesAfterGitHubError(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	ran := recordCommands(t, e)
	e.fetchMergeTargets = func(*env, string, string, []int) (map[int]gh.MergeTarget, error) {
		return nil, errors.New("GitHub is down")
	}
	setQueue(t, e, 40, 61)
	code, _, stderr := runPoll(t, e, 2)
	if want := " bot-sessions queue: GitHub is down\n"; code != 0 || strings.Count(stderr, want) != 2 {
		t.Errorf("exit code = %d, stderr = %q, want 0 and %q twice", code, stderr, want)
	}
	if got, want := queuedIssues(t, e), []int{40, 61}; !slices.Equal(got, want) || len(*ran) != 0 {
		t.Errorf("queue = %v, commands = %q, want %v and none", got, *ran, want)
	}
}

func TestPollSkipsIssuesThatLeaveTheQueueDuringCheck(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		change func(q *queueState)
		queued []int
	}{
		{"removed", func(q *queueState) { q.Issues = []int{40} }, []int{40}},
		{"another poller", func(q *queueState) { q.Poller = &pollerState{PID: 1} }, []int{40, 61}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newQueueEnv(t)
			ran := recordCommands(t, e)
			setQueue(t, e, 40, 61)
			fetch := e.fetchMergeTargets
			e.fetchMergeTargets = func(e *env, root, remote string, numbers []int) (map[int]gh.MergeTarget, error) {
				if err := e.updateQueue(tt.change); err != nil {
					t.Fatal(err)
				}
				return fetch(e, root, remote, numbers)
			}
			if code, _, stderr := runPoll(t, e, 1); code != 0 || stderr != "" {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			if len(*ran) != 0 {
				t.Errorf("commands = %q, want none", *ran)
			}
			if got := queuedIssues(t, e); !slices.Equal(got, tt.queued) {
				t.Errorf("queue = %v, want %v", got, tt.queued)
			}
		})
	}
}

func TestQueueRefreshAgentArgs(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	tabs := fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue, 16: openIssue}, []gh.Issue{issue(14), issue(16)})
	if code, _, stderr := runQueueCode(e, "14", "--agent-args", "--model test"); code != 2 || !strings.Contains(stderr, "--agent-args needs --refresh") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	setQueue(t, e, 14, 16)
	if code, _, stderr := runQueueCode(e, "--refresh", "--agent", "codex", "--agent-args", "--add-dir 'my dir'"); code != 0 || len(*tabs) != 2 {
		t.Fatalf("tabs %q, stderr %q", *tabs, stderr)
	}
	for _, tab := range *tabs {
		i := slices.Index(tab, "codex")
		if i < 0 || len(tab) < i+6 || !slices.Equal(tab[i:i+6], []string{"codex", "--approve-for-me", "-c", "tui.terminal_title=[]", "--add-dir", "my dir"}) {
			t.Errorf("tab %q", tab)
		}
	}
}

func TestQueueRefreshRunsUnblockedIssues(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	starts := fakePoller(e)
	ran := recordCommands(t, e)
	if err := e.updateQueue(func(q *queueState) { q.Issues = []int{40, 60, 61} }); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runQueueCode(e, "--refresh")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := []string{"plan 61 without asking"}; !slices.Equal(*ran, want) {
		t.Errorf("commands = %q, want %q", *ran, want)
	}
	want := "#40 is blocked by #38\n#60 is closed\n#61 has no open blockers or sub-issues\ntook #60, #61 off the queue\n"
	if !strings.HasPrefix(stdout, want) || !strings.Contains(stdout, "bot-sessions plan 61\n") {
		t.Errorf("stdout = %q, want it to start with %q and hold bot-sessions plan 61", stdout, want)
	}
	q := loadQueue(t, e)
	if !slices.Equal(q.Issues, []int{40}) || q.Poller != nil {
		t.Errorf("queue = %+v, want issue 40 without a poller", q)
	}
	if *starts != 0 {
		t.Errorf("poller starts = %d, want 0", *starts)
	}
}

func TestQueueReviewsPassedPullRequest(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"--refresh", "--poll"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			e := newQueueEnv(t)
			setStages(t, e, map[int]gh.MergeTarget{
				61: openIssue,
				62: {State: "OPEN", OpenPRs: []int{30}},
				63: {State: "OPEN", OpenPRs: []int{31}},
			}, []gh.Issue{issue(61), issue(62), issue(63)}, 30, 31)
			addRecord(t, e, session.Session{Issue: 63, Mode: "review", Worktree: filepath.Join(t.TempDir(), "wt-63")})
			ran := recordCommands(t, e)
			setQueue(t, e, 61, 62, 63)
			var code int
			var stdout, stderr string
			if mode == "--poll" {
				code, stdout, stderr = runPoll(t, e, 1)
			} else {
				code, stdout, stderr = runQueueCode(e, mode)
			}
			if code != 0 || stderr != "" {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			want := []string{"plan 61 without asking", "review 62 without asking", "restart --mode review 63 without asking"}
			if !slices.Equal(*ran, want) {
				t.Errorf("commands = %q, want %q", *ran, want)
			}
			for _, want := range []string{"bot-sessions review 62\n", "bot-sessions restart --mode review 63\n"} {
				if !strings.Contains(stdout, want) {
					t.Errorf("stdout = %q, want it to hold %q", stdout, want)
				}
			}
			if strings.Contains(stdout, "merge") {
				t.Errorf("stdout = %q, want it without a merge", stdout)
			}
		})
	}
}

func TestApprovedQueueRefreshRunsReadyIssues(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	ran := recordCommands(t, e)
	if err := e.updateQueue(func(q *queueState) { q.Issues = []int{40, 61} }); err != nil {
		t.Fatal(err)
	}
	e.approved = &approval.Action{Dir: e.dir, Args: []string{"queue", "--refresh"}}
	code, _, stderr := runQueueCode(e, "--refresh")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := []string{"plan 61 without asking"}; !slices.Equal(*ran, want) {
		t.Errorf("commands = %q, want %q", *ran, want)
	}
	e.approved = &approval.Action{Dir: e.dir, Args: []string{"queue", "40"}}
	if code, _, stderr := runQueueCode(e, "--refresh"); code == 0 || !strings.Contains(stderr, broker.ErrChanged.Error()) {
		t.Errorf("unapproved refresh: exit code = %d, stderr %q, want %v", code, stderr, broker.ErrChanged)
	}
}

func TestApprovedQueueAddsIssues(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	e.fetchNumbers = func(*env, string, string, []int) (map[int][]int, error) { return map[int][]int{50: {52}}, nil }
	approve := func(args ...string) {
		t.Helper()
		args = append([]string{"queue"}, args...)
		targets, err := e.approvalTargets(e.dir, args)
		if err != nil {
			t.Fatal(err)
		}
		e.approved = &approval.Action{Dir: e.dir, Args: args, Targets: targets}
	}
	approve("61", "50")
	if code, _, stderr := runQueueCode(e, "61", "50"); code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := loadQueue(t, e).Issues, []int{52, 61}; !slices.Equal(got, want) {
		t.Errorf("queue = %v, want %v", got, want)
	}
	approve("50")
	e.fetchNumbers = func(*env, string, string, []int) (map[int][]int, error) { return map[int][]int{50: {53}}, nil }
	if code, _, stderr := runQueueCode(e, "50"); code != 1 || !strings.Contains(stderr, broker.ErrChanged.Error()) {
		t.Errorf("changed: exit code = %d, stderr %q, want %v", code, stderr, broker.ErrChanged)
	}
	if got := loadQueue(t, e).Issues; slices.Contains(got, 53) {
		t.Errorf("queue = %v, want it without #53", got)
	}
}

func TestApprovedQueueAll(t *testing.T) {
	t.Parallel()
	args := []string{"queue", "--all", "--yes"}
	e := newQueueEnv(t)
	targets, err := e.approvalTargets(e.dir, args)
	if err != nil {
		t.Fatal(err)
	}
	e.approved = &approval.Action{Dir: e.dir, Args: args, Targets: targets}
	code, stdout, stderr := runQueueCode(e, args[1:]...)
	if code != 0 || !strings.Contains(stdout, "#40 is blocked by #38\n#41 has open sub-issues: #42\n") {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if got, want := queuedIssues(t, e), []int{40, 41, 52}; !slices.Equal(got, want) {
		t.Errorf("queue = %v, want %v", got, want)
	}
	e = newQueueEnv(t)
	targets.Issues = []int{40}
	e.approved = &approval.Action{Dir: e.dir, Args: args, Targets: targets}
	if code, _, stderr := runQueueCode(e, args[1:]...); code != 1 || !strings.Contains(stderr, broker.ErrChanged.Error()) {
		t.Errorf("changed: exit code = %d, stderr %q, want %v", code, stderr, broker.ErrChanged)
	}
	if got := queuedIssues(t, e); len(got) != 0 {
		t.Errorf("changed: queue = %v, want it empty", got)
	}
}

func TestQueueRefreshLeavesPollerAsItIs(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	ran := recordCommands(t, e)
	setQueue(t, e, 40, 61)
	at := time.Now().Add(-time.Minute)
	before := pollerState{PID: os.Getpid(), Started: at, Checked: at}
	setPoller(t, e, &before)
	if code, _, stderr := runQueueCode(e, "--refresh"); code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	got := loadQueue(t, e).Poller
	if got == nil || got.PID != before.PID || !got.Started.Equal(before.Started) || !got.Checked.Equal(before.Checked) {
		t.Errorf("poller = %+v, want %+v", got, before)
	}
	if code, _, stderr := runPoll(t, e, 1); code != 0 || stderr != "" {
		t.Fatalf("poll exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := []string{"plan 61 without asking"}; !slices.Equal(*ran, want) {
		t.Errorf("commands = %q, want %q", *ran, want)
	}
	if got, want := queuedIssues(t, e), []int{40}; !slices.Equal(got, want) {
		t.Errorf("queue = %v, want %v", got, want)
	}
}

func TestQueueRefreshEmptyQueue(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	starts := fakePoller(e)
	code, stdout, stderr := runQueueCode(e, "--refresh")
	if want := "the queue is empty\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if *starts != 0 {
		t.Errorf("poller starts = %d, want 0", *starts)
	}
}

func TestQueueRefreshKeepsIssuesAfterGitHubError(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	ran := recordCommands(t, e)
	e.fetchMergeTargets = func(*env, string, string, []int) (map[int]gh.MergeTarget, error) {
		return nil, errors.New("GitHub is down")
	}
	setQueue(t, e, 40, 61)
	code, _, stderr := runQueueCode(e, "--refresh")
	if want := "bot-sessions queue: GitHub is down\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if got, want := queuedIssues(t, e), []int{40, 61}; !slices.Equal(got, want) || len(*ran) != 0 {
		t.Errorf("queue = %v, commands = %q, want %v and none", got, *ran, want)
	}
}

func TestQueueRefreshTakesOffNumbersThatArentIssues(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	ran := recordCommands(t, e)
	setQueue(t, e, 40, 99)
	code, stdout, stderr := runQueueCode(e, "--refresh")
	if _, ok := loadQueue(t, e).Agents[99]; ok {
		t.Error("missing issue kept its agent")
	}
	if want := "bot-sessions queue: #99 isn't an issue in o/r; took it off the queue\n"; code != 0 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 0 and %q", code, stderr, want)
	}
	if want := "#40 is blocked by #38\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if got, want := queuedIssues(t, e), []int{40}; !slices.Equal(got, want) || len(*ran) != 0 {
		t.Errorf("queue = %v, commands = %q, want %v and none", got, *ran, want)
	}
}

func TestQueueAgentsAfterRestart(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	draft := session.New(e.dir, 1, "draft")
	draft.Agent = "codex"
	addRecord(t, e, withState(*draft, recordState{ready: true, filedIssues: []int{61}}))
	e.rangeIssues = func(*env, int, int) ([]int, error) { return []int{40, 41}, nil }
	for _, args := range [][]string{{"--all", "--yes", "--agent", "codex"}, {"40:41"}, {"41", "--agent", "claude"}, {"--remove", "52"}, {"61"}} {
		if code, _, stderr := runQueueCode(e, args...); code != 0 {
			t.Fatalf("%q: %s", args, stderr)
		}
	}
	if q := loadQueue(t, e); len(q.Agents) != 2 || q.Agents[40] != "codex" || q.Agents[41] != "claude" {
		t.Fatalf("queue = %+v", q)
	}
	if err := e.dropRecord(draft.Worktree); err != nil {
		t.Fatal(err)
	}
	fresh := testEnv(t, e.dir)
	tabs := fakeStart(t, fresh, "windows")
	setStages(t, fresh, map[int]gh.MergeTarget{40: openIssue, 41: openIssue, 61: openIssue}, []gh.Issue{issue(40), issue(41), issue(61)})
	setPoller(t, fresh, nil)
	if code, _, stderr := runPoll(t, fresh, 1); code != 0 || len(*tabs) != 3 {
		t.Fatalf("tabs %q, stderr %q", *tabs, stderr)
	}
	if !slices.Contains((*tabs)[0], "codex") || !slices.Contains((*tabs)[1], "claude") || !slices.Contains((*tabs)[2], "claude") {
		t.Errorf("tabs = %q", *tabs)
	}
	if q := loadQueue(t, fresh); len(q.Issues)+len(q.Agents) != 0 {
		t.Errorf("queue = %+v", q)
	}
}

func TestQueuedAgentsOnContinue(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	tabs := fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue, 16: openIssue}, []gh.Issue{issue(14), issue(16)})
	if err := e.updateQueue(func(q *queueState) {
		q.Issues = []int{14, 16}
		q.Agents = map[int]string{14: "claude", 16: "codex"}
	}); err != nil {
		t.Fatal(err)
	}
	if code, out, stderr := runNextCode(e, "16", "--dry-run"); code != 0 || out != "bot-sessions plan 16 --agent codex\n" {
		t.Fatalf("preview %q, stderr %q", out, stderr)
	}
	next := []string{"14", "16", "--agent", "claude", "--agent-args", "--model opus"}
	addRecord(t, e, withState(*session.New(e.dir, 1, "draft"), recordState{ready: true, next: next, filedIssues: []int{14, 16}}))
	if code, out, stderr := runNextCode(e, "16", "--dry-run"); code != 0 || out != "bot-sessions 14 16\n  #14 --agent claude --agent-args \"--model opus\"\n  #16 --agent codex\n" {
		t.Fatalf("preview %q, stderr %q", out, stderr)
	}
	if code, _, stderr := runQueueCode(e, "--refresh"); code != 0 || len(*tabs) != 2 || !slices.Contains((*tabs)[0], "claude") || !slices.Contains((*tabs)[1], "codex") {
		t.Fatalf("tabs %q, stderr %q", *tabs, stderr)
	}
	if !slices.Contains((*tabs)[0], "opus") || slices.Contains((*tabs)[1], "opus") {
		t.Fatalf("tabs %q", *tabs)
	}
}

func TestQueueKeepsUnsupportedAgent(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	setQueue(t, e, 61)
	if err := e.updateQueue(func(q *queueState) { q.Agents[61] = "other" }); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runQueueCode(e, "--refresh"); code == 0 || !strings.Contains(stderr, "#61: unknown agent \"other\"") || !slices.Equal(queuedIssues(t, e), []int{61}) {
		t.Fatalf("queue %v, stderr %q", queuedIssues(t, e), stderr)
	}
}
