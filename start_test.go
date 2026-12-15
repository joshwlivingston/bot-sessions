package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

// fakeRunner records the command lines that would open each window instead
// of running them. It finds and ends real processes.
type fakeRunner struct {
	runner.Terminal
	argvs *[][]string
	// haveSession is whether the detached tmux session exists.
	haveSession bool
	// fail returns the error of a command line, or nil when it opens.
	fail func(argv []string) error
}

func (f *fakeRunner) Open(windows []runner.Window, opened func(i int)) (string, error) {
	argvs, attach := runner.Commands(f.GOOS, os.Getenv("TMUX") != "", f.haveSession, windows)
	for i, argv := range argvs {
		*f.argvs = append(*f.argvs, argv)
		if f.fail != nil {
			if err := f.fail(argv); err != nil {
				return "", fmt.Errorf("%s: %v", argv[0], err)
			}
		}
		opened(i)
	}
	return attach, nil
}

// fakeRunnerOf returns the fakeRunner that fakeStart installed.
func fakeRunnerOf(t *testing.T) *fakeRunner {
	t.Helper()
	f, ok := newRunner().(*fakeRunner)
	if !ok {
		t.Fatal("fakeStart has not run")
	}
	return f
}

// fakeStart makes start record each command instead of running it. Every
// tool is installed, gh is signed in, and roborev reviews the repository in
// the working directory.
func fakeStart(t *testing.T, system string) *[][]string {
	t.Helper()
	var argvs [][]string
	oldGOOS, oldLookPath, oldVersion, oldAuth, oldRunner, oldSelf, oldBinaries, oldFetch, oldChanged, oldAsk := goos, lookPath, toolVersion, ghAuth, newRunner, selfPath, pathBinaries, fetchNumbers, fetchChanged, askOptIn
	t.Cleanup(func() {
		goos, lookPath, toolVersion, ghAuth, newRunner, selfPath, pathBinaries, fetchNumbers, fetchChanged, askOptIn = oldGOOS, oldLookPath, oldVersion, oldAuth, oldRunner, oldSelf, oldBinaries, oldFetch, oldChanged, oldAsk
	})
	// The opt-in question has its own tests.
	askOptIn = func(string, io.Writer) error { return nil }
	// Every number names an issue.
	fetchNumbers = func(string, string, []int) (map[int][]int, error) { return map[int][]int{}, nil }
	// Every issue last changed before its plan was saved.
	fetchChanged = func(string, string, []int) (map[int]time.Time, error) { return map[int]time.Time{}, nil }
	pathBinaries = func(name string) []string { return []string{filepath.Join("bin", name)} }
	selfPath = func() (string, error) { return "bot-sessions", nil }
	writeRoborevHook(t, ".git/hooks")
	goos = system
	lookPath = func(file string) (string, error) { return file, nil }
	toolVersion, ghAuth = fakeVersions, ghSignedIn
	fake := &fakeRunner{Terminal: runner.Terminal{GOOS: system, Interrupt: interrupt}, argvs: &argvs}
	newRunner = func() runner.Runner { return fake }
	return &argvs
}

func runStartCode(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"start"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// formatArgvs shows one argument per line and a blank line between commands.
// The repository root becomes <root> so snapshots match on every machine.
func formatArgvs(t *testing.T, argvs [][]string) string {
	t.Helper()
	root, err := git.Root("")
	if err != nil {
		t.Fatal(err)
	}
	worktrees := filepath.Join(filepath.FromSlash(root), ".claude", "worktrees") + string(filepath.Separator)
	var b strings.Builder
	for i, argv := range argvs {
		if i > 0 {
			b.WriteString("\n")
		}
		for _, a := range argv {
			a = strings.ReplaceAll(a, worktrees, "<worktrees>/")
			b.WriteString(strings.ReplaceAll(a, filepath.FromSlash(root), "<root>") + "\n")
		}
	}
	return b.String()
}

func commitAll(t *testing.T, dir, message string) {
	t.Helper()
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--allow-empty", "-qm", message)
}

// addOrigin commits everything in dir and pushes it to a new bare
// repository, which becomes origin with main as its default branch.
func addOrigin(t *testing.T, dir string) string {
	t.Helper()
	origin := t.TempDir()
	mustGit(t, origin, "init", "-q", "--bare", "-b", "main")
	commitAll(t, dir, "init")
	mustGit(t, dir, "remote", "add", "origin", origin)
	mustGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/main")
	mustGit(t, dir, "remote", "set-head", "origin", "main")
	return origin
}

// newStartRepo is an adopted repository with a plan for issue 12 and none
// for 14, and an origin. It already ignores the plan and worktree folders.
func newStartRepo(t *testing.T) string {
	t.Helper()
	dir := newRepo(t)
	writeFile(t, filepath.Join(dir, ".gitignore"), "/plans/\n/.claude/worktrees/\n")
	addOrigin(t, dir)
	if err := os.MkdirAll(filepath.Join(dir, "plans"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "plans", "12.md"), "# Plan\n")
	return dir
}

func TestStartMissingSetup(t *testing.T) {
	t.Run("no wt", func(t *testing.T) {
		newStartRepo(t)
		argvs := fakeStart(t, "windows")
		lookPath = func(file string) (string, error) {
			if file == "wt" {
				return "", errors.New("not found")
			}
			return file, nil
		}
		code, _, stderr := runStartCode("12")
		if want := "bot-sessions start: wt is not installed; install it with: winget install --id Microsoft.WindowsTerminal -e\n"; code != 1 || stderr != want {
			t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
		}
		if len(*argvs) != 0 {
			t.Errorf("commands = %q, want none", *argvs)
		}
	})
}

func TestStartRejectsArguments(t *testing.T) {
	const usage = "usage: " + startSynopsis + "\n"
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no numbers", nil, "bot-sessions start: name at least one issue number or draft label, or use --all\n" + usage},
		{"--all with numbers", []string{"--all", "12"}, "bot-sessions start: --all can't be used with numbers\n" + usage},
		{"--all with --mode", []string{"--all", "--mode", "plan"}, "bot-sessions start: --all can't be used with --mode\n" + usage},
		{"--yes without --all", []string{"--yes", "12"}, "bot-sessions start: --yes needs --all\n" + usage},
		{"not a number", []string{"abc"}, "bot-sessions start: \"abc\" is neither an issue number nor a draft label such as draft-1\n" + usage},
		{"zero", []string{"12", "0"}, "bot-sessions start: \"0\" is neither an issue number nor a draft label such as draft-1\n" + usage},
		{"unknown mode", []string{"--mode", "ship", "12"}, "bot-sessions start: --mode is \"ship\"; use plan, build, review, merge or end\n" + usage},
		{"mode with a draft label", []string{"--mode", "plan", "draft-1"}, "bot-sessions start: --mode can't be used with a draft label\n" + usage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newStartRepo(t)
			argvs := fakeStart(t, "windows")
			code, stdout, stderr := runStartCode(tt.args...)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2", code)
			}
			if stderr != tt.want {
				t.Errorf("stderr = %q, want %q", stderr, tt.want)
			}
			if stdout != "" || len(*argvs) != 0 {
				t.Errorf("stdout = %q, commands = %q, want neither", stdout, *argvs)
			}
		})
	}
}

func TestNextStep(t *testing.T) {
	plan := sessionRecord{Issue: 12, Mode: "plan"}
	build := sessionRecord{Issue: 12, Mode: "build"}
	readyBuild := sessionRecord{Issue: 12, Mode: "build", Ready: true}
	review := sessionRecord{Issue: 12, Mode: "review"}
	tests := []struct {
		name string
		f    stageFacts
		want step
	}{
		{"closed with a session", stageFacts{records: []sessionRecord{review}}, step{args: []string{"end", "12"}}},
		{"closed", stageFacts{}, step{note: "#12 is done"}},
		{"review passed", stageFacts{open: true, openPRs: []int{30}, reviewPassed: true, records: []sessionRecord{review}}, step{args: []string{"merge", "12"}}},
		{"review not passed", stageFacts{open: true, openPRs: []int{30}}, step{args: []string{"review", "12"}}},
		{"two pull requests", stageFacts{open: true, openPRs: []int{30, 31}, reviewPassed: true}, step{args: []string{"review", "12"}}},
		{"ready build session", stageFacts{open: true, records: []sessionRecord{readyBuild}}, step{args: []string{"review", "12"}}},
		{"working review session", stageFacts{open: true, openPRs: []int{30}, records: []sessionRecord{review}}, step{note: "#12's review session is still in progress"}},
		{"plan approved", stageFacts{open: true, records: []sessionRecord{plan}, planReady: true}, step{args: []string{"build", "12"}}},
		{"plan unapproved", stageFacts{open: true, records: []sessionRecord{plan}}, step{note: "#12's plan session is still in progress"}},
		{"working build session", stageFacts{open: true, records: []sessionRecord{build}}, step{note: "#12's build session is still in progress"}},
		{"blocked", stageFacts{open: true, blockers: []string{"#5", "o/x#3"}}, step{note: "#12 is blocked by #5, o/x#3"}},
		{"parent", stageFacts{open: true, subs: []int{8, 9}}, step{note: "#12 has open sub-issues: #8, #9"}},
		{"ready to plan", stageFacts{open: true}, step{args: []string{"plan", "12"}}},
	}
	for _, tt := range tests {
		if got := nextStep(12, tt.f); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: nextStep = %+v, want %+v", tt.name, got, tt.want)
		}
	}
}

var (
	openIssue   = gh.MergeTarget{State: "OPEN"}
	closedIssue = gh.MergeTarget{State: "CLOSED"}
)

// setStages makes GitHub report targets for the numbers, issues as the
// open issues of o/r, and each pull request in passed as one whose branch
// review passed.
func setStages(t *testing.T, targets map[int]gh.MergeTarget, issues []gh.Issue, passed ...int) {
	t.Helper()
	stubGhRepo(t)
	oldFetch, oldLoad, oldPassed := fetchMergeTargets, loadRepo, branchReviewPassed
	t.Cleanup(func() { fetchMergeTargets, loadRepo, branchReviewPassed = oldFetch, oldLoad, oldPassed })
	fetchMergeTargets = func(string, string, []int) (map[int]gh.MergeTarget, error) { return targets, nil }
	loadRepo = func(context.Context, string, string) (gh.Repo, error) {
		return gh.Repo{Name: "o/r", Issues: issues}, nil
	}
	branchReviewPassed = func(_, _ string, pr int) bool { return slices.Contains(passed, pr) }
}

// recordCommands makes start record each command instead of running it.
// A command whose words are in failing fails.
func recordCommands(t *testing.T, failing ...string) *[]string {
	t.Helper()
	old := runCommand
	t.Cleanup(func() { runCommand = old })
	var ran []string
	runCommand = func(args []string, _, _ io.Writer) error {
		words := strings.Join(args, " ")
		ran = append(ran, words)
		if slices.Contains(failing, words) {
			return errors.New("boom")
		}
		return nil
	}
	return &ran
}

func TestStartRunsEachIssuesNextStep(t *testing.T) {
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	setStages(t, map[int]gh.MergeTarget{
		12: openIssue,
		14: closedIssue,
		16: {State: "OPEN", OpenPRs: []int{30}},
		18: openIssue,
		20: closedIssue,
	}, []gh.Issue{issue(12), issue(16), issue(18, blockedBy(ref(12, "OPEN")))}, 30)
	addRecord(t, sessionRecord{Issue: 20, Mode: "review", Worktree: filepath.Join(dir, "wt-20")})
	ran := recordCommands(t)
	code, stdout, stderr := runStartCode("12", "14", "16", "18", "20", "12")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "bot-sessions plan 12\n#14 is done\nbot-sessions merge 16\n#18 is blocked by #12\nbot-sessions end 20\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if want := []string{"plan 12", "merge 16", "end 20"}; !slices.Equal(*ran, want) {
		t.Errorf("commands = %q, want %q", *ran, want)
	}
}

func TestStartRejectsNumbersThatArentIssues(t *testing.T) {
	newStartRepo(t)
	fakeStart(t, "windows")
	setStages(t, map[int]gh.MergeTarget{12: openIssue, 20: {IsPR: true, State: "OPEN"}}, []gh.Issue{issue(12)})
	ran := recordCommands(t)
	const pr, missing = "bot-sessions start: #20 isn't an issue in o/r\n", "bot-sessions start: #99 isn't an issue in o/r\n"
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"20"}, pr},
		{[]string{"99"}, missing},
		{[]string{"12", "20", "99"}, pr + missing},
	} {
		code, stdout, stderr := runStartCode(tt.args...)
		if code != 1 || stdout != "" || stderr != tt.want {
			t.Errorf("start %v: exit code = %d, stdout = %q, stderr = %q, want 1, none and %q", tt.args, code, stdout, stderr, tt.want)
		}
	}
	if len(*ran) != 0 {
		t.Errorf("commands = %q, want none", *ran)
	}
	if code, stdout, _ := runStartCode("12"); code != 0 || stdout != "bot-sessions plan 12\n" {
		t.Errorf("start 12: exit code = %d, stdout = %q, want 0 and the plan command", code, stdout)
	}
}

func TestStartDraftLabel(t *testing.T) {
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	ran := recordCommands(t)
	draft := sessionRecord{Mode: "draft", Worktree: filepath.Join(dir, ".claude", "worktrees", "draft-1")}
	addRecord(t, draft)
	code, stdout, stderr := runStartCode("draft-1")
	if want := "draft-1's draft session is still in progress\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("working: exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := updateRecord(draft.Worktree, func(r *sessionRecord) { r.Ready, r.FiledIssues = true, []int{41, 42} }); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = runStartCode("draft-1")
	if want := "bot-sessions plan 41 42\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("ready: exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if want := []string{"plan 41 42"}; !slices.Equal(*ran, want) {
		t.Errorf("commands = %q, want %q", *ran, want)
	}
	code, stdout, stderr = runStartCode("draft-1", "draft-2")
	if want := "bot-sessions start: draft-2 has no recorded draft session\n"; code != 1 || stdout != "" || stderr != want {
		t.Errorf("missing: exit code = %d, stdout = %q, stderr = %q, want 1, none and %q", code, stdout, stderr, want)
	}
	if len(*ran) != 1 {
		t.Errorf("commands = %q, want only the first plan", *ran)
	}
}

func TestStartDryRun(t *testing.T) {
	newStartRepo(t)
	fakeStart(t, "windows")
	setStages(t, map[int]gh.MergeTarget{12: {State: "OPEN", OpenPRs: []int{30}}}, []gh.Issue{issue(12)})
	ran := recordCommands(t)
	for _, flag := range []string{"--dry-run", "-n"} {
		code, stdout, stderr := runStartCode(flag, "12")
		if code != 0 || stdout != "bot-sessions review 12\n" || stderr != "" {
			t.Errorf("%s: exit code = %d, stdout = %q, stderr = %q, want 0 and the review command", flag, code, stdout, stderr)
		}
	}
	if len(*ran) != 0 {
		t.Errorf("commands = %q, want none", *ran)
	}
}

func TestStartContinuesAfterFailedCommand(t *testing.T) {
	newStartRepo(t)
	fakeStart(t, "windows")
	setStages(t, map[int]gh.MergeTarget{12: openIssue, 14: openIssue}, []gh.Issue{issue(12), issue(14)})
	ran := recordCommands(t, "plan 12")
	code, stdout, stderr := runStartCode("12", "14")
	if want := "bot-sessions plan: boom\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if want := "bot-sessions plan 12\nbot-sessions plan 14\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if want := []string{"plan 12", "plan 14"}; !slices.Equal(*ran, want) {
		t.Errorf("commands = %q, want %q", *ran, want)
	}
}

func TestStartMode(t *testing.T) {
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	setStages(t, map[int]gh.MergeTarget{12: openIssue, 14: openIssue}, []gh.Issue{issue(12), issue(14)})
	addRecord(t, sessionRecord{Issue: 12, Mode: "build", Worktree: filepath.Join(dir, "wt-12")})
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"--mode", "merge", "12"}, "merge 12"},
		{[]string{"--mode", "end", "12"}, "end 12"},
		{[]string{"--mode", "review", "12"}, "restart --mode review 12"},
		{[]string{"12", "--mode", "plan"}, "restart --mode plan 12"},
		{[]string{"-m", "build", "14"}, "build 14"},
	}
	for _, tt := range tests {
		ran := recordCommands(t)
		code, stdout, stderr := runStartCode(tt.args...)
		if code != 0 || stdout != "bot-sessions "+tt.want+"\n" || stderr != "" {
			t.Errorf("start %v: exit code = %d, stdout = %q, stderr = %q, want 0 and bot-sessions %s", tt.args, code, stdout, stderr, tt.want)
		}
		if want := []string{tt.want}; !slices.Equal(*ran, want) {
			t.Errorf("start %v: commands = %q, want %q", tt.args, *ran, want)
		}
	}
}

func TestDashCStartPrintsCommandWithDashC(t *testing.T) {
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	setStages(t, map[int]gh.MergeTarget{12: openIssue}, []gh.Issue{issue(12)})
	recordCommands(t)
	code, stdout, stderr := runFrom(t, t.TempDir(), "-C", dir, "start", "12")
	if want := "bot-sessions -C " + shellQuote(dir) + " plan 12\n"; code != 0 || stdout != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
}

// newStartWorktree is an adopted repository with a linked worktree at wt, the
// working directory. It returns the main and linked worktrees and the
// commands that start records, as fakeStart does.
func newStartWorktree(t *testing.T) (string, string, *[][]string) {
	t.Helper()
	dir := newRepo(t)
	addOrigin(t, dir)
	wt := filepath.Join(dir, "wt")
	mustGit(t, dir, "worktree", "add", "-q", wt)
	worktrees, err := git.WorktreePaths("")
	if err != nil || len(worktrees) != 2 {
		t.Fatalf("git.WorktreePaths = %v, %v", worktrees, err)
	}
	// fakeStart writes the hook under .git, which is a file in a linked worktree.
	argvs := fakeStart(t, "windows")
	t.Chdir(wt)
	return filepath.FromSlash(worktrees[0]), filepath.FromSlash(worktrees[1]), argvs
}

// newBareLayout is a bare clone of an adopted repository, with a worktree on
// main and a second worktree on another branch, the working directory. It
// returns both worktrees as Git prints them and the commands that start
// records, as fakeStart does.
func newBareLayout(t *testing.T) (string, string, *[][]string) {
	t.Helper()
	src := newRepo(t)
	origin := addOrigin(t, src)
	argvs := fakeStart(t, "windows")
	bare := filepath.Join(t.TempDir(), "repo.git")
	mustGit(t, src, "clone", "-q", "--bare", origin, bare)
	mustGit(t, bare, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	writeRoborevHook(t, filepath.Join(bare, "hooks"))
	mainWT := filepath.Join(filepath.Dir(bare), "main")
	other := filepath.Join(filepath.Dir(bare), "other")
	mustGit(t, bare, "worktree", "add", "-q", mainWT, "main")
	mustGit(t, bare, "worktree", "add", "-q", "-b", "feature", other)
	t.Chdir(other)
	return strings.TrimSpace(mustGit(t, mainWT, "rev-parse", "--show-toplevel")),
		strings.TrimSpace(mustGit(t, other, "rev-parse", "--show-toplevel")), argvs
}

func TestWorktreePathsBareRepository(t *testing.T) {
	mainWT, other, _ := newBareLayout(t)
	got, err := git.WorktreePaths("")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{mainWT, other}; !slices.Equal(got, want) {
		t.Errorf("git.WorktreePaths = %q, want %q", got, want)
	}
}

func TestWorktreePathsBareRepositoryWithoutDefaultBranch(t *testing.T) {
	mainWT, other, _ := newBareLayout(t)
	mustGit(t, other, "worktree", "remove", mainWT)
	got, err := git.WorktreePaths("")
	if want := "bare repository: check out main in a worktree to hold the plan files"; err == nil || err.Error() != want {
		t.Errorf("git.WorktreePaths = %q, %v, want error %q", got, err, want)
	}
}

// setStartAllRepo makes GitHub list these issues for newStartRepo: #12 and
// #14 are ready, #15 is blocked by #14, #16 is a parent of ready #17, and #18
// has an open PR.
func setStartAllRepo(t *testing.T) {
	t.Helper()
	setRepo(t, []gh.Issue{
		issue(12),
		issue(14),
		issue(15, blockedBy(ref(14, "OPEN"))),
		issue(16, subIssues(ref(17, "OPEN"))),
		issue(17, parentOf(16)),
		issue(18),
	}, []gh.PR{{Number: 30, ClosingIssuesReferences: gh.RefList{Nodes: []gh.IssueRef{ref(18, "OPEN")}}}})
}

func prompts(argvs [][]string) string {
	var p []string
	for _, argv := range argvs {
		p = append(p, argv[len(argv)-1])
	}
	return strings.Join(p, ", ")
}

func TestStartAll(t *testing.T) {
	dir := newStartRepo(t)
	argvs := fakeStart(t, "windows")
	setStartAllRepo(t)
	code, stdout, stderr := runStartCode("--all")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "build 12, plan 14, plan 17"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	repo := filepath.Base(dir)
	want := "started " + repo + "/12 (build): build 12\nstarted " + repo + "/14 (plan): plan 14\nstarted " + repo + "/17 (plan): plan 17\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestStartAllStalePlan(t *testing.T) {
	newStartRepo(t)
	argvs := fakeStart(t, "windows")
	changed := time.Now().Add(time.Hour)
	setRepo(t, []gh.Issue{issue(12, func(is *gh.Issue) { is.UpdatedAt = changed }), issue(14)}, nil)
	setChanged(t, changed, nil)
	if code, _, stderr := runStartCode("--all"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "plan 12, plan 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

func TestStartAllSkipsRecordedSessions(t *testing.T) {
	dir := newStartRepo(t)
	argvs := fakeStart(t, "windows")
	setStartAllRepo(t)
	addRecord(t, sessionRecord{Issue: 12, Mode: "plan", Worktree: worktreeOf(t, 12)})
	addRecord(t, sessionRecord{Issue: 14, Mode: "plan", Worktree: worktreeOf(t, 14)})
	addRecord(t, sessionRecord{Issue: 17, Mode: "execute", Worktree: worktreeOf(t, 17)})
	code, stdout, stderr := runStartCode("--all")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "plan 17"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	const skip = " session; end it or run bot-sessions prune\n"
	want := "skipping #12: it has a plan" + skip + "skipping #14: it has a plan" + skip + "started " + filepath.Base(dir) + "/17 (plan): plan 17\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestDashCStartAllSkipsRecordedSessions(t *testing.T) {
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	setStartAllRepo(t)
	addRecord(t, sessionRecord{Issue: 12, Mode: "plan", Worktree: worktreeOf(t, 12)})
	code, stdout, stderr := runFrom(t, t.TempDir(), "-C", dir, "start", "--all")
	want := "skipping #12: it has a plan session; end it or run bot-sessions -C " + shellQuote(dir) + " prune\n"
	if code != 0 || !strings.HasPrefix(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
}

func TestStartAllNothingReady(t *testing.T) {
	newStartRepo(t)
	argvs := fakeStart(t, "windows")
	setRepo(t, []gh.Issue{
		issue(12, blockedBy(ref(14, "OPEN"))),
		issue(14, blockedBy(refIn("o/other", 1, "OPEN"))),
	}, nil)
	code, stdout, stderr := runStartCode("--all")
	if code != 0 || stdout != "no issue is ready\n" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, "no issue is ready\n")
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
}

func TestStartHelp(t *testing.T) {
	// Help wins over --yes, which needs --all.
	code, stdout, stderr := runStartCode("--yes", "-h")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q, want 0 and none", code, stderr)
	}
	assertGolden(t, "help-start", stdout)
}

func TestStartAllAsksAboveFive(t *testing.T) {
	six := []gh.Issue{issue(12), issue(14), issue(15), issue(16), issue(17), issue(18)}
	const list = "#12 build\n#14 plan\n#15 plan\n#16 plan\n#17 plan\n#18 plan\n"
	const question = "Start 6 sessions? [y/N] "
	tests := []struct {
		name, input string
		args        []string
		started     int
		wantPrefix  string
	}{
		{"no", "n\n", []string{"--all"}, 0, list + question + "started no session\n"},
		{"empty input", "", []string{"--all"}, 0, list + question + "started no session\n"},
		{"yes", "y\n", []string{"--all"}, 6, list + question + "started "},
		{"--yes", "", []string{"--yes", "--all"}, 6, "started "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newStartRepo(t)
			argvs := fakeStart(t, "windows")
			setRepo(t, six, nil)
			setStdin(t, tt.input)
			code, stdout, stderr := runStartCode(tt.args...)
			if code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			if len(*argvs) != tt.started {
				t.Errorf("started %d sessions, want %d", len(*argvs), tt.started)
			}
			if !strings.HasPrefix(stdout, tt.wantPrefix) {
				t.Errorf("stdout = %q, want it to start with %q", stdout, tt.wantPrefix)
			}
			if tt.started == 0 && stdout != tt.wantPrefix {
				t.Errorf("stdout = %q, want %q", stdout, tt.wantPrefix)
			}
		})
	}
}

func TestStartAllFiveWithoutAsking(t *testing.T) {
	newStartRepo(t)
	argvs := fakeStart(t, "windows")
	setRepo(t, []gh.Issue{issue(12), issue(14), issue(15), issue(16), issue(17)}, nil)
	setStdin(t, "")
	code, stdout, stderr := runStartCode("--all")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if len(*argvs) != 5 || strings.Contains(stdout, "[y/N]") {
		t.Errorf("started %d sessions, stdout = %q, want 5 and no question", len(*argvs), stdout)
	}
}

func TestStartAllYesSkipsOptInQuestion(t *testing.T) {
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	askOptIn = offerOptIn
	setRepo(t, []gh.Issue{issue(12), issue(14), issue(15), issue(16), issue(17), issue(18)}, nil)
	setStdin(t, "")
	code, stdout, stderr := runStartCode("--yes", "--all")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if strings.Contains(stdout, optInQuestion) {
		t.Errorf("stdout = %q, want no question", stdout)
	}
	if settings, declined := optInState(t, dir); settings || declined {
		t.Errorf("settings written = %v, declined = %v, want false, false", settings, declined)
	}
}

func TestStartAllOptInQuestionGetsTheSecondAnswer(t *testing.T) {
	dir := newStartRepo(t)
	argvs := fakeStart(t, "windows")
	askOptIn = offerOptIn
	setRepo(t, []gh.Issue{issue(12), issue(14), issue(15), issue(16), issue(17), issue(18)}, nil)
	setStdin(t, "y\nn\n")
	code, stdout, stderr := runStartCode("--all")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if len(*argvs) != 6 || !strings.Contains(stdout, "[y/N] "+optInQuestion+"started ") {
		t.Errorf("started %d sessions, stdout = %q, want 6 after both questions", len(*argvs), stdout)
	}
	if settings, declined := optInState(t, dir); settings || !declined {
		t.Errorf("settings written = %v, declined = %v, want false, true", settings, declined)
	}
}
