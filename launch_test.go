package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func TestParseSessionArgs(t *testing.T) {
	t.Parallel()
	for _, s := range []opening{
		{Session: &session.Session{Issue: 422, Mode: "plan"}},
		{Session: &session.Session{Agent: "codex", Issue: 7, Mode: "build"}, replace: true, fresh: "abc"},
		{Session: &session.Session{Mode: "draft", Worktree: "/r/.bot-sessions/worktrees/draft-1"}, promptFile: "p.txt"},
	} {
		got, ok := parseSessionArgs(sessionArgs("/r", os.Args[0], s))
		if want := (session.Session{Agent: s.Agent, Issue: s.Issue, Mode: s.Mode}); !ok || !reflect.DeepEqual(*got, want) {
			t.Errorf("parseSessionArgs(sessionArgs(%+v)) = %+v, %v, want %+v, true", s, got, ok, want)
		}
	}
	if got, ok := parseSessionArgs([]string{os.Args[0], "-C", "/w", "session", "--issue", "9", "--mode", "plan", "--", "claude"}); !ok || got.Issue != 9 || got.Mode != "plan" {
		t.Errorf("parseSessionArgs with -C = %+v, %v, want #9 in plan, true", got, ok)
	}
	// A wrapper from an older release lacks -C.
	if got, ok := parseSessionArgs([]string{os.Args[0], "session", "--issue=7", "--mode=review", "--", "claude"}); !ok || got.Issue != 7 || got.Mode != "review" {
		t.Errorf("parseSessionArgs with --issue=7 = %+v, %v, want #7 in review, true", got, ok)
	}
	got, ok := parseSessionArgs([]string{os.Args[0], "session", "--issue", "7", "--mode", "execute"})
	if !ok || got.Issue != 7 || got.Describe() != "the execute session for #7" {
		t.Errorf("parseSessionArgs in an older release's mode = %+v, %v, want the execute session for #7", got, ok)
	}
	for _, argv := range [][]string{
		{"claude.exe", "session", "--issue", "7", "--mode", "plan"},
		{os.Args[0], "end", "--issue", "7", "--mode", "plan"},
		{os.Args[0], "session", "--mode", "plan", "--", "--issue", "7"},
		{os.Args[0], "-C", "/w", "end", "--issue", "7", "--mode", "plan"},
	} {
		if got, ok := parseSessionArgs(argv); ok {
			t.Errorf("parseSessionArgs(%q) = %+v, true, want false", argv, got)
		}
	}
}

func TestFreshBaseEmptyRemote(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	origin := t.TempDir()
	mustGit(t, origin, "init", "-q", "--bare", "-b", "main")
	mustGit(t, dir, "remote", "add", "origin", origin)
	_, err := e.freshBase(dir, "origin")
	want := "origin has no commits; push the first commit to origin before you start a session"
	if err == nil || err.Error() != want {
		t.Fatalf("freshBase() error = %v, want %q", err, want)
	}
	if strings.Contains(err.Error(), "set-head") {
		t.Errorf("error %q names git remote set-head, which fails on an empty remote", err)
	}
}

func TestFreshBaseRemoteWithoutMainOrHead(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	origin := t.TempDir()
	mustGit(t, origin, "init", "-q", "--bare", "-b", "main")
	commitAll(t, dir, "init")
	mustGit(t, dir, "remote", "add", "origin", origin)
	mustGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/dev", "HEAD:refs/heads/feature")
	_, err := e.freshBase(dir, "origin")
	want := "origin has neither a default branch nor a main branch; its branches are dev, feature; run: git remote set-head origin <branch>"
	if err == nil || err.Error() != want {
		t.Fatalf("freshBase() error = %v, want %q", err, want)
	}
	mustGit(t, dir, "remote", "set-head", "origin", "dev")
	base, err := e.freshBase(dir, "origin")
	if want := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD")); err != nil || base != want {
		t.Errorf("after set-head, freshBase() = %q, %v, want %q", base, err, want)
	}
}

func TestDraftFolders(t *testing.T) {
	t.Parallel()
	root := filepath.Join("repo", "main")
	plans := []string{filepath.Join(root, "plans")}
	for _, c := range []struct {
		mode string
		want []string
	}{
		{"draft", []string{os.TempDir()}},
		{"plan", plans},
		{"build", plans},
		{"review", plans},
		{"setup", nil},
		{"", nil},
	} {
		if got := draftFolders(root, c.mode); !slices.Equal(got, c.want) {
			t.Errorf("draftFolders(%q) = %q, want %q", c.mode, got, c.want)
		}
	}
}

// agentArgv is argv from the agent's program on, and the wrapper's flags
// before it.
func agentArgv(t *testing.T, argv []string, program string) (wrapper, agent []string) {
	t.Helper()
	i := slices.Index(argv, "--")
	if i < 0 || i+1 >= len(argv) || argv[i+1] != program {
		t.Fatalf("argv = %q, want %s after --", argv, program)
	}
	return argv[:i], argv[i+1:]
}

func TestBuildOpensTheStepDefault(t *testing.T) {
	t.Parallel()
	e, dir, _, tabs := buildPlans(t, []int{14}, nil)
	writeRendered(t, dir, 14, draftFile(14), "Plan")
	writeDefaultsFile(t, repoDefaultsFile(dir), `{"build": {"agent": "codex", "model": "gpt-5", "effort": "high"}}`)
	if code, _, stderr := runBuildCode(e, "14"); code != 0 || len(*tabs) != 1 {
		t.Fatalf("exit code = %d, tabs %q, stderr:\n%s", code, *tabs, stderr)
	}
	wrapper, argv := agentArgv(t, (*tabs)[0], "codex")
	if want := []string{"codex", "--approve-for-me", "-c", "tui.terminal_title=[]", "-m", "gpt-5", "-c", "model_reasoning_effort=high", "build 14"}; !slices.Equal(argv, want) {
		t.Errorf("agent = %q, want %q", argv, want)
	}
	if !slices.Contains(wrapper, "gpt-5") || !slices.Contains(wrapper, "high") {
		t.Errorf("wrapper = %q, want --model gpt-5 and --effort high", wrapper)
	}
}

// planDefaults returns an env whose repository's file sets build, and
// whose account's file sets plan to Claude Code with opus and medium.
func planDefaults(t *testing.T) (*env, *[][]string) {
	t.Helper()
	e := testEnv(t, newStartRepo(t))
	tabs := fakeStart(t, e, "windows")
	account := filepath.Join(t.TempDir(), "defaults.json")
	e.userDefaultsFile = func() (string, error) { return account, nil }
	writeDefaultsFile(t, account, `{"plan": {"agent": "claude", "model": "opus", "effort": "medium"}}`)
	writeDefaultsFile(t, repoDefaultsFile(e.dir), `{"build": {"agent": "codex"}}`)
	return e, tabs
}

func TestPlanOpensTheAccountDefault(t *testing.T) {
	t.Parallel()
	e, tabs := planDefaults(t)
	if code, _, stderr := runPlanCode(e, "14"); code != 0 || len(*tabs) != 1 {
		t.Fatalf("exit code = %d, tabs %q, stderr:\n%s", code, *tabs, stderr)
	}
	if got, want := claudeFlags((*tabs)[0]), "--permission-mode auto --model opus --effort medium"; got != want {
		t.Errorf("flags = %q, want %q", got, want)
	}
	records, err := e.loadSessions()
	if err != nil || len(records) != 1 || records[0].Model != "opus" || records[0].Effort != "medium" {
		t.Errorf("records = %+v, %v, want #14's plan session with opus and medium", records, err)
	}
}

func TestAgentFlagsWinOverTheDefault(t *testing.T) {
	t.Parallel()
	e, tabs := planDefaults(t)
	writeDefaultsFile(t, repoDefaultsFile(e.dir), `{"plan": {"agent": "codex", "model": "gpt-5", "effort": "high"}}`)
	if code, _, stderr := runPlanCode(e, "14", "--agent", "claude"); code != 0 || len(*tabs) != 1 {
		t.Fatalf("exit code = %d, tabs %q, stderr:\n%s", code, *tabs, stderr)
	}
	if got, want := claudeFlags((*tabs)[0]), "--permission-mode auto"; got != want {
		t.Errorf("--agent claude: flags = %q, want %q", got, want)
	}
	*tabs = nil
	if code, _, stderr := runPlanCode(e, "16", "--agent-args", "--model other"); code != 0 || len(*tabs) != 1 {
		t.Fatalf("exit code = %d, tabs %q, stderr:\n%s", code, *tabs, stderr)
	}
	if _, argv := agentArgv(t, (*tabs)[0], "codex"); !slices.Equal(argv, []string{"codex", "--approve-for-me", "-c", "tui.terminal_title=[]", "--model", "other", "plan 16"}) {
		t.Errorf("--agent-args: agent = %q, want the default's agent with --model other alone", argv)
	}
}

func TestAutomaticRunKeepsTheLastChoice(t *testing.T) {
	t.Parallel()
	e, tabs := planDefaults(t)
	draft := session.New(e.dir, 1, "draft")
	draft.Agent, draft.Model, draft.Effort = "codex", "gpt-5", "high"
	addRecord(t, e, withState(*draft, recordState{ready: true, filedIssues: []int{14, 16}}))
	if code, _, stderr := runPlanCode(e, "14", "--keep-agent"); code != 0 || len(*tabs) != 1 {
		t.Fatalf("exit code = %d, tabs %q, stderr:\n%s", code, *tabs, stderr)
	}
	if _, argv := agentArgv(t, (*tabs)[0], "codex"); !slices.Equal(argv, []string{"codex", "--approve-for-me", "-c", "tui.terminal_title=[]", "-m", "gpt-5", "-c", "model_reasoning_effort=high", "plan 14"}) {
		t.Errorf("automatic: agent = %q, want codex with gpt-5 and high", argv)
	}
	*tabs = nil
	if code, _, stderr := runPlanCode(e, "16"); code != 0 || len(*tabs) != 1 {
		t.Fatalf("exit code = %d, tabs %q, stderr:\n%s", code, *tabs, stderr)
	}
	if got, want := claudeFlags((*tabs)[0]), "--permission-mode auto --model opus --effort medium"; got != want {
		t.Errorf("prompted: flags = %q, want %q", got, want)
	}
}

func TestSessionChoiceOrder(t *testing.T) {
	t.Parallel()
	e, _ := defaultsRepo(t, `{"build": {"agent": "claude", "model": "opus"}}`, "")
	e.last = map[int]choice{14: {"codex", "gpt-5", "high"}}
	for _, tc := range []struct {
		name    string
		set     func(e *env)
		want    choice
		flagged bool
	}{
		{"default", func(*env) {}, choice{Agent: "claude", Model: "opus"}, false},
		{"approved without a prompt", func(e *env) { e.autoRun = true }, choice{"codex", "gpt-5", "high"}, false},
		{"hand-off of an automatic run", func(e *env) { e.keepAgent = true }, choice{"codex", "gpt-5", "high"}, false},
		{"--agent", func(e *env) { e.autoRun, e.agent = true, "claude" }, choice{Agent: "claude"}, true},
		{"queued", func(e *env) { e.queued = map[int]string{14: "codex"} }, choice{Agent: "codex"}, true},
	} {
		run := *e
		tc.set(&run)
		got, flagged, err := run.sessionChoice(14, "build")
		if err != nil || got != tc.want || flagged != tc.flagged {
			t.Errorf("%s: sessionChoice = %+v, %v, %v, want %+v, %v", tc.name, got, flagged, err, tc.want, tc.flagged)
		}
	}
}

func TestWithKeepAgent(t *testing.T) {
	t.Parallel()
	e := &env{}
	if got := e.withKeepAgent([]string{"build", "14"}); !slices.Equal(got, []string{"build", "14"}) {
		t.Errorf("prompted run: %q, want it unchanged", got)
	}
	e.autoRun = true
	for _, tc := range []struct{ args, want []string }{
		{[]string{"build", "14"}, []string{"build", "14", "--keep-agent"}},
		{[]string{"14", "16"}, []string{"14", "16", "--keep-agent"}},
		{[]string{"build", "14", "--keep-agent"}, []string{"build", "14", "--keep-agent"}},
		{[]string{"merge", "14"}, []string{"merge", "14"}},
	} {
		if got := e.withKeepAgent(tc.args); !slices.Equal(got, tc.want) {
			t.Errorf("withKeepAgent(%q) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestLaunchStartsNamedSessions(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "linux")
	fake := fakeRunnerOf(t, e)
	root, err := e.git.Root(dir)
	if err != nil {
		t.Fatal(err)
	}
	root = filepath.FromSlash(root)
	repo := filepath.Base(root)
	// A session that the new one replaces still holds its name, and so does
	// a session of another repository with the same folder name.
	fake.add(t,
		runner.Info{Name: repo + "#12", Options: map[string]string{runner.RootOption: root}},
		runner.Info{Name: repo + "#draft-1", Options: map[string]string{runner.RootOption: filepath.Join(t.TempDir(), repo)}},
	)
	if code, stdout, stderr := runPlanCode(e, "12"); code != 0 || !strings.HasSuffix(stdout, "attach with: bot-sessions attach 12\n") {
		t.Fatalf("plan: exit code = %d, stdout = %q, stderr:\n%s", code, stdout, stderr)
	}
	if code, stdout, stderr := runDraftCode(e, "x"); code != 0 || !strings.HasSuffix(stdout, "attach with: bot-sessions attach draft-1\n") {
		t.Fatalf("draft: exit code = %d, stdout = %q, stderr:\n%s", code, stdout, stderr)
	}
	worktrees := filepath.Join(root, ".bot-sessions", "worktrees")
	want := []runner.Info{
		{Name: repo + "#12-2", Options: map[string]string{runner.RootOption: root, "mode": "plan", "worktree": filepath.Join(worktrees, "issue-12"), "issue": "12"}},
		{Name: repo + "#draft-1-2", Options: map[string]string{runner.RootOption: root, "mode": "draft", "worktree": filepath.Join(worktrees, "draft-1")}},
	}
	got := fake.all(t)[2:]
	if len(got) != len(want) {
		t.Fatalf("sessions = %+v, want %+v", got, want)
	}
	for i, info := range got {
		if info.Name != want[i].Name || info.Options["started"] == "" || info.Options["issue"] != want[i].Options["issue"] {
			t.Errorf("session %d = %+v, want %s with a start time", i, info, want[i].Name)
		}
		for k, v := range want[i].Options {
			if info.Options[k] != v {
				t.Errorf("session %s's %s = %q, want %q", info.Name, k, info.Options[k], v)
			}
		}
	}
	for i, argv := range *fake.argvs {
		if j := slices.Index(argv, "-c"); j < 0 || argv[j+1] != filepath.Dir(root) {
			t.Errorf("command %d = %q, want the session started in %s", i, argv, filepath.Dir(root))
		}
		if j := slices.Index(argv, "-C"); j < 0 || argv[j+1] != want[i].Options["worktree"] || argv[j+2] != "session" {
			t.Errorf("command %d = %q, want the wrapper in %s", i, argv, want[i].Options["worktree"])
		}
	}
}

func TestLaunchRemovesTheWorktreeOfASessionThatExited(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	fake := fakeRunnerOf(t, e)
	e.launchWait = 50 * time.Millisecond
	// The session's command exits before its wrapper runs, and its
	// multiplexer session ends with it.
	fake.run = func(spec runner.Spec) { _ = fake.Kill(spec.Name) }
	wt := worktreeOf(t, e, 12)
	code, stdout, stderr := runPlanCode(e, "12")
	if code != 1 || !strings.Contains(stdout, "removed "+wt+"\n") || !strings.Contains(stderr, "#12's plan session failed to start") {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1, the worktree removed and the failure", code, stdout, stderr)
	}
	if _, err := os.Stat(wt); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s stays: %v", wt, err)
	}
	fake.run = nil
	e.launchWait = 0
	if code, _, stderr := runPlanCode(e, "12"); code != 0 {
		t.Errorf("second plan: exit code = %d, stderr:\n%s", code, stderr)
	}
}

func TestLaunchKeepsTheWorktreeWhenTheRecordsFailToLoad(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	fake := fakeRunnerOf(t, e)
	e.launchWait = 50 * time.Millisecond
	fake.run = func(runner.Spec) { fake.listErr = errors.New("no server") }
	wt := worktreeOf(t, e, 12)
	if code, _, stderr := runPlanCode(e, "12"); code != 1 || !strings.Contains(stderr, "no server") {
		t.Errorf("exit code = %d, stderr = %q, want 1 and the read's error", code, stderr)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("%s went while the records couldn't be read: %v", wt, err)
	}
}
