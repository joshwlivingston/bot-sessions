package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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

func TestStartFlagAfterNumbers(t *testing.T) {
	sessions := func(args ...string) string {
		t.Helper()
		dir := newStartRepo(t)
		argvs := fakeStart(t, "windows")
		if code, _, stderr := runStartCode(args...); code != 0 {
			t.Fatalf("%v: exit code = %d, stderr:\n%s", args, code, stderr)
		}
		// Each run has its own repository, and the tab names it.
		return strings.ReplaceAll(formatArgvs(t, *argvs), filepath.Base(dir)+"/", "")
	}
	before := sessions("--mode", "plan", "118")
	if after := sessions("118", "--mode", "plan"); after != before {
		t.Errorf("start 118 --mode plan opens:\n%s\nwant the same as start --mode plan 118:\n%s", after, before)
	}
}

func TestStartModeOverrides(t *testing.T) {
	for _, mode := range []string{"plan", "build"} {
		t.Run(mode, func(t *testing.T) {
			newStartRepo(t)
			argvs := fakeStart(t, "windows")
			if code, _, stderr := runStartCode("--mode", mode, "12", "14"); code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			for _, argv := range *argvs {
				if !strings.HasPrefix(argv[len(argv)-1], mode+" ") {
					t.Errorf("prompt = %q, want %s N", argv[len(argv)-1], mode)
				}
				if !strings.HasSuffix(argv[5], " ("+mode+")") {
					t.Errorf("title = %q, want mode %s", argv[5], mode)
				}
			}
			if len(*argvs) != 2 {
				t.Errorf("started %d sessions, want 2", len(*argvs))
			}
		})
	}
}

func TestStartRejectsArguments(t *testing.T) {
	const usage = "usage: bot-sessions start [--mode plan|build] [--yes] (--all | N...)\n" + numbersHelp + "\n"
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no numbers", nil, "bot-sessions start: name at least one issue or pull request number, or use --all\n" + usage},
		{"--all with numbers", []string{"--all", "12"}, "bot-sessions start: --all can't be used with numbers\n" + usage},
		{"--yes without --all", []string{"--yes", "12"}, "bot-sessions start: --yes needs --all\n" + usage},
		{"not a number", []string{"abc"}, "bot-sessions start: \"abc\" is not an issue or pull request number\n"},
		{"zero", []string{"12", "0"}, "bot-sessions start: \"0\" is not an issue or pull request number\n"},
		{"unknown mode", []string{"--mode", "unknown", "12"}, "bot-sessions start: --mode is \"unknown\"; use plan or build\n"},
		{"execute mode", []string{"--mode", "execute", "12"}, "bot-sessions start: --mode is \"execute\"; use plan or build\n"},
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

func TestStartSkipsRepeatedIssues(t *testing.T) {
	newStartRepo(t)
	argvs := fakeStart(t, "windows")
	if code, _, stderr := runStartCode("12", "14", "12"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	var prompts []string
	for _, argv := range *argvs {
		prompts = append(prompts, argv[len(argv)-1])
	}
	if got, want := strings.Join(prompts, ", "), "build 12, plan 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

func TestStartStalePlan(t *testing.T) {
	tests := []struct {
		name      string
		mode      []string
		changed   time.Duration
		want      string
		wantCalls string
	}{
		{"issue changed after the plan", nil, time.Hour, "plan 12", "[[12]]"},
		{"issue changed before the plan", nil, -time.Hour, "build 12", "[[12]]"},
		{"mode build on a stale plan", []string{"--mode", "build"}, time.Hour, "build 12", "[]"},
		{"mode plan on a current plan", []string{"--mode", "plan"}, -time.Hour, "plan 12", "[]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newStartRepo(t)
			argvs := fakeStart(t, "windows")
			calls := setChanged(t, time.Now().Add(tt.changed), nil)
			if code, _, stderr := runStartCode(append(tt.mode, "12")...); code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			if got, want := prompts(*argvs), tt.want; got != want {
				t.Errorf("prompts = %q, want %q", got, want)
			}
			mode := strings.Fields(tt.want)[0]
			if title := (*argvs)[0][5]; !strings.HasSuffix(title, " ("+mode+")") {
				t.Errorf("title = %q, want mode %s", title, mode)
			}
			if got := fmt.Sprint(*calls); got != tt.wantCalls {
				t.Errorf("fetchChanged calls = %s, want %s", got, tt.wantCalls)
			}
		})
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

func TestStartAllWithMode(t *testing.T) {
	newStartRepo(t)
	argvs := fakeStart(t, "windows")
	setStartAllRepo(t)
	if code, _, stderr := runStartCode("--mode", "plan", "--all"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "plan 12, plan 14, plan 17"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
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
