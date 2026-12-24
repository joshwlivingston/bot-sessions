package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func runEndCode(t *testing.T, e *env, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"end"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestEnd(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "12", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	ended := startSleeper(t)
	kept := startSleeper(t)
	setWrapper(t, e, worktreeOf(t, e, 14), ended.pid, ended.started)
	setWrapper(t, e, worktreeOf(t, e, 12), kept.pid, kept.started)

	setRangeIssues(t, e, 12, 14)
	code, stdout, stderr := runEndCode(t, e, "13:14", "16", "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "closing the plan session for #14\nremoved " + worktreeOf(t, e, 14) + "\n#16 has no recorded session\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if ended.running() {
		t.Error("the session for 14 still runs")
	}
	if !kept.running() {
		t.Error("the session for 12 ended")
	}
	if _, err := os.Stat(worktreeOf(t, e, 12)); err != nil {
		t.Errorf("the worktree for 12 is gone: %v", err)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].Issue != 12 {
		t.Errorf("records = %+v, %v, want only issue 12", records, err)
	}
}

func TestEndHandsOffInsideReviewSession(t *testing.T) {
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "12", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	wrapper := startSleeper(t)
	setWrapper(t, e, wt, wrapper.pid, wrapper.started)
	if _, err := e.updateRecord(wt, func(r *session.Session) { r.Mode = "review" }); err != nil {
		t.Fatal(err)
	}
	mustGit(t, wt, "checkout", "-q", "-b", "feat/x")
	readyReviews(t, e, wt)
	t.Setenv(worktreeEnv, wt)
	code, stdout, stderr := runEndCode(t, e, "12", "14")
	if want := "the review session for #14 closes after this turn when it is ready, and then bot-sessions end 12 14 runs in its tab\n"; code != 0 || stdout != want || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and none", code, stdout, stderr, want)
	}
	if !wrapper.running() {
		t.Error("the review session was ended")
	}
	for _, n := range []int{12, 14} {
		if _, err := os.Stat(worktreeOf(t, e, n)); err != nil {
			t.Errorf("the worktree for %d is gone: %v", n, err)
		}
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if got := recordedIssues(t, e); !slices.Equal(got, []int{12, 14}) {
		t.Errorf("recorded issues = %v, want 12 and 14", got)
	}
	if i := slices.IndexFunc(records, func(r session.Session) bool { return r.Issue == 14 }); i < 0 || !slices.Equal(records[i].Next(), []string{"end", "12", "14"}) {
		t.Errorf("records = %+v, want #14's session with end 12 14 as its next command", records)
	}
}

func TestEndHandsOffInsideBuildSessionOfClosedIssue(t *testing.T) {
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	wrapper := startSleeper(t)
	setWrapper(t, e, wt, wrapper.pid, wrapper.started)
	if _, err := e.updateRecord(wt, func(r *session.Session) { r.Mode = "build" }); err != nil {
		t.Fatal(err)
	}
	setIssueStates(t, e, map[int]string{14: "CLOSED"})
	t.Setenv(worktreeEnv, wt)
	code, stdout, stderr := runEndCode(t, e, "14")
	if want := "the build session for #14 closes after this turn when it is ready, and then bot-sessions end 14 runs in its tab\n"; code != 0 || stdout != want || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and none", code, stdout, stderr, want)
	}
	if !wrapper.running() {
		t.Error("the build session was ended")
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || !slices.Equal(records[0].Next(), []string{"end", "14"}) {
		t.Errorf("records = %+v, want the build session with end 14 as its next command", records)
	}
}

func TestEndInsideReadySessionClosesOtherSessions(t *testing.T) {
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "12", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	other, wt := worktreeOf(t, e, 12), worktreeOf(t, e, 14)
	ended := startSleeper(t)
	kept := startSleeper(t)
	setWrapper(t, e, other, ended.pid, ended.started)
	setWrapper(t, e, wt, kept.pid, kept.started)
	if _, err := e.updateRecord(wt, func(r *session.Session) { r.Mode = "build" }); err != nil {
		t.Fatal(err)
	}
	setIssueStates(t, e, map[int]string{12: "OPEN", 14: "CLOSED"})
	t.Setenv(worktreeEnv, wt)
	code, stdout, stderr := runEndCode(t, e, "12")
	if want := "closing the plan session for #12\nremoved " + other + "\n"; code != 0 || stdout != want || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and none", code, stdout, stderr, want)
	}
	if ended.running() {
		t.Error("the plan session for #12 still runs")
	}
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Errorf("the worktree for #12 remains: %v", err)
	}
	if !kept.running() {
		t.Error("the build session for #14 was ended")
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Issue != 14 || len(records[0].Next()) != 0 {
		t.Errorf("records = %+v, want only #14's build session without a next command", records)
	}
}

func TestEndInsideReviewSessionRefuses(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ready bool
		next  []string
		want  string
	}{
		{"step unfinished", false, nil, "its step isn't done"},
		{"next command recorded", true, []string{"plan", "50"}, "already hands off to bot-sessions plan 50"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endInsideReviewSession(t, tc.ready, tc.next, tc.want)
		})
	}
}

func endInsideReviewSession(t *testing.T, ready bool, next []string, reason string) *env {
	t.Helper()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	wrapper := startSleeper(t)
	setWrapper(t, e, wt, wrapper.pid, wrapper.started)
	if _, err := e.updateRecord(wt, func(r *session.Session) {
		r.Mode = "review"
		r.RecordNext(next)
	}); err != nil {
		t.Fatal(err)
	}
	mustGit(t, wt, "checkout", "-q", "-b", "feat/x")
	if ready {
		readyReviews(t, e, wt)
	}
	t.Setenv(worktreeEnv, wt)
	code, stdout, stderr := runEndCode(t, e, "14")
	if want := "bot-sessions end: the review session for #14 runs this command and " + reason + ", so it stays open\n"; code != 1 || stdout != "" || stderr != want {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 1, none and %q", code, stdout, stderr, want)
	}
	if !wrapper.running() {
		t.Error("the review session was ended")
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("the worktree is gone: %v", err)
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || !slices.Equal(records[0].Next(), next) {
		t.Errorf("records = %+v, want the review session with next command %q", records, next)
	}
	return e
}

// startPlans starts plan sessions for 12, 14 and 16, with a running wrapper
// for each.
func startPlans(t *testing.T) (*env, map[int]sleeper) {
	t.Helper()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "12", "14", "16"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	pids := map[int]sleeper{}
	for _, n := range []int{12, 14, 16} {
		pids[n] = startSleeper(t)
		setWrapper(t, e, worktreeOf(t, e, n), pids[n].pid, pids[n].started)
	}
	return e, pids
}

func recordedIssues(t *testing.T, e *env) []int {
	t.Helper()
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	var issues []int
	for _, r := range records {
		issues = append(issues, r.Issue)
	}
	return issues
}

func TestEndByPullRequest(t *testing.T) {
	t.Parallel()
	e, _ := startPlans(t)
	calls := setPRs(t, e, map[int][]int{20: {14, 15}, 21: {}}, nil)
	code, stdout, stderr := runEndCode(t, e, "16", "20", "21", "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "PR #20 closes #14, #15\nPR #21 closes no issue in this repository\n" +
		"closing the plan session for #16\nremoved " + worktreeOf(t, e, 16) + "\n" +
		"closing the plan session for #14\nremoved " + worktreeOf(t, e, 14) + "\n" +
		"#15 has no recorded session\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if want := [][]int{{20, 21}}; !slices.EqualFunc(*calls, want, slices.Equal) {
		t.Errorf("lookups = %v, want %v", *calls, want)
	}
	if got := recordedIssues(t, e); !slices.Equal(got, []int{12}) {
		t.Errorf("recorded issues = %v, want [12]", got)
	}
}

func TestEndByWorktreeIssue(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	setPRs(t, e, nil, nil)
	wt := branchWorktree(t, e, dir, 75, "feat/x")
	wrapper := startSleeper(t)
	addRecord(t, e, session.Session{Issue: 14, Mode: "review", WrapperPID: wrapper.pid, Worktree: wt, Started: wrapper.started})

	code, stdout, stderr := runEndCode(t, e, "76")
	if code != 0 || stdout != "#76 has no recorded session\n" {
		t.Fatalf("end 76: exit code = %d, stdout = %q, stderr = %q, want 0 and #76 without a session", code, stdout, stderr)
	}
	if !wrapper.running() {
		t.Fatal("end 76 ended the review session for #14")
	}

	code, stdout, stderr = runEndCode(t, e, "75")
	if want := "closing the review session for #14\nremoved " + wt + "\n"; code != 0 || stdout != want {
		t.Fatalf("end 75: exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if wrapper.running() {
		t.Error("the review session for #14 still runs")
	}
	if _, err := os.Stat(wt); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the worktree for #75 stays: %v", err)
	}
	if got := recordedIssues(t, e); len(got) != 0 {
		t.Errorf("recorded issues = %v, want none", got)
	}
}

func TestEndSkipsLookupForRecordedIssues(t *testing.T) {
	t.Parallel()
	e, _ := startPlans(t)
	calls := setPRs(t, e, nil, errors.New("unexpected lookup"))
	if code, _, stderr := runEndCode(t, e, "14", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if len(*calls) != 0 {
		t.Errorf("lookups = %v, want none", *calls)
	}
	if got := recordedIssues(t, e); !slices.Equal(got, []int{12, 16}) {
		t.Errorf("recorded issues = %v, want [12 16]", got)
	}
}

func TestEndLookupFails(t *testing.T) {
	t.Parallel()
	e, _ := startPlans(t)
	setPRs(t, e, nil, errors.New("gh api graphql: exit status 1: Bad credentials"))
	code, stdout, stderr := runEndCode(t, e, "20", "14")
	if want := "bot-sessions end: gh api graphql: exit status 1: Bad credentials\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if want := "closing the plan session for #14\nremoved " + worktreeOf(t, e, 14) + "\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if got := recordedIssues(t, e); !slices.Equal(got, []int{12, 16}) {
		t.Errorf("recorded issues = %v, want [12 16]", got)
	}
}

func TestEndRejectsArguments(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for args, want := range map[string]string{
		"395:": "bot-sessions end: \"395:\" is not a range FIRST:LAST of two positive issue numbers\n" + endUsage + "\n",
	} {
		var argv []string
		if args != "" {
			argv = []string{args}
		}
		if code, _, stderr := runEndCode(t, e, argv...); code != 2 || stderr != want {
			t.Errorf("end %q: exit code = %d, stderr = %q, want 2 and %q", args, code, stderr, want)
		}
	}
}

func TestEndFinishesUnregisteredWorktree(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	unregister(t, dir, wt)
	writeFile(t, filepath.Join(dir, "notes.txt"), "draft\n")
	setStdin(e, "")

	code, stdout, stderr := runEndCode(t, e, "14")
	if want := "closing the plan session for #14\nremoved " + wt + "\n"; code != 0 || stdout != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("the folder still exists: %v", err)
	}
	if got := recordedIssues(t, e); len(got) != 0 {
		t.Errorf("recorded issues = %v, want none", got)
	}
}

func TestEndEndsSessionInUnregisteredWorktree(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	unregister(t, dir, wt)
	wrapper := startSleeper(t)
	setWrapper(t, e, wt, wrapper.pid, wrapper.started)

	if code, _, stderr := runEndCode(t, e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if wrapper.running() {
		t.Error("the session still runs")
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("the folder still exists: %v", err)
	}
	if got := recordedIssues(t, e); len(got) != 0 {
		t.Errorf("recorded issues = %v, want none", got)
	}
}

func TestEndKeepsWorktreeThatAnotherProgramUses(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("git removes a worktree that a process works in outside Windows")
	}
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	wrapper := startSleeper(t)
	setWrapper(t, e, wt, wrapper.pid, wrapper.started)
	holder, releaseHolder := runIn(t, wt)

	code, _, stderr := runEndCode(t, e, "14")
	if want := "bot-sessions end: " + otherProgramError(wt, holder); code != 1 || stderr != want {
		t.Errorf("held: exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if !wrapper.running() {
		t.Error("held: the session was ended")
	}
	if _, err := os.Stat(filepath.Join(wt, ".git")); err != nil {
		t.Errorf("held: the worktree is gone: %v", err)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != 0 {
		t.Errorf("held: records = %+v, %v, want one record that isn't closing", records, err)
	}

	releaseHolder()
	if code, _, stderr := runEndCode(t, e, "14"); code != 0 {
		t.Fatalf("released: exit code = %d, stderr:\n%s", code, stderr)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("released: worktree still exists: %v", err)
	}
}

func TestEndKeepsUnlistedFolderWithGitEntry(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	unregister(t, dir, wt)
	writeFile(t, filepath.Join(wt, ".git"), "gitdir: elsewhere\n")

	code, _, stderr := runEndCode(t, e, "14")
	if want := "bot-sessions end: " + wt + " has a .git entry, but git doesn't list it as a worktree; check it, then remove it by hand\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if _, err := os.Stat(filepath.Join(wt, ".git")); err != nil {
		t.Errorf("the folder is gone: %v", err)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != 0 {
		t.Errorf("records = %+v, %v, want one record that isn't closing", records, err)
	}
}

func TestEndAll(t *testing.T) {
	t.Parallel()
	e, pids := startPlans(t)
	newer := filepath.Join(t.TempDir(), "issue-14")
	addRecord(t, e, session.Session{Issue: 14, Mode: "build", Worktree: newer, Started: time.Now().Add(time.Hour)})
	e.fetchIssueStates = func(_ *env, _, _ string, numbers []int) (map[int]string, error) {
		return map[int]string{12: "CLOSED", 14: "OPEN", 16: "OPEN"}, nil
	}
	code, stdout, stderr := runEndCode(t, e, "--all")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "closing the plan session for #12\nremoved " + worktreeOf(t, e, 12) + "\n" +
		"closing the plan session for #14\nremoved " + worktreeOf(t, e, 14) + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if !pids[16].running() {
		t.Error("the session for 16 ended")
	}
	if got := recordedIssues(t, e); !slices.Equal(got, []int{16, 14}) {
		t.Errorf("recorded issues = %v, want [16 14]", got)
	}
}

func TestEndCandidates(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	root := t.TempDir()
	now := time.Now()
	for _, r := range []session.Session{
		{Issue: 12, Mode: "plan", Worktree: filepath.Join(root, "issue-12"), Started: now},
		{Issue: 12, Mode: "review", Worktree: filepath.Join(root, "issue-12-review"), Started: now},
		{Issue: 14, Mode: "plan", Worktree: filepath.Join(root, "issue-14"), Started: now},
		{Issue: 14, Mode: "build", Worktree: filepath.Join(root, "issue-14-build"), Started: now.Add(time.Hour)},
		{Issue: 16, Mode: "plan", Worktree: filepath.Join(root, "issue-16"), Started: now},
		withState(session.Session{Mode: "draft", Worktree: filepath.Join(root, "draft-1")}, recordState{filed: true, filedIssues: []int{16, 20}}),
		withState(session.Session{Mode: "draft", Worktree: filepath.Join(root, "draft-2")}, recordState{filed: true, filedIssues: []int{16, 22}}),
		{Mode: "draft", Worktree: filepath.Join(root, "draft-3")},
		withState(session.Session{Mode: "draft", Worktree: filepath.Join(root, "draft-4")}, recordState{ready: true}),
	} {
		addRecord(t, e, r)
	}
	var asked []int
	e.fetchIssueStates = func(_ *env, _, _ string, numbers []int) (map[int]string, error) {
		asked = numbers
		return map[int]string{12: "CLOSED", 14: "OPEN", 16: "OPEN", 20: "CLOSED", 22: "OPEN"}, nil
	}
	got, err := e.endCandidates()
	want := []candidate{
		{issue: 12, text: "the issue is closed"},
		{issue: 14, worktree: filepath.Join(root, "issue-14"), text: "plan session in " + filepath.Join(root, "issue-14") + "; a later session runs in another worktree"},
		{label: "draft-1", text: "draft session; each filed issue has a session or is closed"},
		{label: "draft-4", text: "draft session that filed no issue"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("endCandidates = %+v, %v; want %+v", got, err, want)
	}
	if !slices.Equal(asked, []int{12, 14, 16, 20, 22}) {
		t.Errorf("states asked for %v, want [12 14 16 20 22]", asked)
	}
}

func TestEndDraftLabel(t *testing.T) {
	t.Parallel()
	e, pids := startPlans(t)
	root, err := e.startRoot()
	if err != nil {
		t.Fatal(err)
	}
	draft := filepath.Join(root, ".bot-sessions", "worktrees", "draft-1")
	mustGit(t, root, "worktree", "add", "-q", "--detach", draft)
	addRecord(t, e, session.Session{Mode: "draft", Worktree: draft, Started: time.Now()})
	code, stdout, stderr := runEndCode(t, e, "draft-1", "draft-9")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "closing the draft session for draft-1\nremoved " + draft + "\ndraft-9 has no recorded session\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if _, err := os.Stat(draft); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the draft worktree stays: %v", err)
	}
	if !pids[12].running() {
		t.Error("the session for 12 ended")
	}
	if got := recordedIssues(t, e); !slices.Equal(got, []int{12, 14, 16}) {
		t.Errorf("recorded issues = %v, want [12 14 16]", got)
	}
}

func TestEndRemovesTheWorktreeOfAnEndedSession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	setPRs(t, e, nil, nil)
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	// The session's multiplexer session ends without bot-sessions.
	if err := fakeRunnerOf(t, e).update(func([]runner.Info) []runner.Info { return nil }); err != nil {
		t.Fatal(err)
	}
	wt := worktreeOf(t, e, 14)
	commitAll(t, wt, "unpushed work")
	question := wt + " has 1 unpushed commit. Remove it anyway? [y/N] "
	setStdin(e, "n\n")
	code, stdout, stderr := runEndCode(t, e, "14")
	if want := "removing the worktree of #14's ended session\n" + question + "kept " + wt + ", which has 1 unpushed commit\n"; code != 0 || stdout != want {
		t.Errorf("end, answered no: exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("%s went after a no: %v", wt, err)
	}
	setStdin(e, "y\n")
	code, stdout, stderr = runEndCode(t, e, "14")
	if want := "removing the worktree of #14's ended session\n" + question + "removed " + wt + "\n"; code != 0 || stdout != want {
		t.Errorf("end, answered yes: exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("%s stays after a yes: %v", wt, err)
	}
}

// answerAfter runs before when the answer is first read, then reads answer.
type answerAfter struct {
	before func()
	answer io.Reader
}

func (a *answerAfter) Read(p []byte) (int, error) {
	if a.before != nil {
		a.before()
		a.before = nil
	}
	return a.answer.Read(p)
}

func TestEndKeepsAnEndedWorktreeThatANewSessionTook(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	setPRs(t, e, nil, nil)
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if err := fakeRunnerOf(t, e).update(func([]runner.Info) []runner.Info { return nil }); err != nil {
		t.Fatal(err)
	}
	wt := worktreeOf(t, e, 14)
	commitAll(t, wt, "unpushed work")
	// A new session opens in the worktree while end asks about its work.
	e.stdin = &answerAfter{before: func() {
		addRecord(t, e, session.Session{Issue: 14, Mode: "build", Worktree: wt, Started: time.Now()})
	}, answer: strings.NewReader("y\n")}
	code, stdout, stderr := runEndCode(t, e, "14")
	if want := "kept " + wt + ", which a new session now uses\n"; code != 0 || !strings.HasSuffix(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("%s went after a new session took it: %v", wt, err)
	}
}

func TestEndPutsBackAnEndedWorktreeThatFailsToGo(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	setPRs(t, e, nil, nil)
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if err := fakeRunnerOf(t, e).update(func([]runner.Info) []runner.Info { return nil }); err != nil {
		t.Fatal(err)
	}
	// git fails to remove the worktree, as it does on Windows when another
	// program holds one of its files.
	e.git.Command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		if i := slices.Index(args, "worktree"); i >= 0 && i+1 < len(args) && args[i+1] == "remove" {
			args = []string{"no-such-command"}
		}
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		return cmd
	}
	wt := worktreeOf(t, e, 14)
	code, _, stderr := runEndCode(t, e, "14")
	if code != 1 || !strings.Contains(stderr, "git worktree remove "+wt+removingSuffix) {
		t.Errorf("exit code = %d, stderr = %q, want 1 and the removal's error", code, stderr)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("%s is missing after the failed removal: %v", wt, err)
	}
	if _, err := os.Stat(wt + removingSuffix); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s stays: %v", wt+removingSuffix, err)
	}
	if ended := e.endedWorktrees(e.dir, nil); ended[14] != wt {
		t.Errorf("endedWorktrees = %v, want #14 in %s", ended, wt)
	}
}

func TestEndSavesTheBranchAndCommitOfTheConversation(t *testing.T) {
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	wrapper := startSleeper(t)
	setWrapper(t, e, wt, wrapper.pid, wrapper.started)
	mustGit(t, wt, "checkout", "-q", "-b", "feat/x")
	head := strings.TrimSpace(mustGit(t, wt, "rev-parse", "HEAD"))
	if err := e.updateConversations(func(c map[int]conversation) { c[14] = conversation{Mode: "plan", Worktree: wt, ID: "id-14"} }); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runEndCode(t, e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := map[int]conversation{14: {Mode: "plan", Worktree: wt, ID: "id-14", Branch: "feat/x", Commit: head}}
	if got, err := e.loadConversations(); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("conversations = %+v, %v, want %+v", got, err, want)
	}
}
