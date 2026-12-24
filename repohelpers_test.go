package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/roborev"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

// originFixture is a repository whose origin is the bare repository origin.
type originFixture struct{ repo, origin string }

// fixtures are Git repositories that TestMain builds once. Tests copy them,
// because starting git for each test's setup makes the suite slow.
var fixtures struct {
	// empty is an empty repository on main.
	empty string
	// committed is a repository with one empty commit on main.
	committed string
	// pushed is an empty repository after addOrigin.
	pushed originFixture
	// start is the repository that newStartRepo returns.
	start originFixture
}

// buildFixtures builds the fixtures in dir.
func buildFixtures(dir string) error {
	fixtures.empty = filepath.Join(dir, "empty")
	fixtures.committed = filepath.Join(dir, "committed")
	fixtures.pushed = originFixture{filepath.Join(dir, "pushed"), filepath.Join(dir, "pushed-origin")}
	fixtures.start = originFixture{filepath.Join(dir, "start"), filepath.Join(dir, "start-origin")}
	if err := fixtureGit(dir, "init", "-q", "-b", "main", fixtures.empty); err != nil {
		return err
	}
	if err := fixtureGit(dir, "init", "-q", "-b", "main", fixtures.committed); err != nil {
		return err
	}
	if err := fixtureGit(fixtures.committed, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"); err != nil {
		return err
	}
	if err := buildOriginFixture(fixtures.pushed, nil); err != nil {
		return err
	}
	ignore := map[string]string{".gitignore": "/plans/\n/.bot-sessions/worktrees/\n"}
	if err := buildOriginFixture(fixtures.start, ignore); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(fixtures.start.repo, "plans"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(fixtures.start.repo, "plans", "12.json"), []byte(planForm("Plan")), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(fixtures.start.repo, "plans", "12.md"), []byte(renderedForm(12, "Plan")), 0o644)
}

// buildOriginFixture commits files in a new repository and pushes them to a
// new bare origin, as addOrigin does.
func buildOriginFixture(f originFixture, files map[string]string) error {
	if err := fixtureGit("", "init", "-q", "-b", "main", f.repo); err != nil {
		return err
	}
	if err := fixtureGit("", "init", "-q", "--bare", "-b", "main", f.origin); err != nil {
		return err
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(f.repo, name), []byte(data), 0o644); err != nil {
			return err
		}
	}
	for _, args := range [][]string{
		{"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--allow-empty", "-qm", "init"},
		{"remote", "add", "origin", f.origin},
		{"push", "-q", "origin", "HEAD:refs/heads/main"},
		{"remote", "set-head", "origin", "main"},
	} {
		if err := fixtureGit(f.repo, args...); err != nil {
			return err
		}
	}
	return nil
}

func fixtureGit(dir string, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %v: %v\n%s", args, err, out)
	}
	return nil
}

// copyFixture copies the fixture src into dst.
func copyFixture(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
}

// copyOriginFixture copies f's repository into repo and its origin into a new
// folder, and points the copy at the new origin. It returns the new origin.
func copyOriginFixture(t *testing.T, f originFixture, repo string) string {
	t.Helper()
	copyFixture(t, f.repo, repo)
	origin := t.TempDir()
	copyFixture(t, f.origin, origin)
	// Git writes each backslash in a config value as two.
	escape := func(path string) string { return strings.ReplaceAll(path, `\`, `\\`) }
	config := filepath.Join(repo, ".git", "config")
	text := readFile(t, config)
	if !strings.Contains(text, escape(f.origin)) {
		t.Fatalf("%s lacks the fixture's origin %s:\n%s", config, f.origin, text)
	}
	// Git reads # as the start of a comment outside quotes, and t.TempDir()
	// puts a subtest name such as #00 into the path.
	writeFile(t, config, strings.Replace(text, escape(f.origin), `"`+escape(origin)+`"`, 1))
	return origin
}

// testEnv is an env that runs in dir, with empty standard input, as
// stubbedEnv describes, and with the fake runner.
func testEnv(t *testing.T, dir string) *env {
	t.Helper()
	e := stubbedEnv(dir, t.TempDir())
	fake := newFakeRunner(e)
	e.newRunner = func(*env) runner.Runner { return fake }
	return e
}

// stubbedEnv is an env that runs in dir, with empty standard input. It
// reaches neither GitHub, roborev nor the developer's own rules, and keeps
// its local copy in copyDir.
func stubbedEnv(dir, copyDir string) *env {
	e := newEnvIn(dir, strings.NewReader(""))
	e.restarted = false
	// Tests that close sessions would otherwise ask the developer's roborev
	// daemon for jobs.
	e.listReviews = func(*env, string, ...string) ([]roborev.Job, error) { return nil, nil }
	// Every command asks GitHub which numbers name pull requests. A test
	// that needs a pull request sets its own lookup.
	e.fetchNumbers = func(*env, string, string, []int) (map[int][]int, error) { return nil, nil }
	e.rangePRs = func(*env, int, int) ([]int, error) { return nil, nil }
	// Each branch lacks a pull request. The test repositories' origin is a
	// local folder, which remoteGitHubRepo can't read. A test that needs a
	// pull request sets its own lookup.
	e.listBranchPRs = func(*env, string, string, string) ([]gh.BranchPR, error) { return nil, nil }
	// Every recorded session's issue is open, unless a test sets its own
	// lookup.
	e.fetchClosedIssues = func(*env, string, string, []int) ([]gh.Issue, error) { return nil, nil }
	// Every issue is open, unless a test sets its own lookup.
	e.fetchIssueStates = func(*env, string, string, []int) (map[int]string, error) { return map[int]string{}, nil }
	// Every issue lacks changes after its plan, unless a test sets its own
	// lookup.
	e.fetchChanges = func(*env, string, string, int, time.Time) ([]gh.Change, error) { return nil, nil }
	// Every issue has gh.ReadyLabel, unless a test sets its own lookup.
	e.fetchUnlabeled = func(*env, string, string, []int) ([]int, string, error) { return nil, "o/r", nil }
	// The developer's own rules would change what rules prints.
	e.userRulesDir = func() (string, error) { return "", errors.New("tests have no user level") }
	e.userAutoFile = func() (string, error) { return "", errors.New("tests have no user level") }
	e.userDefaultsFile = func() (string, error) { return "", errors.New("tests have no account defaults") }
	e.machineRulesDir = func() string { return filepath.Join(os.TempDir(), "bot-sessions-tests-lack-a-machine-level") }
	// A test that reads a token's access sets its own answers.
	e.probe = func(*env, bool, string, string, string) (int, string, error) {
		return 0, "", errors.New("tests send no requests to GitHub")
	}
	// A test that checks Codex's hooks sets its own check.
	e.codexHooks = func(*env, string) ([]string, []string, error) { return nil, nil, nil }
	// A test that checks Codex's sandbox sets its own check.
	e.codexSandbox = func(*env, string) ([]string, error) { return nil, nil }
	// A test that checks Codex's background server sets its own check.
	e.codexDaemon = func(*env) (doctorCheck, bool) { return doctorCheck{}, false }
	// A test that names a Codex thread sets its own rename.
	e.renameThread = func(string, string, string) error { return errors.New("tests rename no Codex thread") }
	// A test that queues an issue sets its own poller.
	e.startPoller = func(*env, string, bool) (int, time.Time, error) {
		return 0, time.Time{}, errors.New("tests start no poller")
	}
	// Each test has its own local copy, and starts no background refresh
	// unless it sets its own start.
	e.copyDir = func() (string, error) { return copyDir, nil }
	e.startRefresher = func(*env, bool) (int, time.Time, error) {
		return 0, time.Time{}, errors.New("tests start no background refresh")
	}
	e.killProcess = func(int) error { return errors.New("tests end no process") }
	// A session starts without the gh shim, unless a test sets its own.
	e.ghShim = func(*env, string) (string, error) { return "", nil }
	e.notices = io.Discard
	// A write leaves the copy as it is, unless a test sets its own update.
	e.updateCopy = func(*env, string, []copyTarget) error { return nil }
	// A decision reads the copy as it is, unless a test sets its own check.
	e.checkCopy = func(*env, string, string) error { return nil }
	e.fetchHeadPRs = func(*env, string, string, string, string) ([]gh.HeadPR, error) { return nil, nil }
	// A watch redraws on its interval only, unless a test reads the copy.
	e.copyTick = 0
	return e
}

// stubRemotes makes e's git answer git remote and git remote get-url from
// urls, which maps each remote to its URL. A remote that urls lacks, and every
// other git command, fails.
func stubRemotes(e *env, urls map[string]string) {
	e.git.Command = func(_ context.Context, _ string, args ...string) *exec.Cmd {
		if len(args) == 1 && args[0] == "remote" {
			return helperCommand("stdout", slices.Sorted(maps.Keys(urls))...)
		}
		if len(args) == 3 && args[0] == "remote" && args[1] == "get-url" {
			if url, ok := urls[args[2]]; ok {
				return helperCommand("stdout", url)
			}
		}
		return helperCommand("stderr", "unexpected git "+strings.Join(args, " "))
	}
}

// moveTo makes e run in dir, as if bot-sessions started there.
func (e *env) moveTo(dir string) {
	e.dir, e.callerDir = dir, dir
}

// resolvedTempDir returns a new temp folder, spelled the way git prints
// it: through /private on macOS, and with long names on Windows.
func resolvedTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// newRepo creates an empty Git repository.
func newRepo(t *testing.T) string {
	t.Helper()
	dir := resolvedTempDir(t)
	copyFixture(t, fixtures.empty, dir)
	return dir
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	tmps, err := filepath.Glob(filepath.Join(dir, "*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(tmps) > 0 {
		t.Errorf("temporary files left behind: %v", tmps)
	}
}
