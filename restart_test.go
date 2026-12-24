package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func runRestartCode(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"restart"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// runningSession records a running session of issue n in mode, in a new
// worktree on branch, and returns the worktree and the wrapper and Claude
// processes.
func runningSession(t *testing.T, e *env, dir string, n int, mode, branch string) (wt string, wrapper, claude sleeper) {
	t.Helper()
	wt = branchWorktree(t, e, dir, n, branch)
	wrapper = startSleeper(t)
	claude = startSleeper(t)
	addRecord(t, e, session.Session{Issue: n, Mode: mode, WrapperPID: wrapper.pid, AgentPID: claude.pid, Worktree: wt, Started: claude.started})
	return wt, wrapper, claude
}

// tabs shows each tab command's session arguments and prompt.
func tabs(argvs [][]string) []string {
	var out []string
	for _, argv := range argvs {
		i := slices.Index(argv, "session")
		end := i + slices.Index(argv[i:], "--")
		out = append(out, strings.Join(argv[i+1:end], " ")+" "+argv[len(argv)-1])
	}
	return out
}

func TestRestartKeepsWorktreeBranchAndMode(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	writeFile(t, filepath.Join(dir, "plans", "14.md"), "# Plan\n")
	wt, wrapper, claude := runningSession(t, e, dir, 14, "plan", "feat/x")
	commitAll(t, wt, "work")
	head := mustGit(t, wt, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(wt, "wip.txt"), "unsaved\n")
	code, stdout, stderr := runRestartCode(e, "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "started " + filepath.Base(dir) + "/14 (plan): plan 14\nattach with: bot-sessions attach 14\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	// The new tab's wrapper ends the old session.
	if !wrapper.running() || !claude.running() {
		t.Error("restart ended the old session")
	}
	if got, want := tabs(*argvs), []string{"--issue 14 --mode plan --replace plan 14"}; !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
	if !strings.Contains(strings.Join((*argvs)[0], " "), "-d "+wt+" ") {
		t.Errorf("tab command = %q, want it to open in %s", (*argvs)[0], wt)
	}
	if got := recordedModes(t, e); got != "14 plan" {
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
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	wt := branchWorktree(t, e, dir, 14, "feat/x")
	old := time.Now().Add(-time.Hour)
	addRecord(t, e, session.Session{Issue: 14, Mode: "build", WrapperPID: 999999, Worktree: wt, Started: old})
	code, stdout, stderr := runRestartCode(e, "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "started " + filepath.Base(dir) + "/14 (build): build 14\nattach with: bot-sessions attach 14\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if got, want := tabs(*argvs), []string{"--issue 14 --mode build --replace build 14"}; !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
	records, err := e.loadSessions()
	if err != nil || len(records) != 1 || !records[0].Started.Equal(old) {
		t.Errorf("records = %+v, %v, want the old record, which the new tab's wrapper drops", records, err)
	}
}

func TestRestartMode(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	runningSession(t, e, dir, 14, "plan", "feat/x")
	writeRendered(t, dir, 14, draftFile(14), "Plan")
	if code, _, stderr := runApproveCode(e, "14"); code != 0 {
		t.Fatalf("approve: exit code = %d, stderr:\n%s", code, stderr)
	}
	if code, stdout, stderr := runRestartCode(e, "--mode", "ship", "14"); code != 2 || stdout != "" || stderr != "bot-sessions restart: --mode is \"ship\"; use plan, build or review\n" {
		t.Errorf("--mode ship: exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	writeFile(t, filepath.Join(dir, "plans", "14.pr.md"), "feat: old\n\nCloses #14\n")
	code, _, stderr := runRestartCode(e, "--mode", "build", "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := tabs(*argvs), []string{"--issue 14 --mode build --replace build 14"}; !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "plans", "14.pr.md")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("plans/14.pr.md: err = %v, want it removed", err)
	}
	if got := readFile(t, filepath.Join(dir, "plans", "14.md")); got != renderedForm(14, "Plan") {
		t.Errorf("plans/14.md = %q, want the approved draft", got)
	}
	if got := recordedModes(t, e); got != "14 plan" {
		t.Errorf("records = %q, want the plan session until the new tab's wrapper replaces it", got)
	}
}

func TestRestartReason(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	runningSession(t, e, dir, 14, "build", "feat/x")
	runningSession(t, e, dir, 16, "build", "feat/y")
	code, stdout, stderr := runRestartCode(e, "--mode", "plan", "--reason", "The plan misses \"Windows\".", "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "started " + filepath.Base(dir) + "/14 (plan)\nattach with: bot-sessions attach 14\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	argv := (*argvs)[0]
	i := slices.Index(argv, "--prompt-file")
	if i < 0 {
		t.Fatalf("tab command = %q, want --prompt-file", argv)
	}
	if got, want := readFile(t, argv[i+1]), "plan 14\n\nReason for going back: The plan misses \"Windows\"."; got != want {
		t.Errorf("prompt = %q, want %q", got, want)
	}
	*argvs = nil
	if code, _, stderr := runRestartCode(e, "16"); code != 0 {
		t.Fatalf("without --reason: exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := tabs(*argvs), []string{"--issue 16 --mode build --replace build 16"}; !slices.Equal(got, want) {
		t.Errorf("without --reason: tabs = %q, want %q", got, want)
	}
}

func TestRestartPlanListsChanges(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	runningSession(t, e, dir, 14, "build", "feat/x")
	saved := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	planSavedAt(t, dir, 14, saved)
	e.fetchChanges = func(_ *env, _, _ string, n int, since time.Time) ([]gh.Change, error) {
		if n != 14 || !since.Equal(saved) {
			t.Errorf("changes for #%d since %v, want #14 since %v", n, since, saved)
		}
		return []gh.Change{{Kind: "blocker added", At: saved.Add(time.Hour), Subject: "#9"}}, nil
	}
	if code, _, stderr := runRestartCode(e, "--mode", "plan", "--reason", "The issue gained a blocker.", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	argv := (*argvs)[0]
	i := slices.Index(argv, "--prompt-file")
	if i < 0 {
		t.Fatalf("tab command = %q, want --prompt-file", argv)
	}
	want := "plan 14\n\nChanges to #14 after plans/14.md was saved:\n\n- 2026-01-02T01:00:00Z blocker added: #9\n\nReason for going back: The issue gained a blocker."
	if got := readFile(t, argv[i+1]); got != want {
		t.Errorf("prompt = %q, want %q", got, want)
	}
}

func TestRestartRefusesFresh(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	runningSession(t, e, dir, 14, "plan", "feat/x")
	code, stdout, stderr := runRestartCode(e, "--mode", "plan", "--fresh", "14")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "unknown flag: --fresh") {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 2 and unknown flag: --fresh", code, stdout, stderr)
	}
	if len(*argvs) != 0 {
		t.Errorf("restart opened tabs: %q", *argvs)
	}
	if code, _, stderr := runRestartCode(e, "--mode", "plan", "14"); code != 0 || len(*argvs) != 1 {
		t.Errorf("without --fresh: exit code = %d, tabs = %q, stderr:\n%s", code, *argvs, stderr)
	}
}

func TestRestartPullRequestAndSeveralIssues(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, map[int][]int{30: {14, 16}}, nil, nil)
	runningSession(t, e, dir, 14, "build", "feat/x")
	runningSession(t, e, dir, 16, "review", "feat/y")
	code, stdout, stderr := runRestartCode(e, "30")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !strings.HasPrefix(stdout, "PR #30 closes #14, #16\n") {
		t.Errorf("stdout = %q, want it to name both issues", stdout)
	}
	want := []string{"--issue 14 --mode build --replace build 14", "--issue 16 --mode review --replace review 16"}
	if got := tabs(*argvs); !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
}

func TestRestartRange(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	runningSession(t, e, dir, 14, "build", "feat/x")
	runningSession(t, e, dir, 16, "review", "feat/y")
	setRangeIssues(t, e, 14, 16)
	if code, _, stderr := runRestartCode(e, "13:16", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := []string{"--issue 14 --mode build --replace build 14", "--issue 16 --mode review --replace review 16"}
	if got := tabs(*argvs); !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
}

func TestRestartRefusesUnrecordedIssue(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	runningSession(t, e, dir, 14, "build", "feat/x")
	code, _, stderr := runRestartCode(e, "14", "15")
	if want := "bot-sessions restart: #15 has no recorded session; run bot-sessions 15\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if got, want := tabs(*argvs), []string{"--issue 14 --mode build --replace build 14"}; !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
}

func TestRestartSkipsUnknownModeRecords(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	runningSession(t, e, dir, 14, "build", "feat/x")
	addRecord(t, e, session.Session{Issue: 15, Mode: "execute", Worktree: worktreeOf(t, e, 15)})
	code, _, stderr := runRestartCode(e, "14", "15")
	if want := "bot-sessions restart: #15 has no recorded session; run bot-sessions 15\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if got, want := tabs(*argvs), []string{"--issue 14 --mode build --replace build 14"}; !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
}

func TestRestartHintKeepsDashC(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	code, _, stderr := runFrom(t, e, t.TempDir(), "-C", dir, "restart", "15")
	want := "bot-sessions restart: #15 has no recorded session; run bot-sessions -C " + shellQuote(dir) + " 15\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("restart opened tabs: %q", *argvs)
	}
}

func TestRestartMissingWorktreeHintKeepsDashC(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	wt := worktreeOf(t, e, 14)
	addRecord(t, e, session.Session{Issue: 14, Mode: "build", Worktree: wt, Started: time.Now().Add(-time.Hour)})
	code, _, stderr := runFrom(t, e, t.TempDir(), "-C", dir, "restart", "14")
	self := "bot-sessions -C " + shellQuote(dir)
	want := "bot-sessions restart: #14's worktree " + wt + " is missing; run " + self + " end 14, then " + self + " 14\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("restart opened tabs: %q", *argvs)
	}
}

func TestRestartInsideWorktree(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	wt, wrapper, _ := runningSession(t, e, dir, 14, "build", "feat/x")
	runningSession(t, e, dir, 16, "build", "feat/y")
	e.moveTo(wt)
	code, _, stderr := runRestartCode(e, "--mode", "plan", "14", "16")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !wrapper.running() {
		t.Error("restart ended the session that it runs in")
	}
	want := []string{"--issue 16 --mode plan --replace plan 16", "--issue 14 --mode plan --replace plan 14"}
	if got := tabs(*argvs); !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q, with the caller's own session last", got, want)
	}
	if got := restartedIssues(t, e); !slices.Equal(got, []int{14}) {
		t.Errorf("restarted records = %v, want only #14's", got)
	}
}

func TestRestartHandsOffInsideReadySession(t *testing.T) {
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	wt, wrapper, _ := runningSession(t, e, dir, 14, "build", "feat/x")
	readyReviews(t, e, wt)
	t.Setenv(worktreeEnv, wt)
	e.moveTo(wt)
	code, stdout, stderr := runRestartCode(e, "--mode", "review", "14")
	if want := "the build session for #14 closes after this turn when it is ready, and then bot-sessions restart --mode review 14 runs in its tab\n"; code != 0 || stdout != want || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and none", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("tabs = %q, want none", tabs(*argvs))
	}
	if !wrapper.running() {
		t.Error("restart ended the session that it runs in")
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || !slices.Equal(records[0].Next(), []string{"restart", "--mode", "review", "14"}) || records[0].Restarted() {
		t.Fatalf("records = %+v, want the build session with restart --mode review 14 as its next command", records)
	}

	// The wrapper runs the next command from the main worktree after the
	// session ends.
	os.Unsetenv(worktreeEnv)
	e.moveTo(dir)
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
	if got, want := tabs(*argvs), []string{"--issue 14 --mode review --replace review 14"}; !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
}

func TestRestartInsideReadySessionWithErrorRunsAtOnce(t *testing.T) {
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	wt, _, _ := runningSession(t, e, dir, 14, "build", "feat/x")
	runningSession(t, e, dir, 16, "build", "feat/y")
	readyReviews(t, e, wt)
	t.Setenv(worktreeEnv, wt)
	code, _, stderr := runRestartCode(e, "--mode", "review", "16", "99")
	if code != 1 || !strings.Contains(stderr, "#99 has no recorded session") {
		t.Errorf("exit code = %d, stderr = %q, want 1 and the missing #99", code, stderr)
	}
	if got, want := tabs(*argvs), []string{"--issue 16 --mode review --replace review 16"}; !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(records, func(r session.Session) bool { return r.Issue == 14 }); i < 0 || len(records[i].Next()) != 0 {
		t.Errorf("records = %+v, want #14's session without a next command", records)
	}
}

// restartedIssues lists the issues whose records restart marked.
func restartedIssues(t *testing.T, e *env) []int {
	t.Helper()
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	var issues []int
	for _, r := range records {
		if r.Restarted() {
			issues = append(issues, r.Issue)
		}
	}
	return issues
}

func TestRestartInsideWorktreeKeepsSessionAfterError(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	wt, _, _ := runningSession(t, e, dir, 14, "build", "feat/x")
	runningSession(t, e, dir, 16, "build", "feat/y")
	e.moveTo(wt)
	code, _, stderr := runRestartCode(e, "--reason", "x", "14", "15", "16")
	want := "bot-sessions restart: #15 has no recorded session; run bot-sessions 15\n#14's session stays open, so these errors stay readable; run the command again for #14\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if got := len(*argvs); got != 1 || !slices.Contains((*argvs)[0], "16") {
		t.Errorf("tabs = %q, want only #16's", *argvs)
	}
	sessions, err := e.sessionsDir(e)
	if err != nil {
		t.Fatal(err)
	}
	prompts, _ := filepath.Glob(filepath.Join(sessions, draftsFolder, "restart-14-*"))
	if len(prompts) != 0 {
		t.Errorf("prompt files = %q, want #14's removed", prompts)
	}
	if got := restartedIssues(t, e); len(got) != 0 {
		t.Errorf("restarted records = %v, want none", got)
	}
}

func TestRestartInsideWorktreeKeepsSessionAfterLookupError(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	e.fetchNumbers = func(*env, string, string, []int) (map[int][]int, error) { return nil, errors.New("gh is offline") }
	wt, _, _ := runningSession(t, e, dir, 14, "build", "feat/x")
	e.moveTo(wt)
	code, _, stderr := runRestartCode(e, "14", "99")
	if code != 1 || !strings.Contains(stderr, "gh is offline") || !strings.HasSuffix(stderr, "#14's session stays open, so these errors stay readable; run the command again for #14\n") {
		t.Errorf("exit code = %d, stderr = %q, want 1, the lookup error and #14 kept open", code, stderr)
	}
	if len(*argvs) != 0 {
		t.Errorf("restart opened tabs: %q", *argvs)
	}
}

func TestRestartRefusesStartingSession(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	wt := branchWorktree(t, e, dir, 14, "feat/x")
	addRecord(t, e, session.Session{Issue: 14, Mode: "plan", Worktree: wt, Started: time.Now()})
	code, _, stderr := runRestartCode(e, "14")
	want := "bot-sessions restart: #14's session in " + wt + " is still starting; run the command again after its tab opens\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("restart opened tabs: %q", *argvs)
	}
	if got := recordedModes(t, e); got != "14 plan" {
		t.Errorf("records = %q, want the starting session's record", got)
	}
}

func TestRestartReplacesFailedSession(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	wt := branchWorktree(t, e, dir, 14, "feat/x")
	addRecord(t, e, session.Session{Issue: 14, Mode: "plan", Worktree: wt, Started: time.Now(), Error: "its tab opened, but the session didn't start within 30s"})
	if code, _, stderr := runRestartCode(e, "14"); code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := tabs(*argvs), []string{"--issue 14 --mode plan --replace plan 14"}; !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
	code, _, stderr := runRestartCode(e, "14")
	if want := "bot-sessions restart: #14's session in " + wt + " is still starting; run the command again after its tab opens\n"; code != 1 || stderr != want {
		t.Errorf("second restart: exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
}

func TestRestartKeepsFailedSessionWhenTabFailsToOpen(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeReview(t, e, nil, nil, nil)
	e.newRunner(e).(*fakeRunner).fail = func([]string) error { return errors.New("no terminal") }
	wt := branchWorktree(t, e, dir, 14, "feat/x")
	addRecord(t, e, session.Session{Issue: 14, Mode: "plan", Worktree: wt, Started: time.Now(), Error: "boom"})
	if code, _, stderr := runRestartCode(e, "14"); code != 1 || !strings.Contains(stderr, "no terminal") {
		t.Errorf("exit code = %d, stderr = %q, want 1 and the open error", code, stderr)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || !strings.Contains(records[0].Error, "no terminal") {
		t.Errorf("records = %+v, %v, want #14's record with the open error", records, err)
	}
}

func TestRestartRefusesMissingWorktree(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	argvs := fakeReview(t, e, nil, nil, nil)
	wt := worktreeOf(t, e, 14)
	addRecord(t, e, session.Session{Issue: 14, Mode: "build", Worktree: wt, Started: time.Now().Add(-time.Hour)})
	code, _, stderr := runRestartCode(e, "14")
	want := "bot-sessions restart: #14's worktree " + wt + " is missing; run bot-sessions end 14, then bot-sessions 14\n"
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

func TestRestartModeReview(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	runningSession(t, e, dir, 14, "build", "feat/x")
	if code, _, stderr := runRestartCode(e, "--mode", "review", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := tabs(*argvs), []string{"--issue 14 --mode review --replace review 14"}; !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
}

func TestRestartModeReviewRefusesDetachedWorktree(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	wt := worktreeOf(t, e, 14)
	mustGit(t, dir, "worktree", "add", "-q", "--detach", wt)
	addRecord(t, e, session.Session{Issue: 14, Mode: "plan", Worktree: wt, Started: time.Now().Add(-time.Hour)})
	code, stdout, stderr := runRestartCode(e, "--mode", "review", "14")
	if want := "bot-sessions restart: #14 has no branch: " + wt + " is detached\n"; code != 1 || stdout != "" || stderr != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1, none and %q", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
}

func TestRestartAll(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	writeRendered(t, dir, 14, planFile(14), "Plan")
	writeRendered(t, dir, 16, planFile(16), "Plan")
	runningSession(t, e, dir, 14, "plan", "feat/x")
	runningSession(t, e, dir, 16, "build", "feat/y")
	addRecord(t, e, session.Session{Mode: "draft", Worktree: filepath.Join(dir, "draft-1")})
	setQueue(t, e, 14, 40)
	code, _, stderr := runRestartCode(e, "--all")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := []string{"--issue 14 --mode plan --replace plan 14", "--issue 16 --mode build --replace build 16"}
	if got := tabs(*argvs); !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
	if got, want := queuedIssues(t, e), []int{14, 40}; !slices.Equal(got, want) {
		t.Errorf("queue = %v, want %v", got, want)
	}
}

func TestRestartQueuedAgent(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	tabs := fakeReview(t, e, nil, nil, nil)
	runningSession(t, e, e.dir, 14, "build", "feat/x")
	if err := e.updateQueue(func(q *queueState) {
		q.Issues = []int{14}
		q.Agents = map[int]string{14: "codex"}
	}); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runRestartCode(e, "14"); code != 0 || len(*tabs) != 1 || !slices.Contains((*tabs)[0], "codex") {
		t.Fatalf("tabs %q, stderr %q", *tabs, stderr)
	}
	if code, _, stderr := runRestartCode(e, "14", "--agent", "claude"); code != 0 || loadQueue(t, e).Agents[14] != "claude" {
		t.Fatalf("queue %v, stderr %q", loadQueue(t, e), stderr)
	}
}

func TestRestartBuildRefusesHandWrittenPlan(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	runningSession(t, e, dir, 14, "build", "feat/x")
	writeFile(t, filepath.Join(dir, "plans", "14.md"), "# Plan\n")
	code, _, stderr := runRestartCode(e, "14")
	want := "bot-sessions restart: #14: plans/14.json is missing; write the plan form there and run bot-sessions render-plan 14\n"
	if code != 1 || !strings.HasPrefix(stderr, want) {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("tabs = %q, want none", tabs(*argvs))
	}
}

func TestRestartBuildRefusesFormEditedAfterApproval(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	runningSession(t, e, dir, 14, "plan", "feat/x")
	writeRendered(t, dir, 14, draftFile(14), "Plan")
	if code, _, stderr := runApproveCode(e, "14"); code != 0 {
		t.Fatalf("approve: exit code = %d, stderr:\n%s", code, stderr)
	}
	writeFile(t, filepath.Join(dir, "plans", "14.json"), planForm("Other"))
	code, stdout, stderr := runRestartCode(e, "--mode", "build", "14")
	wantOut := "#14's approved plan stays unsaved: plans/14.draft.md differs from the rendering of plans/14.json; run bot-sessions render-plan 14\n"
	wantErr := "bot-sessions restart: #14's approved plan stays unsaved in plans/14.draft.md\n"
	if code != 1 || !strings.Contains(stdout, wantOut) || !strings.HasPrefix(stderr, wantErr) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1, %q and %q", code, stdout, stderr, wantOut, wantErr)
	}
	if len(*argvs) != 0 {
		t.Errorf("tabs = %q, want none", tabs(*argvs))
	}
}
