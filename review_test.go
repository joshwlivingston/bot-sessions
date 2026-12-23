package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// fakeReview fakes bot-sessions N's tools and GitHub. openPRs lists, by issue, the
// open pull requests that close it, and heads names each pull request's
// head branch in the repository me/r.
func fakeReview(t *testing.T, e *env, prs map[int][]int, openPRs map[int][]int, heads map[int]string) *[][]string {
	t.Helper()
	argvs := fakeStart(t, e, "windows")
	e.fetchNumbers = func(_ *env, _, _ string, numbers []int) (map[int][]int, error) {
		out := map[int][]int{}
		for _, n := range numbers {
			if closes, ok := prs[n]; ok {
				out[n] = closes
			}
		}
		return out, nil
	}
	e.fetchMergeTargets = func(_ *env, _, _ string, numbers []int) (map[int]gh.MergeTarget, error) {
		out := map[int]gh.MergeTarget{}
		for _, n := range numbers {
			out[n] = gh.MergeTarget{OpenPRs: openPRs[n]}
		}
		return out, nil
	}
	e.fetchPRHead = func(_ *env, _, _ string, pr int) (gh.Head, error) {
		return gh.Head{Branch: heads[pr], Repo: "me/r"}, nil
	}
	e.pushRepository = func(*env, string) (string, string, error) { return "origin", "Me/R", nil }
	return argvs
}

func runReviewCode(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"review"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// branchWorktree adds issue n's worktree on a new branch.
func branchWorktree(t *testing.T, e *env, dir string, n int, branch string) string {
	t.Helper()
	wt := worktreeOf(t, e, n)
	mustGit(t, dir, "worktree", "add", "-q", "-b", branch, wt)
	return wt
}

func assertReviewSession(t *testing.T, e *env, argvs [][]string, wt string, issue int) {
	t.Helper()
	if len(argvs) != 1 {
		t.Fatalf("commands = %q, want one tab", argvs)
	}
	argv := strings.Join(argvs[0], " ")
	want := "-d " + wt + " -- bot-sessions session --issue " + strconv.Itoa(issue) + " --mode review --"
	if !strings.Contains(argv, want) || !strings.HasSuffix(argv, "review "+strconv.Itoa(issue)) {
		t.Errorf("tab command = %q, want one with %q that ends with the prompt review %d", argv, want, issue)
	}
	records, err := e.loadSessions()
	if err != nil || len(records) != 1 || records[0].Mode != "review" || records[0].Issue != issue || !e.samePath(records[0].Worktree, wt) {
		t.Errorf("records = %+v, %v, want one review session for #%d in %s", records, err, issue, wt)
	}
}

func TestReviewOpensSessionOnIssueBranch(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	wt := branchWorktree(t, e, dir, 14, "feat/x")
	code, stdout, stderr := runReviewCode(e, "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "started " + filepath.Base(dir) + "/14 (review): review 14\nattach with: bot-sessions attach 14\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	assertReviewSession(t, e, *argvs, wt, 14)
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("the worktree is gone: %v", err)
	}
}

func TestReviewPullRequestClosingTwoIssues(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, map[int][]int{30: {14, 16}}, nil, map[int]string{30: "feat/x"})
	e.fetchMergeTargets = func(*env, string, string, []int) (map[int]gh.MergeTarget, error) {
		t.Error("review looked up the pull request of a pull request")
		return nil, nil
	}
	wt := branchWorktree(t, e, dir, 14, "feat/x")
	code, stdout, stderr := runReviewCode(e, "30")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !strings.HasPrefix(stdout, "PR #30 closes #14, #16\n") {
		t.Errorf("stdout = %q, want it to name both issues", stdout)
	}
	assertReviewSession(t, e, *argvs, wt, 14)
}

func TestReviewPullRequestAndAnIssueThatItCloses(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"14", "30"}, {"30", "14"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			dir := newStartRepo(t)
			e := testEnv(t, dir)
			argvs := fakeReview(t, e, map[int][]int{30: {14, 16}}, nil, map[int]string{30: "feat/x"})
			wt := branchWorktree(t, e, dir, 14, "feat/x")
			if code, _, stderr := runReviewCode(e, args...); code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			assertReviewSession(t, e, *argvs, wt, 14)
		})
	}
}

func TestReviewHandsOverBuildSession(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	wt := branchWorktree(t, e, dir, 14, "feat/x")
	wrapper := startSleeper(t)
	claude := startSleeper(t)
	addRecord(t, e, session.Session{Issue: 14, Mode: "build", WrapperPID: wrapper.pid, AgentPID: claude.pid, Worktree: wt, Started: claude.started})
	code, stdout, stderr := runReviewCode(e, "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !strings.HasPrefix(stdout, "ending the build session for #14 and keeping "+wt+"\n") {
		t.Errorf("stdout = %q, want the hand-over first", stdout)
	}
	if wrapper.running() || claude.running() {
		t.Error("the build session still runs")
	}
	assertReviewSession(t, e, *argvs, wt, 14)
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("the worktree is gone: %v", err)
	}
}

func TestReviewHandsOffInsideBuildSession(t *testing.T) {
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	wt := branchWorktree(t, e, dir, 14, "feat/x")
	wrapper := startSleeper(t)
	claude := startSleeper(t)
	addRecord(t, e, session.Session{Issue: 14, Mode: "build", WrapperPID: wrapper.pid, AgentPID: claude.pid, Worktree: wt, Started: claude.started})
	readyReviews(t, e, wt)
	t.Setenv(worktreeEnv, wt)
	code, stdout, stderr := runReviewCode(e, "14")
	if want := "the build session for #14 closes after this turn when it is ready, and then bot-sessions review 14 runs in its tab\n"; code != 0 || stdout != want || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and none", code, stdout, stderr, want)
	}
	if !wrapper.running() || !claude.running() {
		t.Error("the build session was ended")
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Mode != "build" || !slices.Equal(records[0].Next(), []string{"review", "14"}) {
		t.Fatalf("records = %+v, want the build session with review 14 as its next command", records)
	}

	// The wrapper runs the next command after the turn ends, outside the
	// session.
	os.Unsetenv(worktreeEnv)
	if _, err := e.updateRecord(wt, func(r *session.Session) { handOffTurn(r) }); err != nil {
		t.Fatal(err)
	}
	next, err := e.takeNext(wt)
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := e.run(next, &out, &errOut); code != 0 {
		t.Fatalf("%q: exit code = %d, stderr:\n%s", next, code, errOut.String())
	}
	assertReviewSession(t, e, *argvs, wt, 14)
}

func TestReviewHandOffKeepsAgentArgs(t *testing.T) {
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	wt := branchWorktree(t, e, dir, 14, "feat/x")
	wrapper := startSleeper(t)
	claude := startSleeper(t)
	addRecord(t, e, session.Session{Issue: 14, Mode: "build", WrapperPID: wrapper.pid, AgentPID: claude.pid, Worktree: wt, Started: claude.started})
	readyReviews(t, e, wt)
	t.Setenv(worktreeEnv, wt)
	code, stdout, stderr := runReviewCode(e, "14", "--agent-args", "--model opus")
	if want := `then bot-sessions review 14 --agent-args "--model opus" runs in its tab` + "\n"; code != 0 || !strings.HasSuffix(stdout, want) || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0 and stdout ending in %q", code, stdout, stderr, want)
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"review", "14", "--agent-args", "--model opus"}; len(records) != 1 || !slices.Equal(records[0].Next(), want) {
		t.Fatalf("records = %+v, want the build session with next command %q", records, want)
	}

	os.Unsetenv(worktreeEnv)
	if _, err := e.updateRecord(wt, func(r *session.Session) { handOffTurn(r) }); err != nil {
		t.Fatal(err)
	}
	next, err := e.takeNext(wt)
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := e.run(next, &out, &errOut); code != 0 {
		t.Fatalf("%q: exit code = %d, stderr:\n%s", next, code, errOut.String())
	}
	if len(*argvs) != 1 || claudeFlags((*argvs)[0]) != "--permission-mode auto --model opus" {
		t.Errorf("commands = %q, want one review tab with --model opus", *argvs)
	}
}

func TestReviewInsideUnreadyBuildSessionRefuses(t *testing.T) {
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	wt := branchWorktree(t, e, dir, 14, "feat/x")
	wrapper := startSleeper(t)
	addRecord(t, e, session.Session{Issue: 14, Mode: "build", WrapperPID: wrapper.pid, Worktree: wt, Started: wrapper.started})
	t.Setenv(worktreeEnv, wt)
	e.moveTo(wt)
	code, stdout, stderr := runReviewCode(e, "14")
	if code != 1 || !strings.Contains(stderr, ", because reviewing #14 ends the build session there") {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 1 and the refusal", code, stdout, stderr)
	}
	if !wrapper.running() {
		t.Error("the build session was ended")
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || len(records[0].Next()) != 0 {
		t.Errorf("records = %+v, want the build session without a next command", records)
	}
}

// pushBranch pushes a commit on feat/x to dir's origin from another clone,
// and returns the commit.
func pushBranch(t *testing.T, dir string) string {
	t.Helper()
	other := t.TempDir()
	mustGit(t, other, "clone", "-q", strings.TrimSpace(mustGit(t, dir, "remote", "get-url", "origin")), ".")
	mustGit(t, other, "checkout", "-q", "-b", "feat/x")
	commitAll(t, other, "feat: x")
	mustGit(t, other, "push", "-q", "origin", "feat/x")
	return mustGit(t, other, "rev-parse", "HEAD")
}

func TestReviewRestoresMissingWorktree(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		local bool
	}{
		{"without a local branch", false},
		{"with a local branch behind", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newStartRepo(t)
			e := testEnv(t, dir)
			tip := pushBranch(t, dir)
			if tc.local {
				mustGit(t, dir, "branch", "--track", "feat/x", "origin/main")
			}
			argvs := fakeReview(t, e, nil, map[int][]int{14: {30}}, map[int]string{30: "feat/x"})
			code, _, stderr := runReviewCode(e, "14")
			if code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			wt := worktreeOf(t, e, 14)
			if got := mustGit(t, wt, "rev-parse", "HEAD"); got != tip {
				t.Errorf("worktree HEAD = %s, want the pull request's head %s", got, tip)
			}
			if got := strings.TrimSpace(mustGit(t, wt, "rev-parse", "--abbrev-ref", "@{upstream}")); got != "origin/feat/x" {
				t.Errorf("upstream = %q, want origin/feat/x", got)
			}
			assertReviewSession(t, e, *argvs, wt, 14)
		})
	}
}

func TestReviewReplacesDeletedWorktreeOnBranch(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	tip := pushBranch(t, dir)
	parent := t.TempDir()
	gone := filepath.Join(parent, "gone")
	live := filepath.Join(parent, "live")
	mustGit(t, dir, "worktree", "add", "-q", "-b", "feat/x", gone, "origin/main")
	mustGit(t, dir, "worktree", "add", "-q", "--detach", live)
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	argvs := fakeReview(t, e, nil, map[int][]int{14: {30}}, map[int]string{30: "feat/x"})
	code, _, stderr := runReviewCode(e, "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	if got := mustGit(t, wt, "rev-parse", "HEAD"); got != tip {
		t.Errorf("worktree HEAD = %s, want the pull request's head %s", got, tip)
	}
	assertReviewSession(t, e, *argvs, wt, 14)
	paths, err := e.git.AllWorktreePaths(dir)
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = filepath.Base(p)
	}
	if err != nil || !slices.Contains(names, "live") || slices.Contains(names, "gone") {
		t.Errorf("worktrees = %q, %v, want %s listed and %s dropped", paths, err, live, gone)
	}
}

func TestReviewLeavesBranchCheckedOutElsewhere(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	pushBranch(t, dir)
	mustGit(t, dir, "checkout", "-q", "-b", "feat/x")
	before := mustGit(t, dir, "rev-parse", "feat/x")
	argvs := fakeReview(t, e, nil, map[int][]int{14: {30}}, map[int]string{30: "feat/x"})
	code, _, stderr := runReviewCode(e, "14")
	if want := "bot-sessions review: the main checkout " + dir + " has feat/x checked out; switch it to another branch first\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if after := mustGit(t, dir, "rev-parse", "feat/x"); after != before {
		t.Errorf("feat/x moved from %s to %s", before, after)
	}
	if status := mustGit(t, dir, "status", "--porcelain"); status != "" {
		t.Errorf("the main checkout changed:\n%s", status)
	}
	if len(*argvs) != 0 {
		t.Errorf("review opened tabs: %q", *argvs)
	}
}

// otherIssueBranch puts feat/x in issue 75's worktree with a commit that
// origin lacks, and fakes pull request 30 on feat/x, which closes #14. It
// returns the worktree, the commit and the faked tabs.
func otherIssueBranch(t *testing.T, e *env, dir string) (wt, tip string, argvs *[][]string) {
	t.Helper()
	argvs = fakeReview(t, e, map[int][]int{30: {14}}, map[int][]int{14: {30}}, map[int]string{30: "feat/x"})
	wt = branchWorktree(t, e, dir, 75, "feat/x")
	commitAll(t, wt, "feat: x")
	return wt, mustGit(t, wt, "rev-parse", "HEAD"), argvs
}

func TestReviewOpensInWorktreeThatHasBranch(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	wt, tip, argvs := otherIssueBranch(t, e, dir)
	code, _, stderr := runReviewCode(e, "30")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	assertReviewSession(t, e, *argvs, wt, 14)
	if got := mustGit(t, wt, "rev-parse", "HEAD"); got != tip {
		t.Errorf("worktree HEAD = %s, want the unpushed commit %s", got, tip)
	}
	if _, err := os.Lstat(worktreeOf(t, e, 14)); !os.IsNotExist(err) {
		t.Errorf("#14's own worktree exists: %v", err)
	}
}

func TestReviewInWorktreeThatHasBranchHandsOverOrRefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode, stdout, stderr string
	}{
		{mode: "build", stdout: "ending the build session for #75 and keeping WT\n"},
		{mode: "plan", stderr: "bot-sessions review: #75 has a running plan session in WT; end it first\n"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			dir := newStartRepo(t)
			e := testEnv(t, dir)
			wt, _, argvs := otherIssueBranch(t, e, dir)
			wrapper := startSleeper(t)
			claude := startSleeper(t)
			addRecord(t, e, session.Session{Issue: 75, Mode: tc.mode, WrapperPID: wrapper.pid, AgentPID: claude.pid, Worktree: wt, Started: claude.started})
			code, stdout, stderr := runReviewCode(e, "30")
			wantOut := strings.ReplaceAll(tc.stdout, "WT", wt)
			wantErr := strings.ReplaceAll(tc.stderr, "WT", wt)
			if !strings.HasPrefix(stdout, "PR #30 closes #14\n"+wantOut) || stderr != wantErr {
				t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want %q after the pull request line and %q", code, stdout, stderr, wantOut, wantErr)
			}
			if tc.stderr != "" {
				if code != 1 || !wrapper.running() || len(*argvs) != 0 {
					t.Errorf("exit code = %d, plan session running = %v, tabs = %q, want 1, true and none", code, wrapper.running(), *argvs)
				}
				return
			}
			if code != 0 || wrapper.running() || claude.running() {
				t.Errorf("exit code = %d, build session running = %v, want 0 and false", code, wrapper.running() || claude.running())
			}
			assertReviewSession(t, e, *argvs, wt, 14)
		})
	}
}

func TestReviewHandsOffInsideBuildSessionThatHasBranch(t *testing.T) {
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	wt, _, argvs := otherIssueBranch(t, e, dir)
	wrapper := startSleeper(t)
	claude := startSleeper(t)
	addRecord(t, e, session.Session{Issue: 75, Mode: "build", WrapperPID: wrapper.pid, AgentPID: claude.pid, Worktree: wt, Started: claude.started})
	readyReviews(t, e, wt)
	t.Setenv(worktreeEnv, wt)
	code, stdout, stderr := runReviewCode(e, "30")
	if want := "PR #30 closes #14\nthe build session for #75 closes after this turn when it is ready, and then bot-sessions review 14 runs in its tab\n"; code != 0 || stdout != want || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and none", code, stdout, stderr, want)
	}
	if !wrapper.running() || len(*argvs) != 0 {
		t.Errorf("build session running = %v, tabs = %q, want true and none", wrapper.running(), *argvs)
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Issue != 75 || !slices.Equal(records[0].Next(), []string{"review", "14"}) {
		t.Errorf("records = %+v, want #75's build session with review 14 as its next command", records)
	}
}

func TestReviewPullRequestWithoutIssues(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeReview(t, e, map[int][]int{30: {}}, nil, nil)
	code, stdout, stderr := runReviewCode(e, "30")
	if code != 1 || stdout != "PR #30 closes no issue in this repository\n" || stderr != "bot-sessions review: found no issue to review\n" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

func TestDashCReviewRefusesUnlistedFolder(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeReview(t, e, nil, nil, nil)
	wt := worktreeOf(t, e, 14)
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runFrom(t, e, t.TempDir(), "-C", dir, "review", "14")
	want := "bot-sessions review: " + wt + " exists, but git doesn't list it as a worktree; remove it or run bot-sessions -C " + shellQuote(dir) + " prune\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
}

func TestCheckOutsideSession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	repo := t.TempDir()
	wt := filepath.Join(repo, ".bot-sessions", "worktrees", "issue-14")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	e.moveTo(repo)
	r := session.Session{Issue: 14, Mode: "build", Worktree: wt}
	const tail = " outside " + "WT" + ", because reviewing #14 ends the build session there"
	for _, tc := range []struct {
		name, caller string
		dirs         []string
		want         string
	}{
		{"outside the worktree", t.TempDir(), nil, ""},
		{"inside the worktree", wt, nil, "run bot-sessions review" + tail},
		{"inside the worktree with a relative -C", wt, []string{"../../.."}, "run bot-sessions -C " + shellQuote(repo) + " review" + tail},
	} {
		e.callerDir, e.callerDirs = tc.caller, tc.dirs
		err := e.checkOutsideSession(r, "review", "reviewing #14 ends the build session there")
		got := ""
		if err != nil {
			got = err.Error()
		}
		if want := strings.ReplaceAll(tc.want, "WT", wt); got != want {
			t.Errorf("%s: error = %q, want %q", tc.name, got, want)
		}
	}
}

func TestReviewRefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T, e *env, dir string)
		openPRs map[int][]int
		heads   map[int]string
		want    string
	}{
		{
			name: "detached HEAD",
			prepare: func(t *testing.T, e *env, dir string) {
				mustGit(t, dir, "worktree", "add", "-q", "--detach", worktreeOf(t, e, 14))
			},
			want: "bot-sessions review: #14 has no branch: " + "WT" + " is detached\n",
		},
		{
			name: "missing worktree without a pull request",
			want: "bot-sessions review: #14 has no branch: " + "WT" + " is missing, and no open pull request closes the issue\n",
		},
		{
			name:    "pull request in another repository",
			openPRs: map[int][]int{14: {30}},
			heads:   map[int]string{30: "feat/x"},
			prepare: func(t *testing.T, e *env, dir string) {
				e.pushRepository = func(*env, string) (string, string, error) { return "origin", "someone/r", nil }
			},
			want: "bot-sessions review: PR #30's branch is in me/r, and the push remote origin is someone/r\n",
		},
		{
			name: "folder that git doesn't list",
			prepare: func(t *testing.T, e *env, dir string) {
				if err := os.MkdirAll(worktreeOf(t, e, 14), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			want: "bot-sessions review: WT exists, but git doesn't list it as a worktree; remove it or run bot-sessions prune\n",
		},
		{
			name:    "worktree on another branch",
			openPRs: map[int][]int{14: {30}},
			heads:   map[int]string{30: "feat/x"},
			prepare: func(t *testing.T, e *env, dir string) { branchWorktree(t, e, dir, 14, "feat/y") },
			want:    "bot-sessions review: WT is on feat/y, but PR #30's branch is feat/x\n",
		},
		{
			name:    "local branch ahead of the pull request",
			openPRs: map[int][]int{14: {30}},
			heads:   map[int]string{30: "feat/x"},
			prepare: func(t *testing.T, e *env, dir string) {
				pushBranch(t, dir)
				mustGit(t, dir, "branch", "feat/x", "origin/main")
				mustGit(t, dir, "checkout", "-q", "feat/x")
				commitAll(t, dir, "local only")
				mustGit(t, dir, "checkout", "-q", "main")
			},
			want: "bot-sessions review: the local branch feat/x has commits that origin/feat/x lacks; push or remove them first\n",
		},
		{
			name: "running review session",
			prepare: func(t *testing.T, e *env, dir string) {
				wt := branchWorktree(t, e, dir, 14, "feat/x")
				wrapper := startSleeper(t)
				addRecord(t, e, session.Session{Issue: 14, Mode: "review", WrapperPID: wrapper.pid, Worktree: wt, Started: wrapper.started})
			},
			want: "bot-sessions review: #14 has a running review session in " + "WT" + "; end it first\n",
		},
		{
			name: "starting build session",
			prepare: func(t *testing.T, e *env, dir string) {
				wt := branchWorktree(t, e, dir, 14, "feat/x")
				addRecord(t, e, session.Session{Issue: 14, Mode: "build", Worktree: wt, Started: time.Now()})
			},
			want: "bot-sessions review: #14's session in " + "WT" + " is still starting; run the command again after its tab opens\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newStartRepo(t)
			e := testEnv(t, dir)
			argvs := fakeReview(t, e, nil, tc.openPRs, tc.heads)
			if tc.prepare != nil {
				tc.prepare(t, e, dir)
			}
			before, _ := e.loadSessions()
			code, stdout, stderr := runReviewCode(e, "14")
			want := strings.ReplaceAll(tc.want, "WT", worktreeOf(t, e, 14))
			if code != 1 || stdout != "" || stderr != want {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1 and %q", code, stdout, stderr, want)
			}
			if len(*argvs) != 0 {
				t.Errorf("review opened tabs: %q", *argvs)
			}
			if after, _ := e.loadSessions(); !reflect.DeepEqual(after, before) {
				t.Errorf("records = %+v, want %+v", after, before)
			}
		})
	}
}

func TestReviewReplacesFailedSession(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	wt := branchWorktree(t, e, dir, 14, "feat/x")
	addRecord(t, e, session.Session{Issue: 14, Mode: "review", Worktree: wt, Started: time.Now(), Error: "its tab opened, but the session didn't start within 30s"})
	code, stdout, stderr := runReviewCode(e, "14")
	if want := "started " + filepath.Base(dir) + "/14 (review): review 14\nattach with: bot-sessions attach 14\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if len(*argvs) != 1 {
		t.Errorf("commands = %q, want one tab", *argvs)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].Mode != "review" || records[0].Error != "" {
		t.Errorf("records = %+v, %v, want the new review session without an error", records, err)
	}
}

func TestReviewSeveralIssues(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	branchWorktree(t, e, dir, 14, "feat/x")
	branchWorktree(t, e, dir, 16, "feat/y")
	setRangeIssues(t, e, 14, 16, 18)
	code, stdout, stderr := runReviewCode(e, "14", "18", "15:16")
	repo := filepath.Base(dir)
	if want := "started " + repo + "/14 (review): review 14\nattach with: bot-sessions attach 14\nstarted " + repo + "/16 (review): review 16\nattach with: bot-sessions attach 16\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if want := "bot-sessions review: #18 has no branch: " + worktreeOf(t, e, 18) + " is missing, and no open pull request closes the issue\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q; want 1 and %q", code, stderr, want)
	}
	if len(*argvs) != 2 {
		t.Errorf("commands = %q, want two tabs", *argvs)
	}
}

func TestReviewAll(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	ready := branchWorktree(t, e, dir, 14, "feat/x")
	busy := branchWorktree(t, e, dir, 16, "feat/y")
	addRecord(t, e, withState(session.Session{Issue: 14, Mode: "build", Worktree: ready}, recordState{ready: true}))
	addRecord(t, e, session.Session{Issue: 16, Mode: "build", Worktree: busy})
	code, stdout, stderr := runReviewCode(e, "--all")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "started " + filepath.Base(dir) + "/14 (review): review 14\nattach with: bot-sessions attach 14\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if len(*argvs) != 1 {
		t.Errorf("commands = %q, want one tab", *argvs)
	}
	if got, want := recordedModes(t, e), "16 build, 14 review"; got != want {
		t.Errorf("records = %q, want %q", got, want)
	}
}

func TestReviewInsideBuildSessionGoesLast(t *testing.T) {
	for _, tc := range []struct {
		name     string
		other    bool
		stdout   string
		stderr   string
		wantNext []string
	}{
		{name: "other issue opens first", other: true,
			stdout:   "started REPO/16 (review): review 16\nattach with: bot-sessions attach 16\nthe build session for #14 closes after this turn when it is ready, and then bot-sessions review 14 runs in its tab\n",
			wantNext: []string{"review", "14"}},
		{name: "other issue fails",
			stderr: "bot-sessions review: #16 has no branch: WT16 is missing, and no open pull request closes the issue\n#14's session stays open, so these errors stay readable; run the command again for #14\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newStartRepo(t)
			e := testEnv(t, dir)
			fakeReview(t, e, nil, nil, nil)
			wt := branchWorktree(t, e, dir, 14, "feat/x")
			if tc.other {
				branchWorktree(t, e, dir, 16, "feat/y")
			}
			wrapper := startSleeper(t)
			claude := startSleeper(t)
			addRecord(t, e, session.Session{Issue: 14, Mode: "build", WrapperPID: wrapper.pid, AgentPID: claude.pid, Worktree: wt, Started: claude.started})
			readyReviews(t, e, wt)
			t.Setenv(worktreeEnv, wt)
			code, stdout, stderr := runReviewCode(e, "14", "16")
			replace := strings.NewReplacer("REPO", filepath.Base(dir), "WT16", worktreeOf(t, e, 16))
			wantCode := 0
			if tc.stderr != "" {
				wantCode = 1
			}
			if code != wantCode || stdout != replace.Replace(tc.stdout) || stderr != replace.Replace(tc.stderr) {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q; want %d, %q and %q", code, stdout, stderr, wantCode, replace.Replace(tc.stdout), replace.Replace(tc.stderr))
			}
			records, err := e.loadSessions()
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(records, func(r session.Session) bool { return r.Issue == 14 && r.Mode == "build" })
			if i < 0 || !slices.Equal(records[i].Next(), tc.wantNext) {
				t.Errorf("records = %+v, want #14's build session with next command %q", records, tc.wantNext)
			}
			if !wrapper.running() {
				t.Error("the build session was ended")
			}
		})
	}
}

func TestSwitchAgentForReview(t *testing.T) {
	for _, to := range []string{"claude", "codex"} {
		t.Run(to, func(t *testing.T) {
			root := newStartRepo(t)
			e := testEnv(t, root)
			tabs := fakeReview(t, e, nil, map[int][]int{14: {27}}, map[int]string{27: "feat/x"})
			wt := branchWorktree(t, e, root, 14, "feat/x")
			from := "claude"
			if to == "claude" {
				from = "codex"
			}
			wrapper := startSleeper(t)
			addRecord(t, e, session.Session{Agent: from, Issue: 14, Mode: "build", WrapperPID: wrapper.pid, Worktree: wt, Started: wrapper.started})
			readyReviews(t, e, wt)
			t.Setenv(worktreeEnv, wt)
			if code, _, diag := runReviewCode(e, "14", "--agent", to); code != 0 {
				t.Fatal(diag)
			}
			input := turnInput("Stop", wt, "Done.")
			if from == "codex" {
				codexTurn(t, e, input)
			} else {
				runSessionHookWith(t, e, input)
			}
			os.Unsetenv(worktreeEnv)
			next, err := e.takeNext(wt)
			if err != nil || len(next) == 0 {
				t.Fatalf("handoff %v: %v", next, err)
			}
			var out, diag bytes.Buffer
			if code := e.run(next, &out, &diag); code != 0 {
				t.Fatal(diag.String())
			}
			assertReviewSession(t, e, *tabs, wt, 14)
			if !slices.Contains((*tabs)[0], to) || strings.TrimSpace(mustGit(t, wt, "branch", "--show-current")) != "feat/x" {
				t.Fatalf("review %q", *tabs)
			}
		})
	}
}
