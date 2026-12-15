package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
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

func runTestCmd(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"test"}, args...), &stdout, &stderr)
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
	dir, _ := testFixture(t, goModule(passingTest))
	sha := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	code, stdout, stderr := runTestCmd(t)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", code, stderr)
	}
	assertTestOutput(t, stdout, sha, "main", "passed")
	if n := worktreeCount(t, dir); n != 1 {
		t.Errorf("worktrees after test = %d, want 1", n)
	}
}

func TestTestFails(t *testing.T) {
	dir, _ := testFixture(t, goModule(failingTest))
	sha := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	code, stdout, _ := runTestCmd(t)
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

func TestTestWithoutGoModule(t *testing.T) {
	dir, _ := testFixture(t, map[string]string{"README.md": "x\n"})
	sha := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	code, _, stderr := runTestCmd(t)
	want := "bot-sessions test: " + sha + " has no go.mod at the repository root; Go is the only supported language\n"
	if code != 1 || stderr != want {
		t.Errorf("test = %d %q, want 1 %q", code, stderr, want)
	}
}

func TestTestRef(t *testing.T) {
	dir, _ := testFixture(t, goModule(passingTest))
	first := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	mustGit(t, dir, "checkout", "-q", "-b", "broken")
	broken := commitFiles(t, dir, goModule(failingTest))
	mustGit(t, dir, "push", "-q", "origin", "broken")
	// The local branch moves on, and test reads the remote's.
	commitFiles(t, dir, goModule(passingTest))

	code, stdout, _ := runTestCmd(t, "--ref", "broken")
	if code != 1 {
		t.Errorf("--ref broken: exit code = %d, want 1", code)
	}
	assertTestOutput(t, stdout, broken, "broken", "failed")

	code, stdout, _ = runTestCmd(t, "--ref", first)
	if code != 0 {
		t.Errorf("--ref %s: exit code = %d, want 0", first, code)
	}
	assertTestOutput(t, stdout, first, first, "passed")

	code, _, stderr := runTestCmd(t, "--ref", "missing")
	if want := "bot-sessions test: missing names neither a branch on origin nor a commit hash\n"; code != 1 || stderr != want {
		t.Errorf("--ref missing = %d %q, want 1 %q", code, stderr, want)
	}
}

func TestTestRepo(t *testing.T) {
	dir, origin := testFixture(t, goModule(passingTest))
	sha := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	t.Chdir(t.TempDir())
	var cloned []string
	old := cloneRepo
	t.Cleanup(func() { cloneRepo = old })
	cloneRepo = func(repo, into string) error {
		if repo != "owner/repo" {
			t.Errorf("cloned %q, want owner/repo", repo)
		}
		cloned = append(cloned, into)
		mustGit(t, "", "clone", "-q", origin, into)
		return nil
	}
	oldLook := lookPath
	t.Cleanup(func() { lookPath = oldLook })
	checked := map[string]bool{}
	lookPath = func(name string) (string, error) {
		checked[name] = true
		return oldLook(name)
	}
	oldAuth := ghAuth
	t.Cleanup(func() { ghAuth = oldAuth })
	ghAuth = func() error { return nil }
	oldVersion := toolVersion
	t.Cleanup(func() { toolVersion = oldVersion })
	toolVersion = func(name string) (vers.Info, error) {
		if name == "gh" {
			return vers.Parse("gh version 2.60.0"), nil
		}
		return oldVersion(name)
	}

	code, stdout, stderr := runTestCmd(t, "--repo", "owner/repo")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", code, stderr)
	}
	assertTestOutput(t, stdout, sha, "main", "passed")
	if len(cloned) != 1 {
		t.Fatalf("clones = %q, want one", cloned)
	}
	if _, err := os.Stat(cloned[0]); !os.IsNotExist(err) {
		t.Errorf("the clone %s is still there: %v", cloned[0], err)
	}
	if !checked["gh"] {
		t.Error("test --repo skipped the gh check, want a check")
	}
}

// watchPolls replaces testContext and after. Before each wait between
// polls, the next hook runs. After the last hook, the watch stops.
func watchPolls(t *testing.T, hooks ...func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	oldContext, oldAfter := testContext, after
	t.Cleanup(func() { testContext, after = oldContext, oldAfter; cancel() })
	testContext = func() (context.Context, context.CancelFunc) { return ctx, cancel }
	after = func(time.Duration) <-chan time.Time {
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
	dir, _ := testFixture(t, goModule(passingTest))
	first := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	var newest string
	watchPolls(t,
		func() {},
		func() {
			commitFiles(t, dir, goModule(failingTest))
			newest = commitFiles(t, dir, goModule(passingTest))
			mustGit(t, dir, "push", "-q", "origin", "main")
		},
		func() {},
	)
	code, stdout, stderr := runTestCmd(t, "--watch")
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
	dir, origin := testFixture(t, goModule(passingTest))
	first := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	moved := origin + "-moved"
	var second string
	watchPolls(t,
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
	code, stdout, stderr := runTestCmd(t, "--watch")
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
	newRepo(t)
	code, _, stderr := runTestCmd(t, "--interval", "1m")
	want := "bot-sessions test: --interval needs --watch\nusage: " + testSynopsis + "\n"
	if code != 2 || stderr != want {
		t.Errorf("test --interval 1m = %d %q, want 2 %q", code, stderr, want)
	}
}

func TestTestWatchStopsOnUnknownRef(t *testing.T) {
	testFixture(t, goModule(passingTest))
	watchPolls(t, func() { t.Error("watch polled again after an unknown ref") })
	code, _, stderr := runTestCmd(t, "--watch", "--ref", "mian")
	if want := "bot-sessions test: mian names neither a branch on origin nor a commit hash\n"; code != 1 || stderr != want {
		t.Errorf("test --watch --ref mian = %d %q, want 1 %q", code, stderr, want)
	}
}

func TestTestRejectsNonPositiveInterval(t *testing.T) {
	newRepo(t)
	code, _, stderr := runTestCmd(t, "--watch", "--interval", "0")
	want := "bot-sessions test: --interval is 0s; give a positive duration\nusage: " + testSynopsis + "\n"
	if code != 2 || stderr != want {
		t.Errorf("test --watch --interval 0 = %d %q, want 2 %q", code, stderr, want)
	}
}

func TestTestWatchKeepsPollingAfterRefGoesAway(t *testing.T) {
	dir, _ := testFixture(t, goModule(passingTest))
	mustGit(t, dir, "push", "-q", "origin", "main:topic")
	first := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	// A local branch of the same name stays untested.
	mustGit(t, dir, "checkout", "-q", "-b", "topic")
	commitFiles(t, dir, goModule(failingTest))
	mustGit(t, dir, "checkout", "-q", "main")
	var second string
	watchPolls(t,
		func() { mustGit(t, dir, "push", "-q", "origin", "--delete", "topic") },
		func() {
			second = commitFiles(t, dir, goModule(passingTest))
			mustGit(t, dir, "push", "-q", "origin", "main:topic")
		},
	)
	code, stdout, stderr := runTestCmd(t, "--watch", "--ref", "topic")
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
func recordDrafts(t *testing.T) *[]draftCall {
	t.Helper()
	oldLook, oldVersion, oldAuth, oldStart := lookPath, toolVersion, ghAuth, startDraft
	t.Cleanup(func() { lookPath, toolVersion, ghAuth, startDraft = oldLook, oldVersion, oldAuth, oldStart })
	lookPath = func(file string) (string, error) { return file, nil }
	toolVersion, ghAuth = fakeVersions, ghSignedIn
	var drafts []draftCall
	startDraft = func(dir, message string, _, _ io.Writer) error {
		drafts = append(drafts, draftCall{dir, message})
		return nil
	}
	return &drafts
}

func TestDraftMessage(t *testing.T) {
	got := draftMessage("owner/repo", "main", "0123456789abcdef0123456789abcdef01234567",
		"--- FAIL: TestBad (0.00s)\n    fixture_test.go:5: broken\nFAIL\n",
		"Commits since the last green run:\n0123456 fix: break the fixture (#7)\n\nPull requests:\n#7\n")
	assertGolden(t, "test-draft-message", got)
}

func TestTestDraftForFailedRun(t *testing.T) {
	dir, _ := testFixture(t, goModule(failingTest))
	sha := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	short := strings.TrimSpace(mustGit(t, dir, "rev-parse", "--short", "HEAD"))
	drafts := recordDrafts(t)
	if code, _, stderr := runTestCmd(t, "--draft"); code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr %q", code, stderr)
	}
	if len(*drafts) != 1 {
		t.Fatalf("drafts = %+v, want one", *drafts)
	}
	d := (*drafts)[0]
	if !samePath(d.dir, dir) {
		t.Errorf("draft dir = %s, want %s", d.dir, dir)
	}
	prefix := "The tests failed on " + sha + " of "
	suffix := "No earlier commit passed the tests.\n\nCommits:\n" + short + "\n"
	if !strings.HasPrefix(d.message, prefix) || !strings.Contains(d.message, "broken") || !strings.HasSuffix(d.message, suffix) {
		t.Errorf("message = %q, want %q first, the test output, and %q last", d.message, prefix, suffix)
	}
}

func TestTestDraftSkipsGreenRun(t *testing.T) {
	testFixture(t, goModule(passingTest))
	drafts := recordDrafts(t)
	if code, _, stderr := runTestCmd(t, "--draft"); code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", code, stderr)
	}
	if len(*drafts) != 0 {
		t.Errorf("drafts = %+v, want none", *drafts)
	}
}

func TestTestWatchDraftsEachFailedCommitOnce(t *testing.T) {
	dir, _ := testFixture(t, goModule(passingTest))
	drafts := recordDrafts(t)
	var broken string
	watchPolls(t,
		func() {
			for name, data := range goModule(failingTest) {
				writeFile(t, filepath.Join(dir, name), data)
			}
			commitAll(t, dir, "fix: break the fixture (#7)")
			broken = strings.TrimSpace(mustGit(t, dir, "rev-parse", "--short", "HEAD"))
			mustGit(t, dir, "push", "-q", "origin", "main")
		},
		func() {},
	)
	if code, _, stderr := runTestCmd(t, "--watch", "--draft"); code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", code, stderr)
	}
	if len(*drafts) != 1 {
		t.Fatalf("drafts = %+v, want one", *drafts)
	}
	want := "Commits since the last green run:\n" + broken + " fix: break the fixture (#7)\n\nPull requests:\n#7\n"
	if msg := (*drafts)[0].message; !strings.HasSuffix(msg, want) {
		t.Errorf("message = %q, want it to end with %q", msg, want)
	}
}

func TestTestRepoDraftKeepsMarkedClone(t *testing.T) {
	_, origin := testFixture(t, goModule(failingTest))
	t.Chdir(t.TempDir())
	drafts := recordDrafts(t)
	old := cloneRepo
	t.Cleanup(func() { cloneRepo = old })
	cloneRepo = func(_, into string) error {
		mustGit(t, "", "clone", "-q", origin, into)
		return nil
	}
	if code, _, stderr := runTestCmd(t, "--repo", "owner/repo", "--draft"); code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr %q", code, stderr)
	}
	if len(*drafts) != 1 {
		t.Fatalf("drafts = %+v, want one", *drafts)
	}
	d := (*drafts)[0]
	t.Cleanup(func() { os.RemoveAll(d.dir) })
	if _, err := os.Stat(filepath.Join(d.dir, ".git", "bot-sessions", ephemeralMarker)); err != nil {
		t.Errorf("the draft clone lacks the marker: %v", err)
	}
	if !strings.Contains(d.message, " of owner/repo at main,") {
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
	old := selfPath
	t.Cleanup(func() { selfPath = old })
	selfPath = func() (string, error) { return os.Args[0], nil }
	if err := startDraft(dir, "the tests failed", io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := json.Unmarshal([]byte(readFile(t, file)), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 || got[0] != "-C" || got[1] != dir || got[2] != "draft" || got[3] != "--file" {
		t.Errorf("args = %q, want -C %s draft --file FILE", got, dir)
	}
	if _, err := os.Stat(got[len(got)-1]); !os.IsNotExist(err) {
		t.Errorf("the message file %s is still there: %v", got[len(got)-1], err)
	}
	if mode, wt := readFile(t, file+".mode"), readFile(t, file+".worktree"); mode != "" || wt != "" {
		t.Errorf("draft got mode %q and worktree %q, want neither", mode, wt)
	}
}

func TestTestRepoDraftRemovesCloneWhenDraftFails(t *testing.T) {
	dir, origin := testFixture(t, goModule(failingTest))
	sha := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	t.Chdir(t.TempDir())
	recordDrafts(t)
	var tried []string
	startDraft = func(dir, _ string, _, _ io.Writer) error {
		tried = append(tried, dir)
		return errors.New("no terminal")
	}
	old := cloneRepo
	t.Cleanup(func() { cloneRepo = old })
	cloneRepo = func(_, into string) error {
		mustGit(t, "", "clone", "-q", origin, into)
		return nil
	}
	code, _, stderr := runTestCmd(t, "--repo", "owner/repo", "--draft")
	if want := "bot-sessions test: the draft for " + sha + ": no terminal\n"; code != 1 || !strings.Contains(stderr, want) {
		t.Errorf("test = %d %q, want 1 and %q", code, stderr, want)
	}
	if len(tried) != 1 {
		t.Fatalf("drafts tried = %q, want one", tried)
	}
	if _, err := os.Stat(tried[0]); !os.IsNotExist(err) {
		t.Errorf("the draft clone %s is still there: %v", tried[0], err)
	}
}
