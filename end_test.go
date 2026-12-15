package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

func runEndCode(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"end"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestEnd(t *testing.T) {
	newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runPlanCode("12", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	ended, _ := startHelper(t, "sleep")
	kept, _ := startHelper(t, "sleep")
	setWrapper(t, worktreeOf(t, 14), ended, time.Now())
	setWrapper(t, worktreeOf(t, 12), kept, time.Now())

	code, stdout, stderr := runEndCode(t, "14", "16", "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "closing the plan session for #14\nremoved " + worktreeOf(t, 14) + "\n#16 has no recorded session\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if runner.Alive(ended, time.Time{}) {
		t.Error("the session for 14 still runs")
	}
	if !runner.Alive(kept, time.Time{}) {
		t.Error("the session for 12 ended")
	}
	if _, err := os.Stat(worktreeOf(t, 12)); err != nil {
		t.Errorf("the worktree for 12 is gone: %v", err)
	}
	if records, err := loadSessions(); err != nil || len(records) != 1 || records[0].Issue != 12 {
		t.Errorf("records = %+v, %v, want only issue 12", records, err)
	}
}

func TestEndHandsOffInsideReviewSession(t *testing.T) {
	newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runPlanCode("12", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	wrapper, _ := startHelper(t, "sleep")
	setWrapper(t, wt, wrapper, time.Now())
	if _, err := updateRecord(wt, func(r *sessionRecord) { r.Mode = "review" }); err != nil {
		t.Fatal(err)
	}
	mustGit(t, wt, "checkout", "-q", "-b", "feat/x")
	readyReviews(t, wt)
	t.Setenv(worktreeEnv, wt)
	code, stdout, stderr := runEndCode(t, "12", "14")
	if want := "the review session for #14 closes after this turn when it is ready, and then bot-sessions end 12 14 runs in its tab\n"; code != 0 || stdout != want || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and none", code, stdout, stderr, want)
	}
	if !runner.Alive(wrapper, time.Time{}) {
		t.Error("the review session was ended")
	}
	for _, n := range []int{12, 14} {
		if _, err := os.Stat(worktreeOf(t, n)); err != nil {
			t.Errorf("the worktree for %d is gone: %v", n, err)
		}
	}
	records, err := loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if got := recordedIssues(t); !slices.Equal(got, []int{12, 14}) {
		t.Errorf("recorded issues = %v, want 12 and 14", got)
	}
	if i := slices.IndexFunc(records, func(r sessionRecord) bool { return r.Issue == 14 }); i < 0 || !slices.Equal(records[i].Next, []string{"end", "12", "14"}) {
		t.Errorf("records = %+v, want #14's session with end 12 14 as its next command", records)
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

func endInsideReviewSession(t *testing.T, ready bool, next []string, reason string) {
	t.Helper()
	newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runPlanCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	wrapper, _ := startHelper(t, "sleep")
	setWrapper(t, wt, wrapper, time.Now())
	if _, err := updateRecord(wt, func(r *sessionRecord) { r.Mode, r.Next = "review", next }); err != nil {
		t.Fatal(err)
	}
	mustGit(t, wt, "checkout", "-q", "-b", "feat/x")
	if ready {
		readyReviews(t, wt)
	}
	t.Setenv(worktreeEnv, wt)
	code, stdout, stderr := runEndCode(t, "14")
	if want := "bot-sessions end: the review session for #14 runs this command and " + reason + ", so it stays open\n"; code != 1 || stdout != "" || stderr != want {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 1, none and %q", code, stdout, stderr, want)
	}
	if !runner.Alive(wrapper, time.Time{}) {
		t.Error("the review session was ended")
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("the worktree is gone: %v", err)
	}
	records, err := loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || !slices.Equal(records[0].Next, next) {
		t.Errorf("records = %+v, want the review session with next command %q", records, next)
	}
}

// startPlans starts plan sessions for 12, 14 and 16, with a running wrapper
// for each.
func startPlans(t *testing.T) map[int]int {
	t.Helper()
	newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runPlanCode("12", "14", "16"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	pids := map[int]int{}
	for _, n := range []int{12, 14, 16} {
		pids[n], _ = startHelper(t, "sleep")
		setWrapper(t, worktreeOf(t, n), pids[n], time.Now())
	}
	return pids
}

func recordedIssues(t *testing.T) []int {
	t.Helper()
	records, err := loadSessions()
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
	startPlans(t)
	calls := setPRs(t, map[int][]int{20: {14, 15}, 21: {}}, nil)
	code, stdout, stderr := runEndCode(t, "16", "20", "21", "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "PR #20 closes #14, #15\nPR #21 closes no issue in this repository\n" +
		"closing the plan session for #16\nremoved " + worktreeOf(t, 16) + "\n" +
		"closing the plan session for #14\nremoved " + worktreeOf(t, 14) + "\n" +
		"#15 has no recorded session\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if want := [][]int{{20, 21}}; !slices.EqualFunc(*calls, want, slices.Equal) {
		t.Errorf("lookups = %v, want %v", *calls, want)
	}
	if got := recordedIssues(t); !slices.Equal(got, []int{12}) {
		t.Errorf("recorded issues = %v, want [12]", got)
	}
}

func TestEndSkipsLookupForRecordedIssues(t *testing.T) {
	startPlans(t)
	calls := setPRs(t, nil, errors.New("unexpected lookup"))
	if code, _, stderr := runEndCode(t, "14", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if len(*calls) != 0 {
		t.Errorf("lookups = %v, want none", *calls)
	}
	if got := recordedIssues(t); !slices.Equal(got, []int{12, 16}) {
		t.Errorf("recorded issues = %v, want [12 16]", got)
	}
}

func TestEndLookupFails(t *testing.T) {
	startPlans(t)
	setPRs(t, nil, errors.New("gh api graphql: exit status 1: Bad credentials"))
	code, stdout, stderr := runEndCode(t, "20", "14")
	if want := "bot-sessions end: gh api graphql: exit status 1: Bad credentials\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if want := "closing the plan session for #14\nremoved " + worktreeOf(t, 14) + "\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if got := recordedIssues(t); !slices.Equal(got, []int{12, 16}) {
		t.Errorf("recorded issues = %v, want [12 16]", got)
	}
}

func TestEndRejectsArguments(t *testing.T) {
	for args, want := range map[string]string{
		"":        "bot-sessions end: name at least one issue or pull request number\n" + endUsage + "\n",
		"abc":     "bot-sessions end: \"abc\" is not an issue or pull request number\n",
		"400:395": "bot-sessions end: \"400:395\" is a range whose FIRST is greater than its LAST\n" + endUsage + "\n",
		"395:":    "bot-sessions end: \"395:\" is not a range FIRST:LAST of two positive issue numbers\n" + endUsage + "\n",
	} {
		var argv []string
		if args != "" {
			argv = []string{args}
		}
		if code, _, stderr := runEndCode(t, argv...); code != 2 || stderr != want {
			t.Errorf("end %q: exit code = %d, stderr = %q, want 2 and %q", args, code, stderr, want)
		}
	}
}

func TestEndFinishesUnregisteredWorktree(t *testing.T) {
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runPlanCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	unregister(t, dir, wt)
	writeFile(t, filepath.Join(dir, "notes.txt"), "draft\n")
	setStdin(t, "")

	code, stdout, stderr := runEndCode(t, "14")
	if want := "closing the plan session for #14\nremoved " + wt + "\n"; code != 0 || stdout != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("the folder still exists: %v", err)
	}
	if got := recordedIssues(t); len(got) != 0 {
		t.Errorf("recorded issues = %v, want none", got)
	}
}

func TestEndEndsSessionInUnregisteredWorktree(t *testing.T) {
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runPlanCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	unregister(t, dir, wt)
	wrapper, _ := startHelper(t, "sleep")
	setWrapper(t, wt, wrapper, time.Now())

	if code, _, stderr := runEndCode(t, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if runner.Alive(wrapper, time.Time{}) {
		t.Error("the session still runs")
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("the folder still exists: %v", err)
	}
	if got := recordedIssues(t); len(got) != 0 {
		t.Errorf("recorded issues = %v, want none", got)
	}
}

func TestEndKeepsWorktreeThatAnotherProgramUses(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("git removes a worktree that a process works in outside Windows")
	}
	newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runPlanCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	wrapper, _ := startHelper(t, "sleep")
	setWrapper(t, wt, wrapper, time.Now())
	holder, releaseHolder := runIn(t, wt)

	code, _, stderr := runEndCode(t, "14")
	if want := "bot-sessions end: " + otherProgramError(wt, holder); code != 1 || stderr != want {
		t.Errorf("held: exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if !runner.Alive(wrapper, time.Time{}) {
		t.Error("held: the session was ended")
	}
	if _, err := os.Stat(filepath.Join(wt, ".git")); err != nil {
		t.Errorf("held: the worktree is gone: %v", err)
	}
	if records, err := loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != 0 {
		t.Errorf("held: records = %+v, %v, want one record that isn't closing", records, err)
	}

	releaseHolder()
	if code, _, stderr := runEndCode(t, "14"); code != 0 {
		t.Fatalf("released: exit code = %d, stderr:\n%s", code, stderr)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("released: worktree still exists: %v", err)
	}
}

func TestEndKeepsUnlistedFolderWithGitEntry(t *testing.T) {
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runPlanCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	unregister(t, dir, wt)
	writeFile(t, filepath.Join(wt, ".git"), "gitdir: elsewhere\n")

	code, _, stderr := runEndCode(t, "14")
	if want := "bot-sessions end: " + wt + " has a .git entry, but git doesn't list it as a worktree; check it, then remove it by hand\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if _, err := os.Stat(filepath.Join(wt, ".git")); err != nil {
		t.Errorf("the folder is gone: %v", err)
	}
	if records, err := loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != 0 {
		t.Errorf("records = %+v, %v, want one record that isn't closing", records, err)
	}
}
