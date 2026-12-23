package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	vers "github.com/joshwlivingston/bot-sessions/internal/version"
)

const passingTest = "package fixture\n\nimport \"testing\"\n\nfunc TestOK(t *testing.T) {}\n"
const failingTest = "package fixture\n\nimport \"testing\"\n\nfunc TestBad(t *testing.T) { t.Fatal(\"broken\") }\n"

// testFixture makes a repository whose origin is a local bare repository,
// commits files to main, pushes it, and returns the repository and origin.
func testFixture(t *testing.T, files map[string]string) (dir, origin string) {
	t.Helper()
	origin = t.TempDir()
	mustGit(t, origin, "init", "-q", "--bare", "-b", "main")
	dir = newRepo(t)
	mustGit(t, dir, "remote", "add", "origin", origin)
	commitFiles(t, dir, files)
	mustGit(t, dir, "push", "-q", "origin", "main")
	return dir, origin
}

// commitFiles writes files in dir, commits them and returns the commit.
func commitFiles(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	for name, data := range files {
		writeFile(t, filepath.Join(dir, name), data)
	}
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "x")
	return strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
}

func goModule(test string) map[string]string {
	return map[string]string{"go.mod": "module example.com/fixture\n\ngo 1.21\n", "fixture_test.go": test}
}

func runTestCmd(t *testing.T, e *env, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"test"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func assertTestOutput(t *testing.T, stdout, sha, ref, result string) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if lines[0] != "testing "+sha+" ("+ref+")" || lines[len(lines)-1] != sha+": "+result {
		t.Errorf("stdout = %q, want testing %s (%s) first and %s: %s last", stdout, sha, ref, sha, result)
	}
}

func worktreeCount(t *testing.T, dir string) int {
	t.Helper()
	return strings.Count(mustGit(t, dir, "worktree", "list", "--porcelain"), "worktree ")
}

func TestTestPasses(t *testing.T) {
	t.Parallel()
	dir, _ := testFixture(t, goModule(passingTest))
	sha := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	code, stdout, stderr := runTestCmd(t, testEnv(t, dir))
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", code, stderr)
	}
	assertTestOutput(t, stdout, sha, "main", "passed")
	if n := worktreeCount(t, dir); n != 1 {
		t.Errorf("worktrees after test = %d, want 1", n)
	}
}

func TestTestFails(t *testing.T) {
	t.Parallel()
	dir, _ := testFixture(t, goModule(failingTest))
	sha := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	code, stdout, _ := runTestCmd(t, testEnv(t, dir))
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	assertTestOutput(t, stdout, sha, "main", "failed")
	if !strings.Contains(stdout, "broken") {
		t.Errorf("stdout = %q, want go test's output", stdout)
	}
	if n := worktreeCount(t, dir); n != 1 {
		t.Errorf("worktrees after test = %d, want 1", n)
	}
}

func TestTestRunsOutsideSession(t *testing.T) {
	t.Setenv(modeEnv, "draft")
	dir, _ := testFixture(t, goModule("package fixture\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMode(t *testing.T) {\n\tif m := os.Getenv(\""+modeEnv+"\"); m != \"\" {\n\t\tt.Fatalf(\"mode %q\", m)\n\t}\n}\n"))
	sha := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	code, stdout, stderr := runTestCmd(t, testEnv(t, dir))
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout %q, stderr %q", code, stdout, stderr)
	}
	assertTestOutput(t, stdout, sha, "main", "passed")
}

func TestTestWithoutGoModule(t *testing.T) {
	t.Parallel()
	dir, _ := testFixture(t, map[string]string{"README.md": "x\n"})
	sha := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	code, _, stderr := runTestCmd(t, testEnv(t, dir))
	want := "bot-sessions test: " + sha + " has no go.mod at the repository root; Go is the only supported language\n"
	if code != 1 || stderr != want {
		t.Errorf("test = %d %q, want 1 %q", code, stderr, want)
	}
}

func TestTestRef(t *testing.T) {
	t.Parallel()
	dir, _ := testFixture(t, goModule(passingTest))
	e := testEnv(t, dir)
	first := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	mustGit(t, dir, "checkout", "-q", "-b", "broken")
	broken := commitFiles(t, dir, goModule(failingTest))
	mustGit(t, dir, "push", "-q", "origin", "broken")
	// The local branch moves on, and test reads the remote's.
	commitFiles(t, dir, goModule(passingTest))

	code, stdout, _ := runTestCmd(t, e, "--ref", "broken")
	if code != 1 {
		t.Errorf("--ref broken: exit code = %d, want 1", code)
	}
	assertTestOutput(t, stdout, broken, "broken", "failed")

	code, stdout, _ = runTestCmd(t, e, "--ref", first)
	if code != 0 {
		t.Errorf("--ref %s: exit code = %d, want 0", first, code)
	}
	assertTestOutput(t, stdout, first, first, "passed")

	code, _, stderr := runTestCmd(t, e, "--ref", "missing")
	if want := "bot-sessions test: missing names neither a branch on origin nor a commit hash\n"; code != 1 || stderr != want {
		t.Errorf("--ref missing = %d %q, want 1 %q", code, stderr, want)
	}
}

// stubClone makes e's gh clone origin with git in place of gh repo clone,
// and returns the folders that it cloned into. A repository other than
// owner/repo fails the test.
func stubClone(t *testing.T, e *env, origin string) *[]string {
	t.Helper()
	var cloned []string
	e.gh.Command = func(_ context.Context, _ string, args ...string) *exec.Cmd {
		if len(args) != 4 || args[0] != "repo" || args[1] != "clone" {
			return helperCommand("stderr", "unexpected gh "+strings.Join(args, " "))
		}
		if args[2] != "owner/repo" {
			t.Errorf("cloned %q, want owner/repo", args[2])
		}
		cloned = append(cloned, args[3])
		return exec.Command("git", "clone", "-q", origin, args[3])
	}
	return &cloned
}

func TestTestRepo(t *testing.T) {
	t.Parallel()
	dir, origin := testFixture(t, goModule(passingTest))
	sha := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	e := testEnv(t, t.TempDir())
	cloned := stubClone(t, e, origin)
	checked := map[string]bool{}
	e.lookPath = func(name string) (string, error) {
		checked[name] = true
		return exec.LookPath(name)
	}
	e.ghAuth = ghSignedIn
	e.toolVersion = func(e *env, name string) (vers.Info, error) {
		if name == "gh" {
			return vers.Parse("gh version 2.60.0"), nil
		}
		return defaultToolVersion(e, name)
	}

	code, stdout, stderr := runTestCmd(t, e, "--repo", "owner/repo")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", code, stderr)
	}
	assertTestOutput(t, stdout, sha, "main", "passed")
	if len(*cloned) != 1 {
		t.Fatalf("clones = %q, want one", *cloned)
	}
	if _, err := os.Stat((*cloned)[0]); !os.IsNotExist(err) {
		t.Errorf("the clone %s is still there: %v", (*cloned)[0], err)
	}
	if !checked["gh"] {
		t.Error("test --repo skipped the gh check, want a check")
	}
}

// watchPolls replaces e's testContext and after. Before each wait between
// polls, the next hook runs. After the last hook, the watch stops.
func watchPolls(t *testing.T, e *env, hooks ...func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.testContext = func() (context.Context, context.CancelFunc) { return ctx, cancel }
	e.after = func(time.Duration) <-chan time.Time {
		if len(hooks) == 0 {
			cancel()
			return nil
		}
		hooks[0]()
		hooks = hooks[1:]
		fired := make(chan time.Time, 1)
		fired <- time.Time{}
		return fired
	}
}

func testedCommits(stdout string) []string {
	var tested []string
	for _, line := range strings.Split(stdout, "\n") {
		if sha, ok := strings.CutPrefix(line, "testing "); ok {
			tested = append(tested, strings.Fields(sha)[0])
		}
	}
	return tested
}

func TestTestWatchTestsEachNewHeadOnce(t *testing.T) {
	t.Parallel()
	dir, _ := testFixture(t, goModule(passingTest))
	e := testEnv(t, dir)
	first := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	var newest string
	watchPolls(t, e,
		func() {},
		func() {
			commitFiles(t, dir, goModule(failingTest))
			newest = commitFiles(t, dir, goModule(passingTest))
			mustGit(t, dir, "push", "-q", "origin", "main")
		},
		func() {},
	)
	code, stdout, stderr := runTestCmd(t, e, "--watch")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", code, stderr)
	}
	if got := testedCommits(stdout); !slices.Equal(got, []string{first, newest}) {
		t.Errorf("tested %q, want %q", got, []string{first, newest})
	}
	if n := worktreeCount(t, dir); n != 1 {
		t.Errorf("worktrees after test = %d, want 1", n)
	}
}

func TestTestWatchKeepsPollingAfterFailedFetch(t *testing.T) {
	t.Parallel()
	dir, origin := testFixture(t, goModule(passingTest))
	e := testEnv(t, dir)
	first := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	moved := origin + "-moved"
	var second string
	watchPolls(t, e,
		func() {
			if err := os.Rename(origin, moved); err != nil {
				t.Fatal(err)
			}
		},
		func() {
			if err := os.Rename(moved, origin); err != nil {
				t.Fatal(err)
			}
			second = commitFiles(t, dir, goModule(failingTest))
			mustGit(t, dir, "push", "-q", "origin", "main")
		},
	)
	code, stdout, stderr := runTestCmd(t, e, "--watch")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", code, stderr)
	}
	if got := testedCommits(stdout); !slices.Equal(got, []string{first, second}) {
		t.Errorf("tested %q, want %q", got, []string{first, second})
	}
	if !strings.HasPrefix(stderr, "bot-sessions test: git fetch --quiet origin: ") {
		t.Errorf("stderr = %q, want the failed fetch", stderr)
	}
}

func TestTestIntervalNeedsWatch(t *testing.T) {
	t.Parallel()
	code, _, stderr := runTestCmd(t, testEnv(t, newRepo(t)), "--interval", "1m")
	want := "bot-sessions test: --interval needs --watch\nusage: " + testSynopsis + "\n"
	if code != 2 || stderr != want {
		t.Errorf("test --interval 1m = %d %q, want 2 %q", code, stderr, want)
	}
}

func TestTestWatchStopsOnUnknownRef(t *testing.T) {
	t.Parallel()
	dir, _ := testFixture(t, goModule(passingTest))
	e := testEnv(t, dir)
	watchPolls(t, e, func() { t.Error("watch polled again after an unknown ref") })
	code, _, stderr := runTestCmd(t, e, "--watch", "--ref", "mian")
	if want := "bot-sessions test: mian names neither a branch on origin nor a commit hash\n"; code != 1 || stderr != want {
		t.Errorf("test --watch --ref mian = %d %q, want 1 %q", code, stderr, want)
	}
}

func TestTestRejectsNonPositiveInterval(t *testing.T) {
	t.Parallel()
	code, _, stderr := runTestCmd(t, testEnv(t, newRepo(t)), "--watch", "--interval", "0")
	want := "bot-sessions test: --interval is 0s; give a positive duration\nusage: " + testSynopsis + "\n"
	if code != 2 || stderr != want {
		t.Errorf("test --watch --interval 0 = %d %q, want 2 %q", code, stderr, want)
	}
}

func TestTestWatchKeepsPollingAfterRefGoesAway(t *testing.T) {
	t.Parallel()
	dir, _ := testFixture(t, goModule(passingTest))
	e := testEnv(t, dir)
	mustGit(t, dir, "push", "-q", "origin", "main:topic")
	first := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	// A local branch of the same name stays untested.
	mustGit(t, dir, "checkout", "-q", "-b", "topic")
	commitFiles(t, dir, goModule(failingTest))
	mustGit(t, dir, "checkout", "-q", "main")
	var second string
	watchPolls(t, e,
		func() { mustGit(t, dir, "push", "-q", "origin", "--delete", "topic") },
		func() {
			second = commitFiles(t, dir, goModule(passingTest))
			mustGit(t, dir, "push", "-q", "origin", "main:topic")
		},
	)
	code, stdout, stderr := runTestCmd(t, e, "--watch", "--ref", "topic")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", code, stderr)
	}
	if got := testedCommits(stdout); !slices.Equal(got, []string{first, second}) {
		t.Errorf("tested %q, want %q", got, []string{first, second})
	}
	if want := "bot-sessions test: topic names neither a branch on origin nor a commit hash\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

type draftCall struct{ dir, message string }

// recordDrafts fakes the tools that --draft checks and records each draft
// instead of starting it.
func recordDrafts(e *env) *[]draftCall {
	e.lookPath = func(file string) (string, error) { return file, nil }
	e.toolVersion, e.ghAuth = fakeVersions, ghSignedIn
	var drafts []draftCall
	e.startDraft = func(_ *env, dir, message string, _, _ io.Writer) error {
		drafts = append(drafts, draftCall{dir, message})
		return nil
	}
	return &drafts
}

func TestDraftMessage(t *testing.T) {
	t.Parallel()
	got := draftMessage(testOptions{ref: "main"}) + "\n" + draftMessage(testOptions{repo: "owner/repo", ref: "topic"})
	assertGolden(t, "test-draft-message", got)
}

func TestTestDraftRefusesWatch(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	drafts := recordDrafts(e)
	code, _, stderr := runTestCmd(t, e, "--draft", "--watch")
	want := "bot-sessions test: --draft and --watch can't be used together\nusage: " + testSynopsis + "\n"
	if code != 2 || stderr != want || len(*drafts) != 0 {
		t.Errorf("test --draft --watch = %d %q with drafts %+v, want 2 %q and none", code, stderr, *drafts, want)
	}
}

func TestTestAgentNeedsDraft(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	recordDrafts(e)
	want := "bot-sessions test: --draft-agent, --draft-agent-args and --draft-auto need --draft\nusage: " + testSynopsis + "\n"
	for _, args := range [][]string{{"--draft-agent", "codex"}, {"--draft-agent-args", "--model x"}, {"--draft-auto", "plan"}} {
		if code, _, stderr := runTestCmd(t, e, args...); code != 2 || stderr != want {
			t.Errorf("test %q = %d %q, want 2 %q", args, code, stderr, want)
		}
	}
}

func TestTestRefusesUnknownDraftAuto(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	drafts := recordDrafts(e)
	code, _, stderr := runTestCmd(t, e, "--draft", "--draft-auto", "bogus")
	if want := "bot-sessions test: --draft-auto: " + checkAutoName("bogus").Error(); code != 2 || !strings.HasPrefix(stderr, want) || len(*drafts) != 0 {
		t.Errorf("test --draft-auto bogus = %d %q with drafts %+v, want 2 %q and none", code, stderr, *drafts, want)
	}
}

func TestTestRefusesOldAgentFlags(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	drafts := recordDrafts(e)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--draft", "--agent", "codex"}, "bot-sessions test: use --draft-agent to choose the draft session's agent\n"},
		{[]string{"--draft", "--agent-args", "x"}, "bot-sessions test: use --draft-agent-args to pass flags to the draft session\n"},
	} {
		want := c.want + "usage: " + testSynopsis + "\n"
		if code, _, stderr := runTestCmd(t, e, c.args...); code != 2 || stderr != want {
			t.Errorf("test %q = %d %q, want 2 %q", c.args, code, stderr, want)
		}
	}
	if len(*drafts) != 0 {
		t.Errorf("drafts = %+v, want none", *drafts)
	}
}

func TestTestDraftLeavesTestsToSession(t *testing.T) {
	t.Parallel()
	dir, _ := testFixture(t, goModule(failingTest))
	e := testEnv(t, dir)
	// The draft folder is the path that git prints, which may differ from the
	// temporary folder's short form.
	top := filepath.FromSlash(strings.TrimSpace(mustGit(t, dir, "rev-parse", "--show-toplevel")))
	drafts := recordDrafts(e)
	e.lookPath = missingTool("claude")
	code, stdout, stderr := runTestCmd(t, e, "--draft", "--draft-agent", "codex")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", code, stderr)
	}
	if strings.Contains(stdout, "testing") {
		t.Errorf("stdout = %q, want no test run", stdout)
	}
	if len(*drafts) != 1 {
		t.Fatalf("drafts = %+v, want one", *drafts)
	}
	d := (*drafts)[0]
	if !e.samePath(d.dir, top) {
		t.Errorf("draft dir = %s, want %s", d.dir, top)
	}
	if want := draftMessage(testOptions{ref: "main"}); d.message != want {
		t.Errorf("message = %q, want %q", d.message, want)
	}
}

func TestTestRepoDraftKeepsMarkedClone(t *testing.T) {
	t.Parallel()
	_, origin := testFixture(t, goModule(failingTest))
	e := testEnv(t, t.TempDir())
	drafts := recordDrafts(e)
	stubClone(t, e, origin)
	if code, _, stderr := runTestCmd(t, e, "--repo", "owner/repo", "--draft"); code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", code, stderr)
	}
	if len(*drafts) != 1 {
		t.Fatalf("drafts = %+v, want one", *drafts)
	}
	d := (*drafts)[0]
	t.Cleanup(func() { os.RemoveAll(d.dir) })
	if _, err := os.Stat(filepath.Join(d.dir, ".git", "bot-sessions", ephemeralMarker)); err != nil {
		t.Errorf("the draft clone lacks the marker: %v", err)
	}
	if !strings.Contains(d.message, "`bot-sessions test --repo owner/repo --ref main`") {
		t.Errorf("message = %q, want it to name owner/repo", d.message)
	}
}

func TestStartDraftRunsDraftWithoutSessionVariables(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(t.TempDir(), "args.json")
	t.Setenv("BOT_SESSIONS_HELPER", "claude-args")
	t.Setenv("BOT_SESSIONS_ARGS", file)
	t.Setenv(modeEnv, "build")
	t.Setenv(worktreeEnv, "elsewhere")
	e := testEnv(t, newRepo(t))
	recordDrafts(e)
	e.selfPath = func() (string, error) { return os.Args[0], nil }
	e.startDraft = func(e *env, _, message string, stdout, stderr io.Writer) error {
		return defaultStartDraft(e, dir, message, stdout, stderr)
	}
	if code, _, stderr := runTestCmd(t, e, "--draft", "--draft-agent", "codex", "--draft-agent-args", "--model example"); code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", code, stderr)
	}
	var got []string
	if err := json.Unmarshal([]byte(readFile(t, file)), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 9 || !slices.Equal(got[:4], []string{"-C", dir, "draft", "--file"}) || !slices.Equal(got[5:], []string{"--agent", "codex", "--agent-args", "--model example"}) {
		t.Fatalf("args = %q, want -C %s draft --file FILE with the Codex agent and model", got, dir)
	}
	if _, err := os.Stat(got[4]); !os.IsNotExist(err) {
		t.Errorf("the message file %s is still there: %v", got[4], err)
	}
	if mode, wt := readFile(t, file+".mode"), readFile(t, file+".worktree"); mode != "" || wt != "" {
		t.Errorf("draft got mode %q and worktree %q, want neither", mode, wt)
	}
}

func TestStartDraftPassesDraftAuto(t *testing.T) {
	file := filepath.Join(t.TempDir(), "args.json")
	t.Setenv("BOT_SESSIONS_HELPER", "claude-args")
	t.Setenv("BOT_SESSIONS_ARGS", file)
	for _, c := range []struct{ list, want string }{{"plan,build", "--auto=plan,build"}, {"", "--auto="}} {
		e := testEnv(t, newRepo(t))
		recordDrafts(e)
		e.selfPath = func() (string, error) { return os.Args[0], nil }
		e.startDraft = defaultStartDraft
		if code, _, stderr := runTestCmd(t, e, "--draft", "--draft-auto", c.list); code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr %q", code, stderr)
		}
		var got []string
		if err := json.Unmarshal([]byte(readFile(t, file)), &got); err != nil {
			t.Fatal(err)
		}
		if len(got) != 6 || got[5] != c.want {
			t.Errorf("--draft-auto %q: args = %q, want %s last", c.list, got, c.want)
		}
	}
}

func TestTestRepoDraftRemovesCloneWhenDraftFails(t *testing.T) {
	t.Parallel()
	_, origin := testFixture(t, goModule(failingTest))
	e := testEnv(t, t.TempDir())
	recordDrafts(e)
	var tried []string
	e.startDraft = func(_ *env, dir, _ string, _, _ io.Writer) error {
		tried = append(tried, dir)
		return errors.New("no terminal")
	}
	stubClone(t, e, origin)
	code, _, stderr := runTestCmd(t, e, "--repo", "owner/repo", "--draft")
	if want := "bot-sessions test: no terminal\n"; code != 1 || stderr != want {
		t.Errorf("test = %d %q, want 1 and %q", code, stderr, want)
	}
	if len(tried) != 1 {
		t.Fatalf("drafts tried = %q, want one", tried)
	}
	if _, err := os.Stat(tried[0]); !os.IsNotExist(err) {
		t.Errorf("the draft clone %s is still there: %v", tried[0], err)
	}
}
