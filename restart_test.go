package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

func runRestartCode(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"restart"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// runningSession records a running session of issue n in mode, in a new
// worktree on branch, and returns the worktree and the wrapper and Claude
// processes.
func runningSession(t *testing.T, dir string, n int, mode, branch string) (wt string, wrapper, claude int) {
	t.Helper()
	wt = branchWorktree(t, dir, n, branch)
	wrapper, _ = startHelper(t, "sleep")
	claude, _ = startHelper(t, "sleep")
	addRecord(t, sessionRecord{Issue: n, Mode: mode, WrapperPID: wrapper, ClaudePID: claude, Worktree: wt, Started: time.Now()})
	return wt, wrapper, claude
}

// tabs shows each tab command's session arguments and prompt.
func tabs(argvs [][]string) []string {
	var out []string
	for _, argv := range argvs {
		i := slices.Index(argv, "session")
		out = append(out, strings.Join(argv[i+1:i+5], " ")+" "+argv[len(argv)-1])
	}
	return out
}

func TestRestartKeepsWorktreeBranchAndMode(t *testing.T) {
	dir := newStartRepo(t)
	argvs := fakeReview(t, nil, nil, nil)
	writeFile(t, filepath.Join(dir, "plans", "14.md"), "# Plan\n")
	wt, wrapper, claude := runningSession(t, dir, 14, "plan", "feat/x")
	commitAll(t, wt, "work")
	head := mustGit(t, wt, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(wt, "wip.txt"), "unsaved\n")
	code, stdout, stderr := runRestartCode("14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "ending the plan session for #14 and keeping " + wt + "\nstarted " + filepath.Base(dir) + "/14 (plan): plan 14\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if runner.Alive(wrapper, time.Time{}) || runner.Alive(claude, time.Time{}) {
		t.Error("the old session still runs")
	}
	if got, want := tabs(*argvs), []string{"--issue 14 --mode plan plan 14"}; !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
	if !strings.Contains(strings.Join((*argvs)[0], " "), "-d "+wt+" ") {
		t.Errorf("tab command = %q, want it to open in %s", (*argvs)[0], wt)
	}
	if got := recordedModes(t); got != "14 plan" {
		t.Errorf("records = %q, want one plan session", got)
	}
	if got := mustGit(t, wt, "symbolic-ref", "--short", "HEAD"); got != "feat/x\n" {
		t.Errorf("branch = %q, want feat/x", got)
	}
	if got := mustGit(t, wt, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD = %q, want %q", got, head)
	}
	if got := readFile(t, filepath.Join(wt, "wip.txt")); got != "unsaved\n" {
		t.Errorf("wip.txt = %q, want the uncommitted file", got)
	}
}

func TestRestartStoppedSession(t *testing.T) {
	dir := newStartRepo(t)
	argvs := fakeReview(t, nil, nil, nil)
	wt := branchWorktree(t, dir, 14, "feat/x")
	old := time.Now().Add(-time.Hour)
	addRecord(t, sessionRecord{Issue: 14, Mode: "build", WrapperPID: 999999, Worktree: wt, Started: old})
	code, stdout, stderr := runRestartCode("14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "started " + filepath.Base(dir) + "/14 (build): build 14\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if got, want := tabs(*argvs), []string{"--issue 14 --mode build build 14"}; !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
	records, err := loadSessions()
	if err != nil || len(records) != 1 || !records[0].Started.After(old) {
		t.Errorf("records = %+v, %v, want only the new session", records, err)
	}
}

func TestRestartMode(t *testing.T) {
	dir := newStartRepo(t)
	argvs := fakeReview(t, nil, nil, nil)
	runningSession(t, dir, 14, "plan", "feat/x")
	writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan\n")
	if code, _, stderr := runApproveCode("14"); code != 0 {
		t.Fatalf("approve: exit code = %d, stderr:\n%s", code, stderr)
	}
	if code, stdout, stderr := runRestartCode("--mode", "review", "14"); code != 2 || stdout != "" || stderr != "bot-sessions restart: --mode is \"review\"; use plan or build\n" {
		t.Errorf("--mode review: exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	code, _, stderr := runRestartCode("--mode", "build", "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := tabs(*argvs), []string{"--issue 14 --mode build build 14"}; !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
	if got := readFile(t, filepath.Join(dir, "plans", "14.md")); got != "# Plan\n" {
		t.Errorf("plans/14.md = %q, want the approved draft", got)
	}
	if got := recordedModes(t); got != "14 build" {
		t.Errorf("records = %q, want one build session", got)
	}
}

func TestRestartPullRequestAndSeveralIssues(t *testing.T) {
	dir := newStartRepo(t)
	argvs := fakeReview(t, map[int][]int{30: {14, 16}}, nil, nil)
	runningSession(t, dir, 14, "build", "feat/x")
	runningSession(t, dir, 16, "review", "feat/y")
	code, stdout, stderr := runRestartCode("30")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !strings.HasPrefix(stdout, "PR #30 closes #14, #16\n") {
		t.Errorf("stdout = %q, want it to name both issues", stdout)
	}
	want := []string{"--issue 14 --mode build build 14", "--issue 16 --mode review review 16"}
	if got := tabs(*argvs); !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
}

func TestRestartRefusesUnrecordedIssue(t *testing.T) {
	dir := newStartRepo(t)
	argvs := fakeReview(t, nil, nil, nil)
	runningSession(t, dir, 14, "build", "feat/x")
	code, _, stderr := runRestartCode("14", "15")
	if want := "bot-sessions restart: #15 has no recorded session; run bot-sessions start 15\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if got, want := tabs(*argvs), []string{"--issue 14 --mode build build 14"}; !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
}

func TestRestartSkipsUnknownModeRecords(t *testing.T) {
	dir := newStartRepo(t)
	argvs := fakeReview(t, nil, nil, nil)
	runningSession(t, dir, 14, "build", "feat/x")
	addRecord(t, sessionRecord{Issue: 15, Mode: "execute", Worktree: worktreeOf(t, 15)})
	code, _, stderr := runRestartCode("14", "15")
	if want := "bot-sessions restart: #15 has no recorded session; run bot-sessions start 15\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if got, want := tabs(*argvs), []string{"--issue 14 --mode build build 14"}; !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
}

func TestRestartHintKeepsDashC(t *testing.T) {
	dir := newStartRepo(t)
	argvs := fakeReview(t, nil, nil, nil)
	code, _, stderr := runFrom(t, t.TempDir(), "-C", dir, "restart", "15")
	want := "bot-sessions restart: #15 has no recorded session; run bot-sessions -C " + shellQuote(dir) + " start 15\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("restart opened tabs: %q", *argvs)
	}
}

func TestRestartMissingWorktreeHintKeepsDashC(t *testing.T) {
	dir := newStartRepo(t)
	argvs := fakeReview(t, nil, nil, nil)
	wt := worktreeOf(t, 14)
	addRecord(t, sessionRecord{Issue: 14, Mode: "build", Worktree: wt, Started: time.Now().Add(-time.Hour)})
	code, _, stderr := runFrom(t, t.TempDir(), "-C", dir, "restart", "14")
	self := "bot-sessions -C " + shellQuote(dir)
	want := "bot-sessions restart: #14's worktree " + wt + " is missing; run " + self + " end 14, then " + self + " start 14\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("restart opened tabs: %q", *argvs)
	}
}

func TestRestartRefusesInsideWorktree(t *testing.T) {
	dir := newStartRepo(t)
	argvs := fakeReview(t, nil, nil, nil)
	wt, wrapper, _ := runningSession(t, dir, 14, "build", "feat/x")
	t.Chdir(wt)
	code, stdout, stderr := runRestartCode("14")
	want := "bot-sessions restart: run bot-sessions restart outside " + wt + ", because restarting #14 ends the session there\n"
	if code != 1 || stdout != "" || stderr != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1 and %q", code, stdout, stderr, want)
	}
	if !runner.Alive(wrapper, time.Time{}) {
		t.Error("the session ended")
	}
	if len(*argvs) != 0 {
		t.Errorf("restart opened tabs: %q", *argvs)
	}
}

func TestRestartRefusesStartingSession(t *testing.T) {
	dir := newStartRepo(t)
	argvs := fakeReview(t, nil, nil, nil)
	wt := branchWorktree(t, dir, 14, "feat/x")
	addRecord(t, sessionRecord{Issue: 14, Mode: "plan", Worktree: wt, Started: time.Now()})
	code, _, stderr := runRestartCode("14")
	want := "bot-sessions restart: #14's session in " + wt + " is still starting; run the command again after its tab opens\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("restart opened tabs: %q", *argvs)
	}
	if got := recordedModes(t); got != "14 plan" {
		t.Errorf("records = %q, want the starting session's record", got)
	}
}

func TestRestartRefusesMissingWorktree(t *testing.T) {
	newStartRepo(t)
	argvs := fakeReview(t, nil, nil, nil)
	wt := worktreeOf(t, 14)
	addRecord(t, sessionRecord{Issue: 14, Mode: "build", Worktree: wt, Started: time.Now().Add(-time.Hour)})
	code, _, stderr := runRestartCode("14")
	want := "bot-sessions restart: #14's worktree " + wt + " is missing; run bot-sessions end 14, then bot-sessions start 14\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("restart opened tabs: %q", *argvs)
	}
	if _, err := os.Stat(wt); err == nil {
		t.Error("restart created the worktree")
	}
}
