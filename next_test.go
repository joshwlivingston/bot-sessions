package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// fakeRunner records the tmux command line that would start each session
// instead of running it. It keeps each multiplexer session in a file in the
// sessions folder, so a bot-sessions that a test runs in another process
// shares them. It finds and ends real processes.
type fakeRunner struct {
	runner.Multiplexer
	argvs *[][]string
	// fail returns the error of a command line, or nil when it starts.
	fail func(argv []string) error
	// run stands in for the wrapper in each session that starts, and may be
	// nil.
	run func(spec runner.Spec)
	// kill runs before each Kill, and may be nil.
	kill func(name string)
	// file is the file that holds the sessions.
	file func() (string, error)
	// killWait is how long End waits for a process to end.
	killWait func() time.Duration
	// listErr, when set, is the error of every List, and attachErr of
	// every Attach.
	listErr, attachErr error
	capture            func(string) (string, error)
	sendErr            error
	mu                 sync.Mutex
	// calls records the Interrupt, Kill and Attach calls, such as
	// "kill app#12".
	calls []string
}

// newFakeRunner keeps its sessions in e's sessions folder.
func newFakeRunner(e *env) *fakeRunner {
	argvs := [][]string{}
	return &fakeRunner{
		argvs: &argvs,
		file: func() (string, error) {
			dir, err := e.sessionsDir(e)
			return filepath.Join(dir, "fake-multiplexer.json"), err
		},
		killWait: func() time.Duration { return e.killWait },
	}
}

func (f *fakeRunner) End(pid int, started time.Time) error {
	return runner.Multiplexer{KillWait: f.killWait()}.End(pid, started)
}

// update passes the sessions to change under the file's lock, and saves
// what change returns.
func (f *fakeRunner) update(change func([]runner.Info) []runner.Info) error {
	path, err := f.file()
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Dir(path)); errors.Is(err, fs.ErrNotExist) {
		// A missing folder holds no sessions, and a read leaves it missing.
		if change == nil {
			return nil
		}
		if infos := change(nil); infos == nil {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var unlock func()
	for deadline := time.Now().Add(lockTimeout); ; {
		var busy bool
		if unlock, busy, err = tryLock(path + ".lock"); !busy {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s.lock stays locked", path)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	defer unlock()
	var infos []runner.Info
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &infos)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if change == nil {
		return nil
	}
	data, err = json.Marshal(change(infos))
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Dir(path), filepath.Base(path), data)
}

// read returns every session.
func (f *fakeRunner) read() ([]runner.Info, error) {
	var all []runner.Info
	err := f.update(func(infos []runner.Info) []runner.Info { all = infos; return infos })
	return all, err
}

// all returns every session.
func (f *fakeRunner) all(t *testing.T) []runner.Info {
	t.Helper()
	all, err := f.read()
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// add adds sessions.
func (f *fakeRunner) add(t *testing.T, sessions ...runner.Info) {
	t.Helper()
	if err := f.update(func(infos []runner.Info) []runner.Info { return append(infos, sessions...) }); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeRunner) Start(spec runner.Spec) error {
	argv := append([]string{"tmux", "new-session", "-d", "-s", spec.Name, "-c", spec.Dir, "--"}, spec.Argv...)
	*f.argvs = append(*f.argvs, argv)
	if f.fail != nil {
		if err := f.fail(argv); err != nil {
			return fmt.Errorf("tmux: %v", err)
		}
	}
	options := map[string]string{}
	for k, v := range spec.Options {
		if v != "" {
			options[k] = v
		}
	}
	err := f.update(func(infos []runner.Info) []runner.Info {
		return append(infos, runner.Info{Name: spec.Name, Options: options})
	})
	if err != nil {
		return err
	}
	if f.run != nil {
		f.run(spec)
	}
	return nil
}

func (f *fakeRunner) List(root string) ([]runner.Info, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	infos, err := f.read()
	var listed []runner.Info
	for _, s := range infos {
		if root == "" || strings.EqualFold(filepath.Clean(s.Options[runner.RootOption]), filepath.Clean(root)) {
			listed = append(listed, s)
		}
	}
	return listed, err
}

func (f *fakeRunner) Set(name string, options map[string]string) error {
	found := false
	err := f.update(func(infos []runner.Info) []runner.Info {
		for i := range infos {
			if infos[i].Name != name {
				continue
			}
			found = true
			if infos[i].Options == nil {
				infos[i].Options = map[string]string{}
			}
			for k, v := range options {
				if v == "" {
					delete(infos[i].Options, k)
				} else {
					infos[i].Options[k] = v
				}
			}
		}
		return infos
	})
	if err == nil && !found {
		err = fmt.Errorf("tmux set-option: can't find session: %s", name)
	}
	return err
}

func (f *fakeRunner) Capture(name string) (string, error) {
	if f.capture != nil {
		return f.capture(name)
	}
	return "", nil
}

func (f *fakeRunner) Send(name string, input []byte) error {
	f.record("send " + name + " " + string(input))
	return f.sendErr
}

func (f *fakeRunner) Interrupt(name string, pid int, _ time.Time) error {
	f.record(fmt.Sprintf("interrupt %s %d", name, pid))
	return nil
}

func (f *fakeRunner) Kill(name string) error {
	f.record("kill " + name)
	if f.kill != nil {
		f.kill(name)
	}
	return f.update(func(infos []runner.Info) []runner.Info {
		return slices.DeleteFunc(infos, func(s runner.Info) bool { return s.Name == name })
	})
}

func (f *fakeRunner) Attach(name string) error {
	f.record("attach " + name)
	return f.attachErr
}

func (f *fakeRunner) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

// fakeRunnerOf returns the fakeRunner that testEnv installed.
func fakeRunnerOf(t *testing.T, e *env) *fakeRunner {
	t.Helper()
	f, ok := e.newRunner(e).(*fakeRunner)
	if !ok {
		t.Fatal("the env lacks the fake runner")
	}
	return f
}

// fakeStart makes bot-sessions record each command instead of running it. Every
// tool is installed, gh is signed in, and roborev reviews the repository in
// the working directory.
func fakeStart(t *testing.T, e *env, system string) *[][]string {
	t.Helper()
	var argvs [][]string
	// The opt-in question has its own tests.
	e.askOptIn = func(*env, string, agent.Agent, io.Writer) error { return nil }
	// Every number names an issue.
	e.fetchNumbers = func(*env, string, string, []int) (map[int][]int, error) { return map[int][]int{}, nil }
	// Every issue last changed before its plan was saved.
	e.fetchChanged = func(*env, string, string, []int) (map[int]time.Time, error) { return map[int]time.Time{}, nil }
	e.pathBinaries = func(name string) []string { return []string{filepath.Join("bin", name)} }
	e.selfPath = func() (string, error) { return "bot-sessions", nil }
	writeRoborevHook(t, filepath.Join(e.dir, ".git", "hooks"))
	e.goos = system
	e.lookPath = func(file string) (string, error) { return file, nil }
	e.toolVersion, e.ghAuth = fakeVersions, ghSignedIn
	fake := fakeRunnerOf(t, e)
	fake.argvs, fake.fail, fake.run = &argvs, nil, nil
	// The fake runner runs no wrappers, unless a test sets run.
	e.launchWait = 0
	return &argvs
}

func runNextCode(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// formatArgvs shows one argument per line and a blank line between commands.
// The repository root becomes <root>, and its parent folder <parent>, so
// snapshots match on every machine.
func formatArgvs(t *testing.T, e *env, argvs [][]string) string {
	t.Helper()
	root, err := e.git.Root(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	worktrees := filepath.Join(filepath.FromSlash(root), ".bot-sessions", "worktrees") + string(filepath.Separator)
	var b strings.Builder
	for i, argv := range argvs {
		if i > 0 {
			b.WriteString("\n")
		}
		for _, a := range argv {
			a = strings.ReplaceAll(a, worktrees, "<worktrees>/")
			a = strings.ReplaceAll(a, filepath.FromSlash(root), "<root>")
			if a == filepath.Dir(filepath.FromSlash(root)) {
				a = "<parent>"
			}
			b.WriteString(a + "\n")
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

// newOriginRepo is an empty repository after addOrigin. It returns the repository and its origin.
func newOriginRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	origin := copyOriginFixture(t, fixtures.pushed, dir)
	return dir, origin
}

// newStartRepo is an adopted repository with a plan for issue 12 and none
// for 14, and an origin. It already ignores the plan and worktree folders.
func newStartRepo(t *testing.T) string {
	t.Helper()
	dir := resolvedTempDir(t)
	copyOriginFixture(t, fixtures.start, dir)
	return dir
}

// newUnplannedRepo is newStartRepo without the fixture's saved plan for
// #12, which bot-sessions 12 would build.
func newUnplannedRepo(t *testing.T) string {
	t.Helper()
	dir := newStartRepo(t)
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(planFile(12)))); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestNextMissingSetup(t *testing.T) {
	t.Parallel()
	for system, fix := range map[string]string{
		"windows": "winget install psmux",
		"linux":   "https://github.com/tmux/tmux/wiki/Installing",
		"darwin":  "brew install tmux",
	} {
		t.Run("no tmux on "+system, func(t *testing.T) {
			e := testEnv(t, newStartRepo(t))
			argvs := fakeStart(t, e, system)
			e.lookPath = missingTool("tmux")
			// The tools are checked before GitHub is asked about the numbers.
			e.fetchNumbers = func(*env, string, string, []int) (map[int][]int, error) {
				t.Error("bot-sessions asked GitHub before it checked the tools")
				return nil, nil
			}
			code, stdout, stderr := runNextCode(e, "12")
			if want := "bot-sessions: tmux is not installed; install it with: " + fix + "\n"; code != 1 || stderr != want || stdout != "" {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1, none and %q", code, stdout, stderr, want)
			}
			if len(*argvs) != 0 {
				t.Errorf("commands = %q, want none", *argvs)
			}
		})
	}
	t.Run("usage error before the tools", func(t *testing.T) {
		e := testEnv(t, newStartRepo(t))
		fakeStart(t, e, "windows")
		e.lookPath = func(file string) (string, error) { return "", errors.New("not found") }
		code, stdout, stderr := runNextCode(e, "--mode", "plan", "draft-1")
		if want := "bot-sessions: --mode can't be used with a draft label\nusage: " + nextSynopsis + "\n"; code != 2 || stderr != want || stdout != "" {
			t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 2, none and %q", code, stdout, stderr, want)
		}
	})
}

func TestNextRejectsArguments(t *testing.T) {
	t.Parallel()
	const usage = "usage: " + nextSynopsis + "\n"
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"--all with --mode", []string{"--all", "--mode", "plan"}, "bot-sessions: --all can't be used with --mode\n" + usage},
		{"--yes without --all", []string{"--yes", "12"}, "bot-sessions: --yes needs --all\n" + usage},
		{"flag without N", []string{"--dry-run"}, "bot-sessions: name at least one issue number or range, or use --all\n" + usage},
		{"range without LAST", []string{"12", "395:"}, "bot-sessions: \"395:\" is not a range FIRST:LAST of two positive issue numbers\n" + usage},
		{"unknown mode", []string{"--mode", "ship", "12"}, "bot-sessions: --mode is \"ship\"; use plan, build, review, merge or end\n" + usage},
		{"mode with a draft label", []string{"--mode", "plan", "draft-1"}, "bot-sessions: --mode can't be used with a draft label\n" + usage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := testEnv(t, newStartRepo(t))
			argvs := fakeStart(t, e, "windows")
			code, stdout, stderr := runNextCode(e, tt.args...)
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
	t.Parallel()
	e := testEnv(t, t.TempDir())
	plan := session.Session{Issue: 12, Mode: "plan"}
	build := session.Session{Issue: 12, Mode: "build"}
	readyBuild := withState(session.Session{Issue: 12, Mode: "build"}, recordState{ready: true})
	review := session.Session{Issue: 12, Mode: "review"}
	stoppedHandOff := withState(session.Session{Issue: 12, Mode: "plan", Worktree: "wt"}, recordState{next: []string{"12"}, handOff: true})
	runningHandOff := withState(session.Session{Issue: 12, Mode: "plan", Worktree: "wt", Started: time.Now()}, recordState{next: []string{"12"}})
	closingHandOff := stoppedHandOff
	closingHandOff.ClosingPID, closingHandOff.ClosingStarted = os.Getpid(), time.Now()
	// #14's session hands off to bot-sessions 12 14.
	otherHandOff := withState(session.Session{Issue: 14, Mode: "plan", Worktree: "wt14"}, recordState{next: []string{"12", "14"}, handOff: true})
	otherRunning := withState(session.Session{Issue: 14, Mode: "plan", Worktree: "wt14", Started: time.Now()}, recordState{next: []string{"12", "14"}})
	tests := []struct {
		name string
		f    stageFacts
		want step
	}{
		{"stopped hand-off", stageFacts{open: true, records: []session.Session{stoppedHandOff}, handOffs: []session.Session{stoppedHandOff}, planReady: true}, step{args: []string{"12"}, handOff: "wt"}},
		{"running hand-off", stageFacts{open: true, records: []session.Session{runningHandOff}, handOffs: []session.Session{runningHandOff}, planReady: true}, step{note: "#12's plan session hands off to bot-sessions 12 after its turn"}},
		{"closed with a stopped hand-off", stageFacts{records: []session.Session{stoppedHandOff}, handOffs: []session.Session{stoppedHandOff}}, step{args: []string{"12"}, handOff: "wt"}},
		{"closing hand-off", stageFacts{open: true, records: []session.Session{closingHandOff}, handOffs: []session.Session{closingHandOff}}, step{note: "#12's plan session is still in progress"}},
		{"another issue's hand-off", stageFacts{open: true, handOffs: []session.Session{otherHandOff}}, step{args: []string{"12", "14"}, handOff: "wt14"}},
		{"another issue's running hand-off", stageFacts{open: true, handOffs: []session.Session{otherRunning}}, step{note: "#14's plan session hands off to bot-sessions 12 14 after its turn"}},
		{"closed with a session", stageFacts{records: []session.Session{review}}, step{args: []string{"end", "12"}}},
		{"closed", stageFacts{}, step{note: "#12 is done"}},
		{"review passed", stageFacts{open: true, openPRs: []int{30}, reviewPassed: true, records: []session.Session{review}}, step{args: []string{"merge", "12"}}},
		{"review not passed", stageFacts{open: true, openPRs: []int{30}}, step{args: []string{"review", "12"}}},
		{"two pull requests", stageFacts{open: true, openPRs: []int{30, 31}, reviewPassed: true}, step{args: []string{"review", "12"}}},
		{"ready build session", stageFacts{open: true, records: []session.Session{readyBuild}}, step{args: []string{"review", "12"}}},
		{"working review session", stageFacts{open: true, openPRs: []int{30}, records: []session.Session{review}}, step{note: "#12's review session is still in progress"}},
		{"plan approved", stageFacts{open: true, records: []session.Session{plan}, planReady: true}, step{args: []string{"build", "12"}}},
		{"plan unapproved", stageFacts{open: true, records: []session.Session{plan}}, step{note: "#12's plan session is still in progress"}},
		{"plan stale", stageFacts{open: true, records: []session.Session{plan}, planStale: true}, step{note: "#12 changed after its plan was approved; run bot-sessions restart --mode plan 12"}},
		{"working build session", stageFacts{open: true, records: []session.Session{build}}, step{note: "#12's build session is still in progress"}},
		{"blocked", stageFacts{open: true, blockers: []string{"#5", "o/x#3"}}, step{note: "#12 is blocked by #5, o/x#3"}},
		{"parent", stageFacts{open: true, subs: []int{8, 9}}, step{note: "#12 has open sub-issues: #8, #9"}},
		{"ready to plan", stageFacts{open: true, labeled: true}, step{args: []string{"plan", "12"}}},
		{"saved plan without a session", stageFacts{open: true, labeled: true, planReady: true}, step{args: []string{"build", "12"}}},
		{"stale plan without a session", stageFacts{open: true, labeled: true, planStale: true}, step{args: []string{"plan", "12"}}},
		{"unlabeled", stageFacts{open: true}, step{note: "#12 lacks the bot-sessions label; add it with bot-sessions ready 12"}},
	}
	for _, tt := range tests {
		if got := e.nextStep(12, tt.f); !reflect.DeepEqual(got, tt.want) {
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
func setStages(t *testing.T, e *env, targets map[int]gh.MergeTarget, issues []gh.Issue, passed ...int) {
	t.Helper()
	stubGhRepo(t, e)
	e.fetchMergeTargets = func(*env, string, string, []int) (map[int]gh.MergeTarget, error) { return targets, nil }
	e.loadRepo = func(*env, context.Context, string, string) (gh.Repo, error) {
		return gh.Repo{Name: "o/r", Issues: issues}, nil
	}
	e.branchReviewPassed = func(_ *env, _, _ string, pr int) bool { return slices.Contains(passed, pr) }
}

// recordCommands makes bot-sessions N record each command instead of running it.
// A command that skips the opt-in question gets " without asking" after it.
// A command whose words are in failing fails.
func recordCommands(t *testing.T, e *env, failing ...string) *[]string {
	t.Helper()
	var ran []string
	e.runCommand = func(_ *env, s step, ask bool, _, _ io.Writer) error {
		words := strings.Join(s.args, " ")
		if ask {
			ran = append(ran, words)
		} else {
			ran = append(ran, words+" without asking")
		}
		if slices.Contains(failing, words) {
			return errors.New("boom")
		}
		return nil
	}
	return &ran
}

func TestNextRunsEachIssuesNextStep(t *testing.T) {
	t.Parallel()
	dir := newUnplannedRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{
		12: openIssue,
		14: closedIssue,
		16: {State: "OPEN", OpenPRs: []int{30}},
		18: openIssue,
		20: closedIssue,
	}, []gh.Issue{issue(12), issue(16), issue(18, blockedBy(ref(12, "OPEN")))}, 30)
	addRecord(t, e, session.Session{Issue: 20, Mode: "review", Worktree: filepath.Join(dir, "wt-20")})
	ran := recordCommands(t, e)
	code, stdout, stderr := runNextCode(e, "12", "14", "16", "18", "20", "12")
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

func TestNextFetchesOnce(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue, 16: openIssue}, []gh.Issue{issue(14), issue(16)})
	origin := strings.TrimSpace(mustGit(t, dir, "remote", "get-url", "origin"))
	fakeRunnerOf(t, e).run = func(runner.Spec) {
		if err := os.RemoveAll(origin); err != nil {
			t.Error(err)
		}
	}
	if code, _, stderr := runNextCode(e, "14", "16"); code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q, want 0 and none", code, stderr)
	}
	if got, want := prompts(*argvs), "plan 14, plan 16"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}

	control := testEnv(t, newStartRepo(t))
	fakeStart(t, control, "windows")
	gone := strings.TrimSpace(mustGit(t, control.dir, "remote", "get-url", "origin"))
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runPlanCode(control, "14"); code != 1 || !strings.Contains(stderr, "git fetch origin") {
		t.Errorf("control: exit code = %d, stderr = %q, want 1 and the git fetch error", code, stderr)
	}
}

func TestNextSkipsUnlabeledIssues(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newUnplannedRepo(t))
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{12: openIssue, 14: openIssue}, []gh.Issue{issue(12), issue(14, unlabeled)})
	ran := recordCommands(t, e)
	code, stdout, stderr := runNextCode(e, "12", "14")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "bot-sessions plan 12\n#14 lacks the bot-sessions label; add it with bot-sessions ready 14\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if want := []string{"plan 12"}; !slices.Equal(*ran, want) {
		t.Errorf("commands = %q, want %q", *ran, want)
	}
}

func TestNextRange(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newUnplannedRepo(t))
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{
		12: openIssue,
		13: closedIssue,
		14: {State: "OPEN", OpenPRs: []int{30}},
		15: {IsPR: true, State: "OPEN"},
		16: openIssue,
	}, []gh.Issue{issue(12), issue(14), issue(16)}, 30)
	setRangeIssues(t, e, 12, 13, 14, 16)
	ran := recordCommands(t, e)
	code, stdout, stderr := runNextCode(e, "12:16", "13")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "bot-sessions plan 12\n#13 is done\nbot-sessions merge 14\nbot-sessions plan 16\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if want := []string{"plan 12", "merge 14", "plan 16"}; !slices.Equal(*ran, want) {
		t.Errorf("commands = %q, want %q", *ran, want)
	}
}

func TestNextLargeRange(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	targets := map[int]gh.MergeTarget{20: openIssue, 21: openIssue}
	var numbers []int
	done := ""
	for n := 20; n <= 32; n++ {
		numbers = append(numbers, n)
		if n > 21 {
			targets[n] = closedIssue
		}
		if n > 21 && n <= 30 {
			done += fmt.Sprintf("#%d is done\n", n)
		}
	}
	setStages(t, e, targets, []gh.Issue{issue(20), issue(21)})
	setRangeIssues(t, e, numbers...)
	commands := "bot-sessions plan 20\nbot-sessions plan 21\n"
	for _, tt := range []struct {
		name, arg, answer, stdout string
		ran                       []string
	}{
		{"accepted", "20:30", "y", "Continue 2 sessions? [y/N] " + commands + done, []string{"plan 20", "plan 21"}},
		{"declined", "20:30", "n", "Continue 2 sessions? [y/N] ran no command\n", nil},
		{"without a terminal", "20:30", "", commands + done, []string{"plan 20", "plan 21"}},
		{"every issue done", "22:32", "y", done + "#31 is done\n#32 is done\n", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ran := recordCommands(t, e)
			setRangeAnswer(t, e, tt.answer)
			code, stdout, stderr := runNextCode(e, tt.arg)
			if code != 0 || stderr != "" {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			if stdout != tt.stdout {
				t.Errorf("stdout = %q, want %q", stdout, tt.stdout)
			}
			if !slices.Equal(*ran, tt.ran) {
				t.Errorf("commands = %q, want %q", *ran, tt.ran)
			}
		})
	}
}

func TestNextRejectsNumbersThatArentIssues(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newUnplannedRepo(t))
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{12: openIssue, 20: {IsPR: true, State: "OPEN"}}, []gh.Issue{issue(12)})
	ran := recordCommands(t, e)
	const pr, missing = "bot-sessions: #20 isn't an issue in o/r\n", "bot-sessions: #99 isn't an issue in o/r\n"
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"20"}, pr},
		{[]string{"99"}, missing},
		{[]string{"12", "20", "99"}, pr + missing},
	} {
		code, stdout, stderr := runNextCode(e, tt.args...)
		if code != 1 || stdout != "" || stderr != tt.want {
			t.Errorf("%v: exit code = %d, stdout = %q, stderr = %q, want 1, none and %q", tt.args, code, stdout, stderr, tt.want)
		}
	}
	if len(*ran) != 0 {
		t.Errorf("commands = %q, want none", *ran)
	}
	if code, stdout, _ := runNextCode(e, "12"); code != 0 || stdout != "bot-sessions plan 12\n" {
		t.Errorf("12: exit code = %d, stdout = %q, want 0 and the plan command", code, stdout)
	}
}

func TestNextDraftLabel(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{41: openIssue, 42: openIssue}, []gh.Issue{issue(41), issue(42, blockedBy(ref(41, "OPEN")))})
	ran := recordCommands(t, e)
	draft := session.Session{Mode: "draft", Worktree: filepath.Join(dir, ".bot-sessions", "worktrees", "draft-1")}
	addRecord(t, e, draft)
	code, stdout, stderr := runNextCode(e, "draft-1")
	if want := "draft-1's draft session is still in progress\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("working: exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := e.updateRecord(draft.Worktree, func(r *session.Session) { *r = withState(*r, recordState{ready: true, filedIssues: []int{41, 42}}) }); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = runNextCode(e, "draft-1")
	if want := "bot-sessions plan 41\n#42 is blocked by #41\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("ready: exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if want := []string{"plan 41"}; !slices.Equal(*ran, want) {
		t.Errorf("commands = %q, want %q", *ran, want)
	}
	code, stdout, stderr = runNextCode(e, "draft-1", "draft-2")
	if want := "bot-sessions: draft-2 has no recorded draft session\n"; code != 1 || stdout != "" || stderr != want {
		t.Errorf("missing: exit code = %d, stdout = %q, stderr = %q, want 1, none and %q", code, stdout, stderr, want)
	}
	if len(*ran) != 1 {
		t.Errorf("commands = %q, want only the first plan", *ran)
	}
	addRecord(t, e, withState(session.Session{Mode: "draft", Worktree: filepath.Join(dir, ".bot-sessions", "worktrees", "draft-4")}, recordState{ready: true}))
	code, stdout, stderr = runNextCode(e, "draft-4")
	if want := "draft-4 filed no issue\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("unfiled: exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if len(*ran) != 1 {
		t.Errorf("commands = %q, want only the first plan", *ran)
	}
}

func TestNextStalePlan(t *testing.T) {
	t.Parallel()
	changed := time.Now().Add(-time.Hour)
	for _, tt := range []struct {
		name    string
		started time.Time
		want    string
	}{
		{"session older than the change", changed.Add(-time.Hour), "#14 changed after its plan was approved; run bot-sessions restart --mode plan 14\n"},
		{"session newer than the change", changed.Add(time.Minute), "#14's plan session is still in progress\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := newStartRepo(t)
			e := testEnv(t, dir)
			fakeStart(t, e, "windows")
			setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14, func(is *gh.Issue) { is.LastEditedAt = &changed })})
			writeApprovedDraft(t, dir, 14)
			setTime(t, filepath.Join(dir, "plans", "14.approved"), changed.Add(-time.Minute))
			addRecord(t, e, session.Session{Issue: 14, Mode: "plan", Worktree: worktreeOf(t, e, 14), Started: tt.started})
			ran := recordCommands(t, e)
			code, stdout, stderr := runNextCode(e, "14")
			if code != 0 || stdout != tt.want || stderr != "" {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, tt.want)
			}
			if len(*ran) != 0 {
				t.Errorf("commands = %q, want none", *ran)
			}
		})
	}
}

func TestNextHandsOffInsidePlanSession(t *testing.T) {
	e, dir, _, argvs := buildPlans(t, []int{14}, nil)
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14)})
	writeApprovedDraft(t, dir, 14)
	wt := worktreeOf(t, e, 14)
	t.Setenv(worktreeEnv, wt)
	code, stdout, stderr := runNextCode(e, "14")
	if want := "then bot-sessions 14 runs\n"; code != 0 || !strings.HasSuffix(stdout, want) || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0 and stdout ending in %q", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || !slices.Equal(records[0].Next(), []string{"14"}) {
		t.Fatalf("records = %+v, want the plan session with 14 as its next command", records)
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
	if code := e.run(next, &out, &errOut); code != 0 || strings.Contains(out.String(), "shown no plan") {
		t.Fatalf("%q: exit code = %d, stdout = %q, stderr:\n%s", next, code, out.String(), errOut.String())
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

func TestNextBuildsAfterPlanRecordIsGone(t *testing.T) {
	e, dir, _, argvs := buildPlans(t, []int{14}, nil)
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14)})
	writeApprovedDraft(t, dir, 14)
	wt := worktreeOf(t, e, 14)
	t.Setenv(worktreeEnv, wt)
	if code, _, stderr := runNextCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	os.Unsetenv(worktreeEnv)
	if _, err := e.updateRecord(wt, func(r *session.Session) { handOffTurn(r) }); err != nil {
		t.Fatal(err)
	}
	next, err := e.takeNext(wt)
	if err != nil {
		t.Fatal(err)
	}
	records, err := e.loadSessions()
	if err != nil || len(records) != 1 {
		t.Fatalf("records = %+v, %v, want the plan session", records, err)
	}
	if _, err := e.closeSession(dir, records[0], true, false, func(string) bool { return true }, io.Discard); err != nil {
		t.Fatal(err)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 0 {
		t.Fatalf("records = %+v, %v, want none", records, err)
	}
	var out, errOut bytes.Buffer
	if code := e.run(next, &out, &errOut); code != 0 {
		t.Fatalf("%q: exit code = %d, stdout = %q, stderr:\n%s", next, code, out.String(), errOut.String())
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

func TestNextPlansStaleSavedPlanWithoutSession(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	later := time.Now().Add(time.Hour)
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14, func(is *gh.Issue) { is.LastEditedAt = &later })})
	writeRendered(t, dir, 14, planFile(14), "Plan")
	if code, _, stderr := runNextCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "plan 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

func TestNextAgentArgs(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14)})
	if code, _, stderr := runNextCode(e, "--agent-args", "--model opus", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if len(*argvs) != 1 || prompts(*argvs) != "plan 14" {
		t.Fatalf("commands = %q, want the plan 14 tab", *argvs)
	}
	if got, want := claudeFlags((*argvs)[0]), "--permission-mode auto --model opus"; got != want {
		t.Errorf("flags = %q, want %q", got, want)
	}
}

func TestNextHandOffKeepsAgentArgs(t *testing.T) {
	e, dir, _, argvs := buildPlans(t, []int{14}, nil)
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14)})
	writeApprovedDraft(t, dir, 14)
	wt := worktreeOf(t, e, 14)
	t.Setenv(worktreeEnv, wt)
	code, stdout, stderr := runNextCode(e, "--agent-args", "--model opus", "14")
	if want := `then bot-sessions 14 --agent-args "--model opus" runs` + "\n"; code != 0 || !strings.HasSuffix(stdout, want) || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0 and stdout ending in %q", code, stdout, stderr, want)
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"14", "--agent-args", "--model opus"}; len(records) != 1 || !slices.Equal(records[0].Next(), want) {
		t.Fatalf("records = %+v, want the plan session with next command %q", records, want)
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
	if len(*argvs) != 1 || prompts(*argvs) != "build 14" || claudeFlags((*argvs)[0]) != "--permission-mode auto --model opus" {
		t.Errorf("commands = %q, want the build 14 tab with --model opus", *argvs)
	}
}

// handOffPlan records a plan session for #14 whose hand-off command is
// end 14, and whose wrapper runs when running is set and has stopped
// otherwise.
func handOffPlan(t *testing.T, running bool) (*env, string) {
	t.Helper()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14)})
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("plan: exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	pid := 0
	if running {
		pid, _ = startHelper(t, "sleep")
	}
	if _, err := e.updateRecord(wt, func(r *session.Session) {
		r.WrapperPID, r.Started = pid, time.Now().Add(-time.Hour)
		r.RecordNext([]string{"end", "14"})
		if running {
			r.Started = time.Now()
		}
	}); err != nil {
		t.Fatal(err)
	}
	return e, wt
}

func recordedNext(t *testing.T, e *env) []string {
	t.Helper()
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	var next []string
	for _, r := range records {
		next = append(next, r.Next()...)
	}
	return next
}

func TestNextRunsStoppedHandOff(t *testing.T) {
	t.Parallel()
	e, wt := handOffPlan(t, false)
	code, stdout, stderr := runNextCode(e, "14")
	if code != 0 || !strings.HasPrefix(stdout, "bot-sessions end 14\n") {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0 and the hand-off command first", code, stdout, stderr)
	}
	if _, err := os.Stat(wt); err == nil {
		t.Errorf("%s stays after end 14", wt)
	}
	if got := recordedNext(t, e); len(got) != 0 {
		t.Errorf("next = %q, want none", got)
	}
	ran := recordCommands(t, e)
	if code, stdout, stderr := runNextCode(e, "14"); code != 0 || strings.Contains(stdout, "end 14") {
		t.Errorf("again: exit code = %d, stdout = %q, stderr = %q, want 0 and no hand-off", code, stdout, stderr)
	}
	if want := []string{"plan 14"}; !slices.Equal(*ran, want) {
		t.Errorf("again: commands = %q, want %q", *ran, want)
	}
}

func TestNextReportsRunningHandOff(t *testing.T) {
	t.Parallel()
	e, _ := handOffPlan(t, true)
	ran := recordCommands(t, e)
	code, stdout, stderr := runNextCode(e, "14")
	if want := "#14's plan session hands off to bot-sessions end 14 after its turn\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if len(*ran) != 0 {
		t.Errorf("commands = %q, want none", *ran)
	}
	if got, want := recordedNext(t, e), []string{"end", "14"}; !slices.Equal(got, want) {
		t.Errorf("next = %q, want %q", got, want)
	}
}

func TestNextDryRunKeepsHandOff(t *testing.T) {
	t.Parallel()
	e, wt := handOffPlan(t, false)
	code, stdout, stderr := runNextCode(e, "--dry-run", "14")
	if want := "bot-sessions end 14\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if got, want := recordedNext(t, e), []string{"end", "14"}; !slices.Equal(got, want) {
		t.Errorf("next = %q, want %q", got, want)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("the plan worktree is gone: %v", err)
	}
}

func TestNextRunsHandOffOnceForEachSession(t *testing.T) {
	t.Parallel()
	e, _, _, _ := buildPlans(t, []int{14, 16}, []int{14, 16})
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue, 16: openIssue}, []gh.Issue{issue(14), issue(16)})
	if _, err := e.updateRecord(worktreeOf(t, e, 14), func(r *session.Session) {
		r.WrapperPID, r.Started = 0, time.Now().Add(-time.Hour)
		r.RecordNext([]string{"14", "16"})
	}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--dry-run", "14", "16"}, {"--dry-run", "--all"}} {
		code, stdout, stderr := runNextCode(e, args...)
		if want := "bot-sessions 14 16\n"; code != 0 || !strings.HasSuffix(stdout, want) || strings.Count(stdout, "bot-sessions ") != 1 {
			t.Errorf("%v: exit code = %d, stdout = %q, stderr = %q, want 0 and only %q", args, code, stdout, stderr, want)
		}
	}
}

func TestNextDryRun(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{12: {State: "OPEN", OpenPRs: []int{30}}}, []gh.Issue{issue(12)})
	ran := recordCommands(t, e)
	for _, flag := range []string{"--dry-run", "-n"} {
		code, stdout, stderr := runNextCode(e, flag, "12")
		if code != 0 || stdout != "bot-sessions review 12 --agent claude\n" || stderr != "" {
			t.Errorf("%s: exit code = %d, stdout = %q, stderr = %q, want 0 and the review command", flag, code, stdout, stderr)
		}
	}
	if len(*ran) != 0 {
		t.Errorf("commands = %q, want none", *ran)
	}
}

func TestNextDryRunPrintsAgentArgs(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{12: {State: "OPEN", OpenPRs: []int{30}}}, []gh.Issue{issue(12)})
	code, stdout, stderr := runNextCode(e, "--dry-run", "--agent-args", "--model opus", "12")
	if want := `bot-sessions review 12 --agent claude --agent-args "--model opus"` + "\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	code, stdout, stderr = runNextCode(e, "--dry-run", "--agent-args", `--append-system-prompt "be brief"`, "12")
	if want := `bot-sessions review 12 --agent claude --agent-args '--append-system-prompt "be brief"'` + "\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
}

func TestNextAuto(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newUnplannedRepo(t))
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{12: openIssue}, []gh.Issue{issue(12)})
	ran := recordCommands(t, e)
	path := filepath.Join(e.dir, filepath.FromSlash(autoFile(12)))
	if code, _, stderr := runNextCode(e, "--dry-run", "--auto", "merge", "12"); code != 0 {
		t.Fatalf("dry run: exit code = %d, stderr:\n%s", code, stderr)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("dry run: %s: %v, want it missing", path, err)
	}
	code, stdout, stderr := runNextCode(e, "--all", "--auto", "merge")
	if want := "bot-sessions: --all can't be used with --auto\n"; code != 2 || stdout != "" || !strings.HasPrefix(stderr, want) {
		t.Errorf("--all --auto: exit code = %d, stdout = %q, stderr = %q, want 2 and %q", code, stdout, stderr, want)
	}
	if code, _, stderr := runNextCode(e, "--auto", "merge,end", "12"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := readFile(t, path), "merge\nend\n"; got != want {
		t.Errorf("%s = %q, want %q", path, got, want)
	}
	if want := []string{"plan 12"}; !slices.Equal(*ran, want) {
		t.Errorf("commands = %q, want %q", *ran, want)
	}
}

func TestNextContinuesAfterFailedCommand(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newUnplannedRepo(t))
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{12: openIssue, 14: openIssue}, []gh.Issue{issue(12), issue(14)})
	ran := recordCommands(t, e, "plan 12")
	code, stdout, stderr := runNextCode(e, "12", "14")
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

func TestNextMode(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{12: openIssue, 14: openIssue}, []gh.Issue{issue(12), issue(14)})
	addRecord(t, e, session.Session{Issue: 12, Mode: "build", Worktree: filepath.Join(dir, "wt-12")})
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
		ran := recordCommands(t, e)
		code, stdout, stderr := runNextCode(e, tt.args...)
		if code != 0 || stdout != "bot-sessions "+tt.want+"\n" || stderr != "" {
			t.Errorf("%v: exit code = %d, stdout = %q, stderr = %q, want 0 and bot-sessions %s", tt.args, code, stdout, stderr, tt.want)
		}
		if want := []string{tt.want}; !slices.Equal(*ran, want) {
			t.Errorf("%v: commands = %q, want %q", tt.args, *ran, want)
		}
	}
}

func TestDashCStartPrintsCommandWithDashC(t *testing.T) {
	t.Parallel()
	dir := newUnplannedRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{12: openIssue}, []gh.Issue{issue(12)})
	recordCommands(t, e)
	code, stdout, stderr := runFrom(t, e, t.TempDir(), "-C", dir, "12")
	if want := "bot-sessions -C " + shellQuote(dir) + " plan 12\n"; code != 0 || stdout != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
}

// setStartAll gives bot-sessions --all one issue for each step: #12 to plan,
// #14 to merge, #16 to review and #20 to end, #41 that a ready draft
// session filed, and #18 and #22, which have no step. draft-2 is ready and
// filed an issue but names none, draft-3 is still working, and draft-4 and a
// release session are ready and filed nothing.
func setStartAll(t *testing.T, e *env, dir string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(planFile(12)))); err != nil {
		t.Fatal(err)
	}
	setStages(t, e, map[int]gh.MergeTarget{
		12: openIssue,
		14: {State: "OPEN", OpenPRs: []int{30}},
		16: {State: "OPEN", OpenPRs: []int{31}},
		18: openIssue,
		20: closedIssue,
		22: openIssue,
		41: openIssue,
	}, []gh.Issue{issue(12), issue(14), issue(16), issue(18, blockedBy(ref(12, "OPEN"))), issue(22), issue(41)}, 30)
	addRecord(t, e, session.Session{Issue: 20, Mode: "review", Worktree: filepath.Join(dir, "wt-20")})
	addRecord(t, e, session.Session{Issue: 22, Mode: "build", Worktree: filepath.Join(dir, "wt-22")})
	addRecord(t, e, withState(session.Session{Mode: "draft", Worktree: filepath.Join(dir, "draft-1")}, recordState{ready: true, filedIssues: []int{41}}))
	addRecord(t, e, withState(session.Session{Mode: "draft", Worktree: filepath.Join(dir, "draft-2")}, recordState{ready: true, filed: true}))
	addRecord(t, e, session.Session{Mode: "draft", Worktree: filepath.Join(dir, "draft-3")})
	addRecord(t, e, withState(session.Session{Mode: "draft", Worktree: filepath.Join(dir, "draft-4")}, recordState{ready: true}))
	addRecord(t, e, withState(session.Session{Mode: "release", Worktree: filepath.Join(dir, "release-v1.0.0")}, recordState{ready: true}))
}

const startAllList = "#18 is blocked by #12\n#22's build session is still in progress\n" +
	"draft-2 is ready, but its record names no filed issue; run bot-sessions N for each issue that it filed\n" +
	"bot-sessions plan 12\nbot-sessions merge 14\nbot-sessions review 16\nbot-sessions end 20\nbot-sessions plan 41\n"

// startAllDryRun is startAllList as --dry-run prints it, with the agent that
// each opened session uses.
const startAllDryRun = "#18 is blocked by #12\n#22's build session is still in progress\n" +
	"draft-2 is ready, but its record names no filed issue; run bot-sessions N for each issue that it filed\n" +
	"bot-sessions plan 12 --agent claude\nbot-sessions merge 14\nbot-sessions review 16 --agent claude\nbot-sessions end 20\nbot-sessions plan 41 --agent claude\n"

func TestNextAll(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, input string
		args        []string
		wantPrefix  string
		ran         []string
	}{
		{"no", "n\n", []string{"--all"}, startAllList + "Run 5 commands? [y/N] ran no command\n", nil},
		{"empty input", "", []string{"--all"}, startAllList + "Run 5 commands? [y/N] ran no command\n", nil},
		{"yes", "y\n", []string{"--all"}, startAllList + "Run 5 commands? [y/N] bot-sessions plan 12\n", []string{"plan 12", "merge 14", "review 16", "end 20", "plan 41"}},
		{"--yes", "", []string{"--yes", "--all"}, startAllList + "bot-sessions plan 12\n", []string{"plan 12 without asking", "merge 14 without asking", "review 16 without asking", "end 20 without asking", "plan 41 without asking"}},
		{"dry run", "", []string{"--all", "-n"}, startAllDryRun, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := newStartRepo(t)
			e := testEnv(t, dir)
			fakeStart(t, e, "windows")
			setStartAll(t, e, dir)
			ran := recordCommands(t, e)
			setStdin(e, tt.input)
			code, stdout, stderr := runNextCode(e, tt.args...)
			if code != 0 || stderr != "" {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			if !strings.HasPrefix(stdout, tt.wantPrefix) {
				t.Errorf("stdout = %q, want it to start with %q", stdout, tt.wantPrefix)
			}
			if tt.ran == nil && stdout != tt.wantPrefix {
				t.Errorf("stdout = %q, want %q", stdout, tt.wantPrefix)
			}
			if !slices.Equal(*ran, tt.ran) {
				t.Errorf("commands = %q, want %q", *ran, tt.ran)
			}
		})
	}
}

func TestNextAllWithoutSteps(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{12: openIssue}, []gh.Issue{issue(12, blockedBy(refIn("o/other", 1, "OPEN")))})
	ran := recordCommands(t, e)
	code, stdout, stderr := runNextCode(e, "--all")
	if want := "#12 is blocked by o/other#1\nno issue has a next step\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if len(*ran) != 0 {
		t.Errorf("commands = %q, want none", *ran)
	}
}

func TestNextAllYesSkipsOptInQuestion(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "12"); code != 0 {
		t.Fatalf("plan: exit code = %d, stderr:\n%s", code, stderr)
	}
	*argvs = nil
	pid, _ := startHelper(t, "sleep")
	setWrapper(t, e, worktreeOf(t, e, 12), pid, time.Now())
	setStages(t, e, map[int]gh.MergeTarget{12: openIssue, 14: openIssue}, []gh.Issue{issue(12), issue(14)})
	e.askOptIn = (*env).offerOptIn
	setStdin(e, "")
	code, stdout, stderr := runNextCode(e, "--yes", "--all")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if strings.Contains(stdout, optInQuestion) {
		t.Errorf("stdout = %q, want no question", stdout)
	}
	if settings, declined := optInState(t, dir); settings || declined {
		t.Errorf("settings written = %v, declined = %v, want false, false", settings, declined)
	}
	if got, want := prompts(*argvs), "build 12, plan 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

// newStartWorktree is an adopted repository with a linked worktree at wt, the
// working directory. It returns the main and linked worktrees and the
// commands that bot-sessions records, as fakeStart does.
func newStartWorktree(t *testing.T) (*env, string, string, *[][]string) {
	t.Helper()
	dir, _ := newOriginRepo(t)
	e := testEnv(t, dir)
	wt := filepath.Join(dir, "wt")
	mustGit(t, dir, "worktree", "add", "-q", wt)
	worktrees, err := e.git.WorktreePaths(e.dir)
	if err != nil || len(worktrees) != 2 {
		t.Fatalf("git.WorktreePaths = %v, %v", worktrees, err)
	}
	// fakeStart writes the hook under .git, which is a file in a linked worktree.
	argvs := fakeStart(t, e, "windows")
	e.moveTo(wt)
	return e, filepath.FromSlash(worktrees[0]), filepath.FromSlash(worktrees[1]), argvs
}

// newBareLayout is a bare clone of an adopted repository, with a worktree on
// main and a second worktree on another branch, the working directory. It
// returns both worktrees as Git prints them and the commands that bot-sessions
// records, as fakeStart does.
func newBareLayout(t *testing.T) (*env, string, string, *[][]string) {
	t.Helper()
	src, origin := newOriginRepo(t)
	e := testEnv(t, src)
	argvs := fakeStart(t, e, "windows")
	bare := filepath.Join(t.TempDir(), "repo.git")
	mustGit(t, src, "clone", "-q", "--bare", origin, bare)
	mustGit(t, bare, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	writeRoborevHook(t, filepath.Join(bare, "hooks"))
	mainWT := filepath.Join(filepath.Dir(bare), "main")
	other := filepath.Join(filepath.Dir(bare), "other")
	mustGit(t, bare, "worktree", "add", "-q", mainWT, "main")
	mustGit(t, bare, "worktree", "add", "-q", "-b", "feature", other)
	e.moveTo(other)
	return e, strings.TrimSpace(mustGit(t, mainWT, "rev-parse", "--show-toplevel")),
		strings.TrimSpace(mustGit(t, other, "rev-parse", "--show-toplevel")), argvs
}

func TestWorktreePathsBareRepository(t *testing.T) {
	t.Parallel()
	e, mainWT, other, _ := newBareLayout(t)
	got, err := e.git.WorktreePaths(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{mainWT, other}; !slices.Equal(got, want) {
		t.Errorf("git.WorktreePaths = %q, want %q", got, want)
	}
}

func TestWorktreePathsBareRepositoryWithoutDefaultBranch(t *testing.T) {
	t.Parallel()
	e, mainWT, other, _ := newBareLayout(t)
	mustGit(t, other, "worktree", "remove", mainWT)
	got, err := e.git.WorktreePaths(e.dir)
	if want := "bare repository: check out main in a worktree to hold the plan files"; err == nil || err.Error() != want {
		t.Errorf("git.WorktreePaths = %q, %v, want error %q", got, err, want)
	}
}

func prompts(argvs [][]string) string {
	var p []string
	for _, argv := range argvs {
		p = append(p, argv[len(argv)-1])
	}
	return strings.Join(p, ", ")
}

func TestNextHelp(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	// Help wins over --yes, which needs --all.
	code, stdout, stderr := runNextCode(e, "--yes", "-h")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q, want 0 and none", code, stderr)
	}
	assertGolden(t, "usage", stdout)
}

func TestNextWithoutArgumentsPrintsHelp(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	setStartAll(t, e, dir)
	ran := recordCommands(t, e)
	// A terminal would show a picker if the command took one.
	setPicker(e, "\r")
	code, stdout, stderr := runNextCode(e)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	assertGolden(t, "usage", stdout)
	if len(*ran) != 0 {
		t.Errorf("commands = %q, want none", *ran)
	}
}

// wrapperRun makes each tab that e's fake runner opens change its record
// with change, in place of a wrapper. A nil change leaves the record as it
// is, like a wrapper that never runs.
func wrapperRun(t *testing.T, e *env, wait time.Duration, change func(r *session.Session)) {
	t.Helper()
	e.launchWait = wait
	e.newRunner(e).(*fakeRunner).run = func(w runner.Spec) {
		if change == nil {
			return
		}
		if _, err := e.updateRecord(w.Dir, change); err != nil {
			t.Error(err)
		}
	}
}

// registerOnSecondTab makes the second tab that e's fake runner opens
// register the sessions of both tabs, so a wait that starts before the
// second tab opens times out.
func registerOnSecondTab(t *testing.T, e *env, wait time.Duration) {
	t.Helper()
	e.launchWait = wait
	var dirs []string
	e.newRunner(e).(*fakeRunner).run = func(w runner.Spec) {
		dirs = append(dirs, w.Dir)
		if len(dirs) != 2 {
			return
		}
		for _, dir := range dirs {
			if _, err := e.updateRecord(dir, func(r *session.Session) { r.WrapperPID, r.AgentPID, r.Started = os.Getpid(), 42, time.Now() }); err != nil {
				t.Error(err)
			}
		}
	}
}

func TestNextOpensEveryTabBeforeWaiting(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue, 16: openIssue}, []gh.Issue{issue(14), issue(16)})
	registerOnSecondTab(t, e, 2*time.Second)
	if code, _, stderr := runNextCode(e, "14", "16"); code != 0 || stderr != "" {
		t.Errorf("exit code = %d, stderr = %q, want 0 and none", code, stderr)
	}
}

func TestNextAllOpensTabsBeforeWaiting(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue, 16: openIssue}, []gh.Issue{issue(14), issue(16)})
	registerOnSecondTab(t, e, 2*time.Second)
	if code, _, stderr := runNextCode(e, "--all", "--yes"); code != 0 || stderr != "" {
		t.Errorf("exit code = %d, stderr = %q, want 0 and none", code, stderr)
	}
	if got, want := prompts(*argvs), "plan 14, plan 16"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

func TestNextReportsEachFailedStart(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue, 16: openIssue}, []gh.Issue{issue(14), issue(16)})
	wrapperRun(t, e, time.Minute, func(r *session.Session) {
		r.Started = time.Now()
		if r.Issue == 14 {
			r.Error = "boom"
		} else {
			r.WrapperPID, r.AgentPID = os.Getpid(), 42
		}
	})
	code, _, stderr := runNextCode(e, "14", "16")
	if want := "bot-sessions plan: #14's plan session failed to start: boom\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		if r.Issue == 14 && r.Error != "boom" || r.Issue == 16 && (r.Error != "" || r.AgentPID != 42) {
			t.Errorf("record = %+v, want #14 with boom and #16 started", r)
		}
	}
	if len(records) != 2 {
		t.Errorf("records = %+v, want #14 and #16", records)
	}
}

func TestNextRecordsTabsThatNeverStart(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue, 16: openIssue}, []gh.Issue{issue(14), issue(16)})
	wrapperRun(t, e, 10*time.Millisecond, nil)
	code, _, stderr := runNextCode(e, "14", "16")
	reason := "its multiplexer session started, but the wrapper didn't register within 10ms"
	want := "bot-sessions plan: #14's plan session failed to start: " + reason + "\n" +
		"bot-sessions plan: #16's plan session failed to start: " + reason + "\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	records, err := e.loadSessions()
	if err != nil || len(records) != 2 || records[0].Error != reason || records[1].Error != reason {
		t.Errorf("records = %+v, %v, want #14 and #16 with %q", records, err, reason)
	}
}

func TestNextWaitsBeforeRestartingOwnSession(t *testing.T) {
	t.Parallel()
	reason := "its multiplexer session started, but the wrapper didn't register within 10ms"
	for _, tc := range []struct {
		name    string
		change  func(r *session.Session)
		code    int
		stderr  string
		prompts string
	}{
		{"earlier session fails", nil, 1,
			"bot-sessions restart: a session that this run opened earlier failed to start\n" +
				"#14's session stays open, so these errors stay readable; run the command again for #14\n" +
				"bot-sessions plan: #12's plan session failed to start: " + reason + "\n",
			"plan 12"},
		{"earlier session starts", func(r *session.Session) { r.WrapperPID, r.AgentPID, r.Started = os.Getpid(), 42, time.Now() }, 0, "", "plan 12, plan 14"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newStartRepo(t)
			e := testEnv(t, dir)
			argvs := fakeReview(t, e, nil, nil, nil)
			setStages(t, e, map[int]gh.MergeTarget{12: openIssue, 14: openIssue}, []gh.Issue{issue(12), issue(14)})
			wt, wrapper, _ := runningSession(t, e, dir, 14, "build", "feat/x")
			e.moveTo(wt)
			wrapperRun(t, e, 10*time.Millisecond, tc.change)
			code, _, stderr := runNextCode(e, "--mode", "plan", "12", "14")
			if code != tc.code || stderr != tc.stderr {
				t.Errorf("exit code = %d, stderr = %q, want %d and %q", code, stderr, tc.code, tc.stderr)
			}
			if got := prompts(*argvs); got != tc.prompts {
				t.Errorf("prompts = %q, want %q", got, tc.prompts)
			}
			if !wrapper.running() {
				t.Error("the session that bot-sessions N runs in ended")
			}
		})
	}
}

func TestLaunchWaitsForRegistration(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	wrapperRun(t, e, time.Minute, func(r *session.Session) { r.WrapperPID, r.AgentPID, r.Started = os.Getpid(), 42, time.Now() })
	if code, _, stderr := runPlanCode(e, "14"); code != 0 || stderr != "" {
		t.Errorf("exit code = %d, stderr = %q, want 0 and none", code, stderr)
	}
}

func TestLaunchRejectsClaimWithoutChild(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	wrapperRun(t, e, time.Millisecond, func(r *session.Session) {
		r.WrapperPID, r.Started = os.Getpid(), time.Now()
	})
	if code, _, stderr := runPlanCode(e, "14", "--agent", "codex"); code != 1 || !strings.Contains(stderr, "didn't start") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
}

func TestPartialLaunchKeepsAgentForStartedIssue(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	setQueue(t, e, 14, 16)
	wrapperRun(t, e, time.Second, func(r *session.Session) {
		r.Started = time.Now()
		if r.Issue == 14 {
			r.WrapperPID, r.AgentPID = os.Getpid(), 42
		} else {
			r.Error = "boom"
		}
	})
	code, _, stderr := runPlanCode(e, "14", "16", "--agent", "codex")
	q := loadQueue(t, e)
	if code != 1 || !strings.Contains(stderr, "boom") || q.Agents[14] != "codex" || q.Agents[16] != "claude" {
		t.Fatalf("agents %v, stderr %q", q.Agents, stderr)
	}
}

func TestLaunchReportsTheWrappersError(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	wrapperRun(t, e, time.Minute, func(r *session.Session) { r.Error, r.Started = "boom", time.Now() })
	code, _, stderr := runPlanCode(e, "14")
	if want := "bot-sessions plan: #14's plan session failed to start: boom\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].Error != "boom" {
		t.Errorf("records = %+v, %v, want #14's record with the error", records, err)
	}
	if _, err := os.Stat(worktreeOf(t, e, 14)); err != nil {
		t.Errorf("worktree: %v, want it kept for restart", err)
	}
}

func TestLaunchRecordsATabWhoseWrapperNeverStarts(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	wrapperRun(t, e, 10*time.Millisecond, nil)
	code, _, stderr := runPlanCode(e, "14")
	reason := "its multiplexer session started, but the wrapper didn't register within 10ms"
	if want := "bot-sessions plan: #14's plan session failed to start: " + reason + "\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].Error != reason {
		t.Errorf("records = %+v, %v, want #14's record with %q", records, err, reason)
	}
	if _, err := os.Stat(worktreeOf(t, e, 14)); err != nil {
		t.Errorf("worktree: %v, want it kept", err)
	}
}

func TestLaunchKeepsTheRunningSessionThatItFailedToReplace(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeReview(t, e, nil, nil, nil)
	runningSession(t, e, dir, 14, "build", "feat/x")
	before, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	wrapperRun(t, e, 10*time.Millisecond, nil)
	code, _, stderr := runRestartCode(e, "14")
	if want := "bot-sessions restart: #14's build session failed to start: its multiplexer session started, but the wrapper didn't register within 10ms\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if after, err := e.loadSessions(); err != nil || !reflect.DeepEqual(after, before) {
		t.Errorf("records = %+v, %v, want %+v", after, err, before)
	}
}

func TestLaunchCountsAReplacingWrapperThatEndsTheOldSessionAsStarted(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeReview(t, e, nil, nil, nil)
	runningSession(t, e, dir, 14, "build", "feat/x")
	wrapperRun(t, e, time.Minute, func(r *session.Session) { r.ClosingPID, r.ClosingStarted = os.Getpid(), time.Now() })
	if code, _, stderr := runRestartCode(e, "14"); code != 0 || stderr != "" {
		t.Errorf("exit code = %d, stderr = %q, want 0 and none", code, stderr)
	}
}

func TestLaunchKeepsAFailedRecordsErrorWhenAnotherSessionFails(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	wt := branchWorktree(t, e, dir, 14, "feat/x")
	addRecord(t, e, session.Session{Issue: 14, Mode: "plan", Worktree: wt, Started: time.Now(), Error: "boom"})
	taken := opening{Session: session.New(dir, 16, "plan")}
	if err := os.MkdirAll(taken.Worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	replace := opening{Session: &session.Session{Issue: 14, Mode: "plan", Worktree: wt}, existing: true, replace: true}
	if err := e.launch(dir, "bot-sessions", "", []opening{replace, taken}, io.Discard); err == nil || !strings.Contains(err.Error(), "didn't create it") {
		t.Errorf("launch error = %v, want #16's taken folder", err)
	}
	if len(*argvs) != 0 {
		t.Errorf("launch opened tabs: %q", *argvs)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].Error != "boom" {
		t.Errorf("records = %+v, %v, want #14's record with its own error", records, err)
	}
}

func TestNextDraftAgents(t *testing.T) {
	e := testEnv(t, newStartRepo(t))
	tabs := fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{41: openIssue, 42: openIssue, 43: openIssue}, []gh.Issue{issue(41), issue(42), issue(43)})
	draft := session.New(e.dir, 1, "draft")
	draft.Agent = "codex"
	t.Setenv(worktreeEnv, draft.Worktree)
	addRecord(t, e, withState(*draft, recordState{ready: true, filedIssues: []int{41, 42}}))
	code, out, stderr := runNextCode(e, "--dry-run", "--keep-agent", "43", "draft-1")
	if code != 0 || out != "bot-sessions plan 43 --agent claude --keep-agent\nbot-sessions plan 41 --agent codex --keep-agent\nbot-sessions plan 42 --agent codex --keep-agent\n" {
		t.Fatalf("preview %q, stderr %q", out, stderr)
	}
	t.Setenv(worktreeEnv, "")
	if code, _, stderr := runNextCode(e, "--keep-agent", "43", "draft-1"); code != 0 || len(*tabs) != 3 {
		t.Fatalf("stderr %q, tabs %q", stderr, *tabs)
	}
	for i, name := range []string{"claude", "codex", "codex"} {
		if !slices.Contains((*tabs)[i], name) {
			t.Errorf("tab %d = %q", i, (*tabs)[i])
		}
	}
}

func TestNextOverridesStoppedHandOff(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	tabs := fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14)})
	next := []string{"plan", "14", "--agent", "claude", "--agent-args", "--model opus"}
	addRecord(t, e, withState(*session.New(e.dir, 1, "draft"), recordState{ready: true, next: next, filedIssues: []int{14}}))
	args := []string{"14", "--agent", "codex", "--agent-args", "--model test"}
	if code, out, stderr := runNextCode(e, append(args, "--dry-run")...); code != 0 || out != "bot-sessions plan 14 --agent codex --agent-args \"--model test\"\n" || !slices.Equal(recordedNext(t, e), next) {
		t.Fatalf("preview %q, stderr %q", out, stderr)
	}
	if code, _, stderr := runNextCode(e, args...); code != 0 || len(*tabs) != 1 || !slices.Equal((*tabs)[0][len((*tabs)[0])-7:], []string{"codex", "--approve-for-me", "-c", "tui.terminal_title=[]", "--model", "test", "plan 14"}) {
		t.Fatalf("tabs %q, stderr %q", *tabs, stderr)
	}
}

func TestNextSavedAgentArgs(t *testing.T) {
	t.Parallel()
	for _, flag := range []string{"--claude-args", "--provider-args", "--agent-args"} {
		e := testEnv(t, newStartRepo(t))
		tabs := fakeStart(t, e, "windows")
		setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14)})
		next := []string{"plan", "14", flag, "--model opus"}
		addRecord(t, e, withState(*session.New(e.dir, 1, "draft"), recordState{ready: true, next: next, filedIssues: []int{14}}))
		if code, out, stderr := runNextCode(e, "14", "--agent-args=", "--dry-run"); code != 0 || out != "bot-sessions plan 14 --agent claude\n" {
			t.Fatalf("preview %q, stderr %q", out, stderr)
		}
		if code, _, stderr := runNextCode(e, "14", "--agent", "claude"); code != 0 || len(*tabs) != 1 || !slices.Contains((*tabs)[0], "opus") {
			t.Fatalf("tabs %q, stderr %q", *tabs, stderr)
		}
	}
}

// workflowStep runs one step's command for issue 14 and checks that its tab
// opens agent, and that issue 14's record holds agent.
func workflowStep(t *testing.T, e *env, tabs *[][]string, agent string, args ...string) {
	t.Helper()
	*tabs = nil
	if code, _, stderr := runNextCode(e, args...); code != 0 {
		t.Fatalf("%q: exit code = %d, stderr:\n%s", args, code, stderr)
	}
	other := map[string]string{"claude": "codex", "codex": "claude"}[agent]
	if len(*tabs) != 1 || !slices.Contains((*tabs)[0], agent) || slices.Contains((*tabs)[0], other) {
		t.Fatalf("%q: tabs = %q, want one that opens %s", args, *tabs, agent)
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(records, func(r session.Session) bool { return r.Issue == 14 && r.Mode == args[0] })
	if i < 0 || recordedAgent(records[i].Agent) != agent {
		t.Fatalf("%q: records = %+v, want a %s record for #14 with agent %s", args, records, args[0], agent)
	}
	// The fake runner starts no wrapper. An old start makes the session
	// count as ended, so the next step can replace it.
	if _, err := e.updateRecord(records[i].Worktree, func(r *session.Session) { r.Started = time.Now().Add(-time.Hour) }); err != nil {
		t.Fatal(err)
	}
}

func TestCodexOnlyWorkflow(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	tabs := fakeReview(t, e, nil, nil, nil)
	e.lookPath = missingTool("claude")
	draft := session.New(e.dir, 1, "draft")
	draft.Agent = "codex"
	addRecord(t, e, withState(*draft, recordState{ready: true, filedIssues: []int{14}}))
	workflowStep(t, e, tabs, "codex", "plan", "14", "--keep-agent")
	writeRendered(t, dir, 14, draftFile(14), "Plan")
	workflowStep(t, e, tabs, "codex", "build", "14", "--keep-agent")
	mustGit(t, worktreeOf(t, e, 14), "switch", "-q", "-c", "feat/x")
	workflowStep(t, e, tabs, "codex", "review", "14", "--keep-agent")
}

func TestSwitchAgentsBetweenSteps(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	tabs := fakeReview(t, e, nil, nil, nil)
	workflowStep(t, e, tabs, "claude", "plan", "14")
	writeRendered(t, dir, 14, draftFile(14), "Plan")
	workflowStep(t, e, tabs, "codex", "build", "14", "--agent", "codex")
	mustGit(t, worktreeOf(t, e, 14), "switch", "-q", "-c", "feat/x")
	workflowStep(t, e, tabs, "claude", "review", "14", "--agent", "claude")
}

func TestMixedAgentHandOff(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	tabs := fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue, 16: openIssue}, []gh.Issue{issue(14), issue(16)})
	next := []string{"14", "16"}
	addRecord(t, e, withState(*session.New(e.dir, 1, "draft"), recordState{ready: true, next: next, filedIssues: []int{14}}))
	draft := session.New(e.dir, 2, "draft")
	draft.Agent = "codex"
	addRecord(t, e, withState(*draft, recordState{ready: true, filedIssues: []int{16}}))
	if code, out, stderr := runNextCode(e, "14", "--keep-agent", "--dry-run"); code != 0 || out != "bot-sessions 14 16 --keep-agent\n  #14 --agent claude\n  #16 --agent codex\n" {
		t.Fatalf("preview %q, stderr %q", out, stderr)
	}
	if code, _, stderr := runNextCode(e, "14", "--keep-agent"); code != 0 || len(*tabs) != 2 || !slices.Contains((*tabs)[0], "claude") || !slices.Contains((*tabs)[1], "codex") {
		t.Fatalf("tabs %q, stderr %q", *tabs, stderr)
	}
}
