package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func runPlanCode(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"plan"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestPlan(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	setRangeIssues(t, e, 12, 14)
	code, stdout, stderr := runPlanCode(e, "12", "13:14", "12")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "plan 12, plan 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	repo := filepath.Base(dir)
	if want := "started " + repo + "/12 (plan): plan 12\nstarted " + repo + "/14 (plan): plan 14\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	for _, n := range []int{12, 14} {
		if registered, err := e.worktreeRegistered(dir, worktreeOf(t, e, n)); err != nil || !registered {
			t.Errorf("worktree for %d: registered = %v, %v, want true", n, registered, err)
		}
	}
}

func TestPlanHandsOffInsideFiledDraftSession(t *testing.T) {
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	wt := t.TempDir()
	addRecord(t, e, withState(session.Session{Mode: "draft", Worktree: wt}, recordState{filed: true}))
	t.Setenv(worktreeEnv, wt)
	code, stdout, stderr := runPlanCode(e, "50")
	if want := "the draft session for " + filepath.Base(wt) + " closes after this turn when it is ready, and then bot-sessions plan 50 runs in its tab\n"; code != 0 || stdout != want || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and none", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
	// The session already has its next command, so plan 51 opens at once.
	if code, _, stderr := runPlanCode(e, "51"); code != 0 {
		t.Fatalf("plan 51: exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "plan 51"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}

	os.Unsetenv(worktreeEnv)
	if _, err := e.updateRecord(wt, func(r *session.Session) { handOffTurn(r) }); err != nil {
		t.Fatal(err)
	}
	next, err := e.takeNext(wt)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(next, []string{"plan", "50"}) {
		t.Fatalf("next = %q, want plan 50", next)
	}
	var out, errOut bytes.Buffer
	if code := e.run(next, &out, &errOut); code != 0 {
		t.Fatalf("%q: exit code = %d, stderr:\n%s", next, code, errOut.String())
	}
	if got, want := prompts(*argvs), "plan 51, plan 50"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

func TestPlanAutoWaitsForHandOff(t *testing.T) {
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	wt := t.TempDir()
	addRecord(t, e, withState(session.Session{Mode: "draft", Worktree: wt}, recordState{filed: true}))
	t.Setenv(worktreeEnv, wt)
	if code, _, stderr := runPlanCode(e, "50", "--auto", "merge"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	path := filepath.Join(e.dir, filepath.FromSlash(autoFile(50)))
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("before the hand-off: %s: %v, want it missing", path, err)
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
	if got, want := readFile(t, path), "merge\n"; got != want {
		t.Errorf("after the hand-off: %s = %q, want %q", path, got, want)
	}
}

func TestPlanInsideUnfinishedSessionOpensAtOnce(t *testing.T) {
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	wt := t.TempDir()
	addRecord(t, e, session.Session{Mode: session.SetupMode, Worktree: wt})
	t.Setenv(worktreeEnv, wt)
	if code, _, stderr := runPlanCode(e, "50"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "plan 50"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, wt) }); i < 0 || len(records[i].Next()) != 0 {
		t.Errorf("records = %+v, want the setup session without a next command", records)
	}
}

func TestPlanKeepsApprovedDraft(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	writeApprovedDraft(t, dir, 14)
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := planFiles(t, dir), "12.md, 14.approved, 14.draft.md"; got != want {
		t.Errorf("plan files = %q, want %q", got, want)
	}
}

func TestPlanRecordedSession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	wt := worktreeOf(t, e, 14)
	addRecord(t, e, session.Session{Issue: 14, Mode: "build", Worktree: wt})
	argvs := fakeStart(t, e, "windows")
	code, _, stderr := runPlanCode(e, "14")
	if want := "bot-sessions plan: issue 14 already has a build session in " + wt + "; end it or run bot-sessions prune\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
}

func TestPlanRejectsArguments(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	const usage = planUsage + "\n"
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"range without LAST", []string{"395:"}, "bot-sessions plan: \"395:\" is not a range FIRST:LAST of two positive issue numbers\n" + usage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if code, stdout, stderr := runPlanCode(e, tt.args...); code != 2 || stdout != "" || stderr != tt.want {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 2, empty and %q", code, stdout, stderr, tt.want)
			}
		})
	}
}

func TestPlanWindowsTerminal(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	code, stdout, stderr := runPlanCode(e, "12", "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	assertGolden(t, "plan-wt", formatArgvs(t, e, *argvs))
	repo := filepath.Base(dir)
	want := "started " + repo + "/12 (plan): plan 12\nstarted " + repo + "/14 (plan): plan 14\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestPlanStopsAtUnlabeledIssue(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		args    []string
		code    int
		stderr  string
		prompts string
	}{
		{"labeled", []string{"12"}, 0, "", "plan 12"},
		{"unlabeled", []string{"12", "14"}, 1, "bot-sessions plan: #14 lacks the bot-sessions label; add it with: gh issue edit 14 --repo o/r --add-label bot-sessions\n", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := testEnv(t, newStartRepo(t))
			argvs := fakeStart(t, e, "windows")
			e.fetchUnlabeled = func(_ *env, _, _ string, issues []int) ([]int, string, error) {
				if slices.Contains(issues, 14) {
					return []int{14}, "o/r", nil
				}
				return nil, "o/r", nil
			}
			code, _, stderr := runPlanCode(e, tt.args...)
			if code != tt.code || stderr != tt.stderr {
				t.Errorf("exit code = %d, stderr = %q, want %d and %q", code, stderr, tt.code, tt.stderr)
			}
			if got := prompts(*argvs); got != tt.prompts {
				t.Errorf("prompts = %q, want %q", got, tt.prompts)
			}
		})
	}
}

func TestDefaultFetchUnlabeled(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ host, repo, want string }{
		{"github.com", "github.com/o/r", "o/r"},
		{"ghe.example.com", "ghe.example.com/o/r", "ghe.example.com/o/r"},
	} {
		e := testEnv(t, t.TempDir())
		e.ghRepo = func(*env, string, string) (string, string, error) { return tt.host, tt.repo, nil }
		e.gh.GraphQL = func(context.Context, string, string, string, map[string]string) ([]byte, error) {
			return []byte(`{"data":{"repository":{"nameWithOwner":"x/y",` +
				`"n1":{"__typename":"Issue","state":"OPEN","labels":{"nodes":[{"name":"bot-sessions"}]}},` +
				`"n2":{"__typename":"Issue","state":"OPEN","labels":{"nodes":[{"name":"Bot-Sessions"}]}},` +
				`"n3":{"__typename":"Issue","state":"OPEN","labels":{"nodes":[{"name":"bug"}]}},` +
				`"n4":{"__typename":"Issue","state":"CLOSED","labels":{"nodes":[]}},` +
				`"n5":{"__typename":"PullRequest","state":"OPEN"}}}}`), nil
		}
		unlabeled, repo, err := defaultFetchUnlabeled(e, "", "", []int{1, 2, 3, 4, 5})
		if err != nil || !slices.Equal(unlabeled, []int{3}) || repo != tt.want {
			t.Errorf("defaultFetchUnlabeled = %v, %q, %v, want [3], %s and no error", unlabeled, repo, err, tt.want)
		}
	}
}

func TestPlanByPullRequest(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	calls := setPRs(t, e, map[int][]int{20: {12, 14}, 21: {}}, nil)
	code, stdout, stderr := runPlanCode(e, "12", "20", "21")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "plan 12, plan 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	repo := filepath.Base(dir)
	want := "PR #20 closes #12, #14\nPR #21 closes no issue in this repository\n" +
		"started " + repo + "/12 (plan): plan 12\nstarted " + repo + "/14 (plan): plan 14\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if want := [][]int{{12, 20, 21}}; !slices.EqualFunc(*calls, want, slices.Equal) {
		t.Errorf("lookups = %v, want %v", *calls, want)
	}
}

func TestPlanPullRequestClosesNothing(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	setPRs(t, e, map[int][]int{21: {}}, nil)
	code, stdout, stderr := runPlanCode(e, "21")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "PR #21 closes no issue in this repository\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
}

func TestPlanLookupFails(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	setPRs(t, e, nil, errors.New("gh api graphql: exit status 1: Bad credentials"))
	code, stdout, stderr := runPlanCode(e, "12", "20")
	if want := "bot-sessions plan: gh api graphql: exit status 1: Bad credentials\n"; code != 1 || stderr != want || stdout != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1, none and %q", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 0 {
		t.Errorf("records = %+v, %v, want none", records, err)
	}
}

func TestPlanStopsAtFailedCommand(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	fakeRunnerOf(t, e).fail = func([]string) error {
		if len(*argvs) == 2 {
			return errors.New("exit status 1")
		}
		return nil
	}
	code, stdout, stderr := runPlanCode(e, "12", "14", "16")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if want := "started " + filepath.Base(dir) + "/12 (plan): plan 12\nremoved " + worktreeOf(t, e, 14) + "\nremoved " + worktreeOf(t, e, 16) + "\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if want := "bot-sessions plan: wt: exit status 1\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if len(*argvs) != 2 {
		t.Errorf("ran %d commands, want 2", len(*argvs))
	}
	for _, n := range []int{14, 16} {
		if _, err := os.Stat(worktreeOf(t, e, n)); !os.IsNotExist(err) {
			t.Errorf("worktree for %d stays after its tab failed to open: %v", n, err)
		}
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].Issue != 12 {
		t.Errorf("records = %+v, %v, want only issue 12", records, err)
	}
	fakeRunnerOf(t, e).fail = nil
	if code, _, stderr := runPlanCode(e, "14", "16"); code != 0 {
		t.Errorf("retry: exit code = %d, stderr:\n%s", code, stderr)
	}
}

func TestPlanInFreshClone(t *testing.T) {
	t.Parallel()
	dir, _ := newOriginRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	code, stdout, stderr := runPlanCode(e, "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	root := strings.TrimSpace(mustGit(t, dir, "rev-parse", "--show-toplevel"))
	want := "created " + filepath.Join(filepath.FromSlash(root), "plans") + "\ncreated plans/.gitignore\ncreated .bot-sessions/worktrees/.gitignore\n"
	if !strings.HasPrefix(stdout, want) {
		t.Errorf("stdout = %q, want it to start with %q", stdout, want)
	}
	if len(*argvs) != 1 {
		t.Errorf("commands = %q, want one", *argvs)
	}
	for _, name := range []string{"plans/.gitignore", ".bot-sessions/worktrees/.gitignore"} {
		if got := readFile(t, filepath.Join(dir, filepath.FromSlash(name))); got != "*\n" {
			t.Errorf("%s = %q, want %q", name, got, "*\n")
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".gitignore")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("root .gitignore: err = %v, want it missing", err)
	}
	if got := mustGit(t, dir, "status", "--porcelain"); got != "" {
		t.Errorf("git status = %q, want a clean tree", got)
	}
	mustGit(t, dir, "check-ignore", "-q", ".bot-sessions/worktrees/x")
	rules := exec.Command("git", "check-ignore", "-q", ".bot-sessions/rules/x")
	rules.Dir = dir
	if err := rules.Run(); rules.ProcessState == nil || rules.ProcessState.ExitCode() != 1 {
		t.Errorf("git check-ignore .bot-sessions/rules/x: err = %v, want exit code 1", err)
	}

	code, stdout, stderr = runPlanCode(e, "16")
	if code != 0 {
		t.Fatalf("second plan: exit code = %d, stderr:\n%s", code, stderr)
	}
	if strings.Contains(stdout, "created") {
		t.Errorf("second plan: stdout = %q, want nothing created", stdout)
	}
}

func TestPlanLeavesFolderIgnoredByRootGitignore(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	writeFile(t, filepath.Join(dir, ".gitignore"), "/plans/\n")
	addOrigin(t, dir)
	fakeStart(t, e, "windows")
	code, stdout, stderr := runPlanCode(e, "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if strings.Contains(stdout, "plans/.gitignore") {
		t.Errorf("stdout = %q, want plans/.gitignore left out", stdout)
	}
	if _, err := os.Stat(filepath.Join(dir, "plans", ".gitignore")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("plans/.gitignore: err = %v, want it missing", err)
	}
	if got := readFile(t, filepath.Join(dir, ".bot-sessions", "worktrees", ".gitignore")); got != "*\n" {
		t.Errorf(".bot-sessions/worktrees/.gitignore = %q, want %q", got, "*\n")
	}
	if got := readFile(t, filepath.Join(dir, ".gitignore")); got != "/plans/\n" {
		t.Errorf(".gitignore = %q, want it as it was", got)
	}
}

func TestPlanBareRepositoryCreatesPlanFolder(t *testing.T) {
	t.Parallel()
	e, mainWT, other, argvs := newBareLayout(t)
	code, stdout, stderr := runPlanCode(e, "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	mainWT, other = filepath.FromSlash(mainWT), filepath.FromSlash(other)
	if want := "created " + filepath.Join(mainWT, "plans") + "\ncreated plans/.gitignore\n"; !strings.HasPrefix(stdout, want) {
		t.Errorf("stdout = %q, want it to start with %q", stdout, want)
	}
	mustGit(t, mainWT, "check-ignore", "-q", "plans/.gitignore")
	if _, err := os.Stat(filepath.Join(other, "plans")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("plans in the other worktree: err = %v, want it missing", err)
	}
	want := filepath.Join(mainWT, ".bot-sessions", "worktrees", "issue-14")
	if len(*argvs) != 1 {
		t.Fatalf("commands = %q, want one", *argvs)
	}
	if j := slices.Index((*argvs)[0], "-d"); j < 0 || (*argvs)[0][j+1] != want {
		t.Errorf("argv = %q, want -d %s", (*argvs)[0], want)
	}
}

func TestPlanFromWorktreeCreatesPlanFolderInMain(t *testing.T) {
	t.Parallel()
	e, mainWT, wt, _ := newStartWorktree(t)
	code, stdout, stderr := runPlanCode(e, "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "created " + filepath.Join(mainWT, "plans") + "\ncreated plans/.gitignore\n"; !strings.HasPrefix(stdout, want) {
		t.Errorf("stdout = %q, want it to start with %q", stdout, want)
	}
	if info, err := os.Stat(filepath.Join(mainWT, "plans")); err != nil || !info.IsDir() {
		t.Errorf("plans is not a folder in the main worktree: %v", err)
	}
	mustGit(t, mainWT, "check-ignore", "-q", "plans/.gitignore")
	for _, name := range []string{"plans", ".gitignore"} {
		if _, err := os.Stat(filepath.Join(wt, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s in the linked worktree: err = %v, want it missing", name, err)
		}
	}
}

// newRepoWithPlansGitignore is a repository with an origin whose tracked
// plans/.gitignore holds text.
func newRepoWithPlansGitignore(t *testing.T, text string) string {
	t.Helper()
	dir := newRepo(t)
	if err := os.MkdirAll(filepath.Join(dir, "plans"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "plans", ".gitignore"), text)
	addOrigin(t, dir)
	return dir
}

func TestPlanRefusesTrackedGitignoreThatLeavesPlansUnignored(t *testing.T) {
	t.Parallel()
	dir := newRepoWithPlansGitignore(t, "*.tmp\n")
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	code, _, stderr := runPlanCode(e, "14")
	if want := "bot-sessions plan: plans/.gitignore leaves the files in plans/ unignored; add /plans/ to the root .gitignore\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
	if got := readFile(t, filepath.Join(dir, "plans", ".gitignore")); got != "*.tmp\n" {
		t.Errorf("plans/.gitignore = %q, want it as it was", got)
	}
}

func TestPlanKeepsTrackedGitignoreThatIgnoresPlans(t *testing.T) {
	t.Parallel()
	dir := newRepoWithPlansGitignore(t, "*\n!.gitignore\n")
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	code, stdout, stderr := runPlanCode(e, "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if strings.Contains(stdout, "plans/.gitignore") {
		t.Errorf("stdout = %q, want plans/.gitignore left out", stdout)
	}
	if got := readFile(t, filepath.Join(dir, "plans", ".gitignore")); got != "*\n!.gitignore\n" {
		t.Errorf("plans/.gitignore = %q, want it as it was", got)
	}
	writeFile(t, filepath.Join(dir, "plans", "14.md"), "# Plan\n")
	if got := mustGit(t, dir, "status", "--porcelain"); got != "" {
		t.Errorf("git status = %q, want a clean tree", got)
	}
}

func TestPlanStopsWhenGitignoreFails(t *testing.T) {
	t.Parallel()
	dir, _ := newOriginRepo(t)
	e := testEnv(t, dir)
	writeFile(t, filepath.Join(dir, "plans"), "a file in place of the folder\n")
	argvs := fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 1 || stderr == "" {
		t.Fatalf("exit code = %d, stderr = %q, want 1 and an error", code, stderr)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
}

func TestPlanTmux(t *testing.T) {
	tests := []struct {
		name, golden string
		tmux         string
		haveSession  bool
		attach       bool
	}{
		{"inside tmux", "plan-tmux-inside", "/tmp/tmux-1000/default,1,0", false, false},
		{"outside tmux without a session", "plan-tmux-new-session", "", false, true},
		{"outside tmux with a session", "plan-tmux-existing-session", "", true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := newStartRepo(t)
			e := testEnv(t, dir)
			t.Setenv("TMUX", tt.tmux)
			argvs := fakeStart(t, e, "linux")
			fakeRunnerOf(t, e).haveSession = tt.haveSession
			code, stdout, stderr := runPlanCode(e, "12", "14")
			if code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			assertGolden(t, tt.golden, formatArgvs(t, e, *argvs))
			repo := filepath.Base(dir)
			want := "started " + repo + "/12 (plan): plan 12\nstarted " + repo + "/14 (plan): plan 14\n"
			if tt.attach {
				want += "to see the sessions, run: tmux attach -t bot-sessions\n"
			}
			if stdout != want {
				t.Errorf("stdout = %q, want %q", stdout, want)
			}
		})
	}
}

const optInQuestion = "Cover every Claude session in this repo? This writes .claude/settings.json and .mcp.json. [y/N] "

// planAsking runs plan for issue with the opt-in question on and input as
// the answers.
func planAsking(t *testing.T, e *env, issue, input string, flags ...string) string {
	t.Helper()
	e.askOptIn = (*env).offerOptIn
	setStdin(e, input)
	code, stdout, stderr := runPlanCode(e, append([]string{issue}, flags...)...)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	return stdout
}

func optInState(t *testing.T, dir string) (settings, declined bool) {
	t.Helper()
	_, err := os.Stat(filepath.Join(dir, ".claude", "settings.json"))
	settings = err == nil
	_, err = os.Stat(filepath.Join(dir, ".git", "bot-sessions", optInDeclined))
	return settings, err == nil
}

func TestPlanOptInYesWritesSettings(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	stdout := planAsking(t, e, "14", "y\n")
	if want := optInQuestion + claudeWrote(dir); !strings.HasPrefix(stdout, want) {
		t.Errorf("stdout = %q, want it to start with %q", stdout, want)
	}
	if settings, declined := optInState(t, dir); !settings || declined {
		t.Errorf("settings written = %v, declined = %v, want true, false", settings, declined)
	}
	if got := readFile(t, filepath.Join(dir, ".claude", "settings.json")); got != string(claude.ProjectSettings(optInHooks())) {
		t.Errorf("settings =\n%s\nwant the opt-in hooks", got)
	}
	if strings.Contains(planAsking(t, e, "16", "y\n"), optInQuestion) {
		t.Error("second plan asked again after a yes")
	}
}

func TestPlanOptInNoIsRemembered(t *testing.T) {
	t.Parallel()
	for name, input := range map[string]string{"n": "n\n", "Enter": "\n"} {
		t.Run(name, func(t *testing.T) {
			dir := newStartRepo(t)
			e := testEnv(t, dir)
			fakeStart(t, e, "windows")
			if stdout := planAsking(t, e, "14", input); !strings.HasPrefix(stdout, optInQuestion+"started ") {
				t.Errorf("stdout = %q, want the question, then the session", stdout)
			}
			if settings, declined := optInState(t, dir); settings || !declined {
				t.Errorf("settings written = %v, declined = %v, want false, true", settings, declined)
			}
			if stdout := planAsking(t, e, "16", "y\n"); strings.Contains(stdout, optInQuestion) {
				t.Errorf("second plan: stdout = %q, want no question", stdout)
			}
		})
	}
}

const codexOptInQuestion = "Cover every Codex session in this repo? This writes .codex/config.toml and .codex/hooks.json. [y/N] "

func TestPlanOptInAsksEachAgent(t *testing.T) {
	t.Parallel()
	codex := []string{"--agent", "codex"}
	for _, tc := range []struct {
		name          string
		first, second []string
		asks          string
	}{
		{"Claude Code first", nil, codex, codexOptInQuestion},
		{"Codex first", codex, nil, optInQuestion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newStartRepo(t)
			e := testEnv(t, dir)
			fakeStart(t, e, "windows")
			stdout := planAsking(t, e, "14", "n\n", tc.first...)
			if strings.Count(stdout, "Cover every") != 1 || strings.Contains(stdout, tc.asks) {
				t.Errorf("first plan: stdout = %q, want one question for the other agent", stdout)
			}
			if stdout := planAsking(t, e, "16", "n\n", tc.second...); !strings.HasPrefix(stdout, tc.asks+"started ") {
				t.Errorf("second plan: stdout = %q, want %q, then the session", stdout, tc.asks)
			}
			if stdout := planAsking(t, e, "12", "y\n", tc.second...); strings.Contains(stdout, "Cover every") {
				t.Errorf("third plan: stdout = %q, want no question after both answers", stdout)
			}
			for _, f := range []string{optInDeclined, optInDeclined + "-codex"} {
				if _, err := os.Stat(filepath.Join(dir, ".git", "bot-sessions", f)); err != nil {
					t.Errorf("%s: %v, want the no recorded", f, err)
				}
			}
			for _, f := range []string{".claude", ".codex"} {
				if _, err := os.Stat(filepath.Join(dir, f)); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("%s: %v, want it missing", f, err)
				}
			}
		})
	}
}

func TestPlanOptInSkipsQuestionForBrokenFile(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	if err := os.MkdirAll(filepath.Join(dir, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	const config = "mcp_servers = { other = { command = \"x\" } }\n"
	writeFile(t, filepath.Join(dir, ".codex", "config.toml"), config)
	stdout := planAsking(t, e, "14", "n\n", "--agent", "codex")
	if want := "Skipped the question about covering every Codex session in this repo: .codex/config.toml: couldn't add the [mcp_servers.bot_sessions] table"; !strings.HasPrefix(stdout, want) || !strings.Contains(stdout, "\nstarted ") {
		t.Errorf("stdout = %q, want %q, then the session", stdout, want)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "bot-sessions", optInDeclined+"-codex")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("decline marker: %v, want none", err)
	}
	if got := readFile(t, filepath.Join(dir, ".codex", "config.toml")); got != config {
		t.Errorf("config.toml = %q, want it left as it was", got)
	}
}

func TestPlanOptInCodexYesWritesFiles(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	stdout := planAsking(t, e, "14", "y\n", "--agent", "codex")
	if want := codexOptInQuestion + "wrote .codex/config.toml in " + dir + "; review and commit it\nwrote .codex/hooks.json in " + dir + "; review and commit it\n" + codexTrustSteps; !strings.HasPrefix(stdout, want) {
		t.Errorf("stdout = %q, want it to start with %q", stdout, want)
	}
	if strings.Contains(planAsking(t, e, "16", "y\n", "--agent", "codex"), codexOptInQuestion) {
		t.Error("second plan asked again after a yes")
	}
	if _, err := os.Stat(filepath.Join(dir, ".claude")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf(".claude: %v, want it missing", err)
	}
}

func TestPlanOptInEndOfInputRecordsNothing(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	if stdout := planAsking(t, e, "14", ""); !strings.HasPrefix(stdout, optInQuestion+"\nstarted ") {
		t.Errorf("stdout = %q, want the question, then the session", stdout)
	}
	if settings, declined := optInState(t, dir); settings || declined {
		t.Errorf("settings written = %v, declined = %v, want false, false", settings, declined)
	}
}

func TestPlanSkipsOptInQuestionWhenOptedIn(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	if _, err := writeOptIn(dir, claude.Claude{}); err != nil {
		t.Fatal(err)
	}
	if stdout := planAsking(t, e, "14", ""); strings.Contains(stdout, optInQuestion) {
		t.Errorf("stdout = %q, want no question", stdout)
	}
}

func TestPlanAll(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	setProjects(t, e, t.TempDir())
	// #12 is unplanned, #14 has a running plan session, #16 is planned, #18 is blocked,
	// #20 is a parent, and #22 lacks gh.ReadyLabel.
	e.loadRepo = func(*env, context.Context, string, string) (gh.Repo, error) {
		return gh.Repo{Name: "o/r", Issues: []gh.Issue{issue(12), issue(14), issue(16), issue(18, blockedBy(ref(12, "OPEN"))), issue(20, func(is *gh.Issue) {
			is.SubIssues.Nodes = []gh.IssueRef{ref(18, "OPEN")}
		}), issue(22, unlabeled)}}, nil
	}
	addRecord(t, e, session.Session{Issue: 14, Mode: "plan", Worktree: dir, WrapperPID: os.Getpid(), AgentPID: os.Getpid(), Started: time.Now()})
	if err := os.Remove(filepath.Join(dir, "plans", "12.md")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "plans", "16.md"), "# Plan\n")
	code, stdout, stderr := runPlanCode(e, "--all")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "started " + filepath.Base(dir) + "/12 (plan): plan 12\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if got, want := prompts(*argvs), "plan 12"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

// claudeFlags is the words between claude and --remote-control in a tab's
// command line.
func claudeFlags(argv []string) string {
	start := slices.Index(argv, claude.Program)
	end := slices.IndexFunc(argv, func(a string) bool { return strings.HasPrefix(a, "--remote-control=") })
	if start < 0 || end < start {
		return "<no claude command>"
	}
	return strings.Join(argv[start+1:end], " ")
}

func TestPlanAgentArgs(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14", "--agent", "claude", "--agent-args", "--model opus"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if code, _, stderr := runPlanCode(e, "12"); code != 0 {
		t.Fatalf("later plan: exit code = %d, stderr:\n%s", code, stderr)
	}
	if len(*argvs) != 2 {
		t.Fatalf("commands = %q, want two", *argvs)
	}
	if got, want := claudeFlags((*argvs)[0]), "--permission-mode auto --model opus"; got != want {
		t.Errorf("flags for plan 14 = %q, want %q", got, want)
	}
	if got, want := claudeFlags((*argvs)[1]), "--permission-mode auto"; got != want {
		t.Errorf("flags for the later plan 12 = %q, want %q", got, want)
	}
}

func TestPlanAgentArgsUnclosedQuote(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	code, stdout, stderr := runPlanCode(e, "14", "--agent-args", "--model 'opus")
	if want := "bot-sessions plan: --agent-args has an unclosed ' quote\n"; code != 2 || stdout != "" || !strings.HasPrefix(stderr, want) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 2, empty and %q", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 0 {
		t.Errorf("records = %+v, %v, want none", records, err)
	}
	if _, err := os.Stat(worktreeOf(t, e, 14)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("worktree for 14: %v, want it missing", err)
	}
}

func TestPlanAuto(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14", "--auto", "submit, review,merge"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	path := filepath.Join(e.dir, filepath.FromSlash(autoFile(14)))
	if got, want := readFile(t, path), "submit\nreview\nmerge\n"; got != want {
		t.Errorf("%s = %q, want %q", path, got, want)
	}
	if code, _, stderr := runPlanCode(e, "12", "--auto="); code != 0 {
		t.Fatalf("--auto=: exit code = %d, stderr:\n%s", code, stderr)
	}
	if got := readFile(t, filepath.Join(e.dir, filepath.FromSlash(autoFile(12)))); got != "" {
		t.Errorf("plans/12.auto = %q, want empty", got)
	}
	code, stdout, stderr := runPlanCode(e, "13", "--auto", "merge,status")
	if want := `bot-sessions plan: --auto: "status" isn't a command that approval asks about; use one of approve, build,`; code != 2 || stdout != "" || !strings.HasPrefix(stderr, want) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 2, empty and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(filepath.Join(e.dir, filepath.FromSlash(autoFile(13)))); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("plans/13.auto: %v, want it missing", err)
	}
	if len(*argvs) != 2 {
		t.Errorf("commands = %q, want two", *argvs)
	}
}

func TestPlanAgents(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	launches := fakeStart(t, e, "windows")
	for _, tc := range []struct {
		flags []string
		want  string
	}{
		{[]string{"--agent", "other"}, "choose claude or codex"},
		{[]string{"--agent", "codex", "--agent-args", "'x"}, "--agent-args has an unclosed"},
	} {
		code, _, stderr := runPlanCode(e, append([]string{"12", "14"}, tc.flags...)...)
		if code == 0 || !strings.Contains(stderr, tc.want) || len(*launches) != 0 {
			t.Fatalf("%q: code %d, stderr %q, launches %q", tc.flags, code, stderr, *launches)
		}
	}
	if code, _, stderr := runPlanCode(e, "12", "14", "--agent", "codex", "--agent-args", "--add-dir 'my dir'"); code != 0 || len(*launches) != 2 {
		t.Fatalf("code %d, stderr %q, launches %q", code, stderr, *launches)
	}
	for i, prompt := range []string{"plan 12", "plan 14"} {
		argv := (*launches)[i]
		start := slices.Index(argv, "codex")
		if start < 0 || !slices.Equal(argv[start:], []string{"codex", "--approve-for-me", "-c", "tui.terminal_title=[]", "--add-dir", "my dir", prompt}) {
			t.Errorf("launch = %q", argv)
		}
	}
}

func TestInvalidStoredAgent(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	tabs := fakeStart(t, e, "windows")
	draft := session.New(e.dir, 1, "draft")
	draft.Agent = "other"
	addRecord(t, e, withState(*draft, recordState{ready: true, filedIssues: []int{14}}))
	if code, _, stderr := runPlanCode(e, "14"); code == 0 || !strings.Contains(stderr, "unknown agent \"other\"; choose claude or codex") || len(*tabs) != 0 {
		t.Fatalf("stderr %q, tabs %q", stderr, *tabs)
	}
}

func TestPlanListsChangesAfterSavedPlan(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	saved := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	planSavedAt(t, dir, 12, saved)
	var since time.Time
	e.fetchChanges = func(_ *env, _, _ string, n int, at time.Time) ([]gh.Change, error) {
		since = at
		return []gh.Change{
			{Kind: "label added", At: saved.Add(time.Hour), Subject: "bug"},
			{Kind: "body edited", At: saved.Add(2 * time.Hour)},
			{Kind: "mentioned in", At: saved.Add(3 * time.Hour), Subject: "pull request #30"},
		}, nil
	}
	if code, _, stderr := runPlanCode(e, "12"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !since.Equal(saved) {
		t.Errorf("changes since %v, want %v", since, saved)
	}
	argv := (*argvs)[0]
	i := slices.Index(argv, "--prompt-file")
	if i < 0 {
		t.Fatalf("tab command = %q, want --prompt-file", argv)
	}
	assertGolden(t, "plan-changes-prompt", readFile(t, argv[i+1]))
}

func TestPlanWithoutSavedPlanSkipsChanges(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	e.fetchChanges = func(*env, string, string, int, time.Time) ([]gh.Change, error) {
		t.Error("fetchChanges ran for an issue without a saved plan")
		return nil, nil
	}
	if code, _, stderr := runPlanCode(e, "12"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "plan 12"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	if slices.Contains((*argvs)[0], "--prompt-file") {
		t.Errorf("tab command = %q, want it without --prompt-file", (*argvs)[0])
	}
}

func TestPlanOpensWhenChangesFail(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	planSavedAt(t, dir, 12, time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
	e.fetchChanges = func(*env, string, string, int, time.Time) ([]gh.Change, error) {
		return nil, errors.New("gh api graphql: HTTP 502")
	}
	code, stdout, stderr := runPlanCode(e, "12")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "#12: the first prompt lacks the changes after the saved plan, because reading them failed: gh api graphql: HTTP 502\n"; !strings.HasPrefix(stdout, want) {
		t.Errorf("stdout = %q, want it to start with %q", stdout, want)
	}
	if got, want := prompts(*argvs), "plan 12"; got != want || slices.Contains((*argvs)[0], "--prompt-file") {
		t.Errorf("prompts = %q, tab command = %q, want %q without --prompt-file", got, (*argvs)[0], want)
	}
}
