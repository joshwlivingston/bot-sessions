package main

import (
	"bytes"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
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

func queuedIssues(t *testing.T, e *env) []int {
	t.Helper()
	q, err := e.loadQueue()
	if err != nil {
		t.Fatal(err)
	}
	return q.Issues
}

// newQueueEnv is an env in an adopted repository where every tool is
// installed, and GitHub reports #40 as blocked by #38, #41 with the open
// sub-issue #42, #52 as blocked by #40 with the open sub-issue #53, #60 as
// closed and #61 as open without blockers.
func newQueueEnv(t *testing.T) *env {
	t.Helper()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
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

func TestQueueAddsRangeAndPullRequest(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	e.rangeIssues = func(_ *env, first, last int) ([]int, error) { return []int{40, 41}, nil }
	e.fetchNumbers = func(*env, string, string, []int) (map[int][]int, error) { return map[int][]int{50: {52}}, nil }
	code, stdout, stderr := runQueueCode(e, "40:41", "50")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "PR #50 closes #52\n#40 is blocked by #38\n#41 has open sub-issues: #42\n#52 is blocked by #40 and has open sub-issues: #53\n"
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
	if want := "#40 is blocked by #38\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if got, want := queuedIssues(t, e), []int{40}; !slices.Equal(got, want) {
		t.Errorf("queue = %v, want %v", got, want)
	}
}

func TestQueueList(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	code, stdout, stderr := runQueueCode(e)
	if want := "the queue is empty\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	setQueue(t, e, 61, 40, 52, 60)
	code, stdout, stderr = runQueueCode(e)
	want := "#40 is blocked by #38\n#52 is blocked by #40 and has open sub-issues: #53\n#60 is closed\n#61 has no open blockers or sub-issues\n"
	if code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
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
		{"yes", "y\n", []string{"--all"}, list + "Queue 2 issues? [y/N] ", []int{40, 41}},
		{"--yes", "", []string{"--all", "--yes"}, list, []int{40, 41}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newQueueEnv(t)
			// #52 has a recorded session, and continue --all doesn't skip it.
			addRecord(t, e, sessionRecord{Issue: 52, Mode: "plan", Worktree: filepath.Join(e.dir, "wt-52")})
			setStdin(e, tt.input)
			code, stdout, stderr := runQueueCode(e, tt.args...)
			if code != 0 || stdout != tt.want || stderr != "" {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, tt.want)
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
	if code, stdout, stderr := runQueueCode(e); code != 0 || stdout != "the queue is empty\n" || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and an empty queue", code, stdout, stderr)
	}
}
