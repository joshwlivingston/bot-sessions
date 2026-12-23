package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/changelog"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func TestCICheck(t *testing.T) {
	t.Parallel()
	green := gh.Run{ID: 1, Workflow: "ci", Status: "completed", Conclusion: "success", URL: "https://x/runs/1"}
	tests := []struct {
		name string
		runs []gh.Run
		want string
	}{
		{"green", []gh.Run{green}, ""},
		{"skipped next to green", []gh.Run{green, {ID: 2, Workflow: "docs", Status: "completed", Conclusion: "skipped", URL: "https://x/runs/2"}}, ""},
		{"failed", []gh.Run{green, {ID: 3, Workflow: "lint", Status: "completed", Conclusion: "failure", URL: "https://x/runs/3"}},
			"commit 0123456 has CI runs that failed or are still running:\n  lint run 3 is failure: https://x/runs/3"},
		{"pending", []gh.Run{{ID: 4, Workflow: "ci", Status: "in_progress", URL: "https://x/runs/4"}},
			"commit 0123456 has CI runs that failed or are still running:\n  ci run 4 is in_progress: https://x/runs/4"},
		{"only skipped", []gh.Run{{ID: 5, Workflow: "ci", Status: "completed", Conclusion: "skipped", URL: "https://x/runs/5"}},
			"commit 0123456 lacks a CI run that succeeded; each of its runs was skipped or neutral"},
		{"without runs", nil, "commit 0123456 lacks CI runs from a push; a release waits until one passes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := &env{fetchCommitRuns: func(_ *env, root, remote, sha string) ([]gh.Run, error) {
				if root != "/r" || remote != "upstream" || sha != "0123456789" {
					t.Errorf("fetchCommitRuns(%q, %q, %q)", root, remote, sha)
				}
				return tt.runs, nil
			}}
			err := e.ciCheck("/r", "upstream", "0123456789")
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != tt.want {
				t.Errorf("ciCheck = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCICheckFetchFails(t *testing.T) {
	t.Parallel()
	e := &env{fetchCommitRuns: func(*env, string, string, string) ([]gh.Run, error) {
		return nil, errors.New("HTTP 401")
	}}
	if err := e.ciCheck("/r", "origin", "0123456789"); err == nil || err.Error() != "listing the CI runs of commit 0123456: HTTP 401" {
		t.Errorf("ciCheck = %v", err)
	}
}

// releaseFixture is a repository whose origin has v0.1.0 and the later
// merged pull request #2. GitHub's answers come from runs, the CI runs of
// every commit, and prs, the release pull requests.
type releaseFixture struct {
	e     *env
	root  string
	argvs *[][]string
	runs  []gh.Run
	prs   []gh.HeadPR
	// reran is each run id that rerunRun got. A rerun moves the run in
	// runs to its next attempt, which ends as rerunEnds[id], or success.
	reran     []int64
	rerunEnds map[int64]string
	// rerunPolls is how many reads of a rerun run show it in progress.
	rerunPolls int
	sleeps     int
}

var greenRun = gh.Run{ID: 1, Workflow: "ci", Status: "completed", Conclusion: "success", URL: "https://x/runs/1"}

func newReleaseFixture(t *testing.T) *releaseFixture {
	t.Helper()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	f := &releaseFixture{e: e, argvs: fakeStart(t, e, "windows"), runs: []gh.Run{greenRun}}
	mustGit(t, dir, "config", "user.name", "t")
	mustGit(t, dir, "config", "user.email", "t@example.com")
	commitAll(t, dir, "feat: first (#1)")
	mustGit(t, dir, "tag", "v0.1.0")
	commitAll(t, dir, "feat: second (#2)")
	mustGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/main", "refs/tags/v0.1.0")
	root, err := e.startRoot()
	if err != nil {
		t.Fatal(err)
	}
	f.root = root
	e.ghRepo = func(*env, string, string) (string, string, error) { return "github.com", "github.com/o/r", nil }
	e.fetchCommitRuns = func(*env, string, string, string) ([]gh.Run, error) { return f.runs, nil }
	e.fetchReleasePRs = func(*env, string, string, string) ([]gh.HeadPR, error) { return f.prs, nil }
	e.rerunRun = func(_ *env, _, _ string, id int64) error {
		f.reran = append(f.reran, id)
		i := slices.IndexFunc(f.runs, func(r gh.Run) bool { return r.ID == id })
		if i < 0 {
			return fmt.Errorf("run %d is missing", id)
		}
		end := f.rerunEnds[id]
		if end == "" {
			end = "success"
		}
		f.runs[i].Attempt++
		f.runs[i].Status, f.runs[i].Conclusion = "completed", end
		if f.rerunPolls > 0 {
			f.runs[i].Status, f.runs[i].Conclusion = "in_progress", ""
		}
		return nil
	}
	e.fetchRun = func(_ *env, _, _ string, id int64) (gh.Run, error) {
		i := slices.IndexFunc(f.runs, func(r gh.Run) bool { return r.ID == id })
		if i < 0 {
			return gh.Run{}, fmt.Errorf("run %d is missing", id)
		}
		run := f.runs[i]
		if run.Status == "in_progress" {
			if f.rerunPolls--; f.rerunPolls == 0 {
				end := f.rerunEnds[id]
				if end == "" {
					end = "success"
				}
				f.runs[i].Status, f.runs[i].Conclusion = "completed", end
			}
		}
		return run, nil
	}
	e.sleep = func(context.Context, time.Duration) bool { f.sleeps++; return true }
	e.closingIssues = func(_ *env, _, _ string, prs []int) (string, []gh.ClosedIssue, error) {
		var issues []gh.ClosedIssue
		for _, n := range prs {
			issues = append(issues, gh.ClosedIssue{Number: n + 10, Title: fmt.Sprintf("Issue %d", n+10), Labels: []string{"feat"}})
		}
		return "https://github.com/o/r", issues, nil
	}
	return f
}

func (f *releaseFixture) run(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := f.e.run(append([]string{"release"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func (f *releaseFixture) worktree() string { return session.ReleaseDir(f.root, "v0.2.0") }

// cut runs release v0.2.0 without a release pull request, and checks the
// cut.
func (f *releaseFixture) cut(t *testing.T) {
	t.Helper()
	code, _, stderr := f.run("v0.2.0")
	if code != 0 || stderr != "" {
		t.Fatalf("release v0.2.0 = %d, stderr %q", code, stderr)
	}
	f.checkCut(t, 1)
}

// checkCut checks that the release branch holds one cut commit on top of
// origin's main, and that the last of sessions opened sessions is the
// release session.
func (f *releaseFixture) checkCut(t *testing.T, sessions int) {
	t.Helper()
	wt := f.worktree()
	if got := mustGit(t, wt, "log", "--format=%s", "origin/main..HEAD"); got != "chore: cut the v0.2.0 section in CHANGELOG.md\n" {
		t.Errorf("commits on the branch = %q", got)
	}
	if got := mustGit(t, wt, "branch", "--show-current"); got != "chore/release-v0.2.0\n" {
		t.Errorf("branch = %q", got)
	}
	if len(*f.argvs) != sessions {
		t.Fatalf("opened %d sessions, want %d", len(*f.argvs), sessions)
	}
	argv := (*f.argvs)[sessions-1]
	i := slices.Index(argv, "--prompt-file")
	if !slices.Contains(argv, "release") || i < 0 {
		t.Fatalf("session argv = %q, want a release session with a prompt file", argv)
	}
	if prompt := readFile(t, argv[i+1]); !strings.HasPrefix(prompt, "release v0.2.0\n") {
		t.Errorf("prompt = %q", prompt)
	}
	records, err := f.e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(records, func(r session.Session) bool { return r.Mode == "release" && f.e.samePath(r.Worktree, wt) }) {
		t.Errorf("records = %+v, want a release session in %s", records, wt)
	}
}

func TestReleaseCut(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(t)
	f.cut(t)
	if got := readFile(t, filepath.Join(f.worktree(), "CHANGELOG.md")); !strings.Contains(got, "## v0.2.0\n\n### Features\n\n- Issue 12 ([#12](https://github.com/o/r/issues/12)).\n") {
		t.Errorf("CHANGELOG.md = %q", got)
	}
	code, stdout, stderr := f.run("v0.2.0")
	if want := "the release session for v0.2.0 works in " + f.worktree() + ", and has yet to open the pull request\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("second run = %d, stdout %q, stderr %q, want 0 and %q", code, stdout, stderr, want)
	}
	if len(*f.argvs) != 1 {
		t.Errorf("the second run opened a session")
	}
}

func TestReleaseRefusesRedCI(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(t)
	f.runs = []gh.Run{{ID: 9, Workflow: "ci", Status: "completed", Conclusion: "failure", URL: "https://x/runs/9"}}
	code, _, stderr := f.run("v0.2.0")
	if code != 1 || !strings.HasSuffix(stderr, "has CI runs that failed or are still running:\n  ci run 9 is failure: https://x/runs/9\n") {
		t.Errorf("release = %d, stderr %q", code, stderr)
	}
	if _, err := os.Stat(f.worktree()); !os.IsNotExist(err) || len(*f.argvs) != 0 {
		t.Errorf("a refused release created %s or opened a session: %v", f.worktree(), err)
	}
}

func TestReleaseFailedCutRemovesWorktree(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(t)
	code, _, stderr := f.run("v0.3.0")
	if code != 1 || stderr != "bot-sessions release: v0.3.0 skips a version after v0.1.0\n" {
		t.Errorf("release v0.3.0 = %d, stderr %q", code, stderr)
	}
	if _, err := os.Stat(session.ReleaseDir(f.root, "v0.3.0")); !os.IsNotExist(err) {
		t.Errorf("the worktree stayed: %v", err)
	}
	if got := mustGit(t, f.root, "branch", "--list", "chore/release-v0.3.0"); got != "" {
		t.Errorf("the branch stayed: %q", got)
	}
}

func TestReleaseWaitsForOpenPR(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(t)
	head := strings.TrimSpace(mustGit(t, f.root, "rev-parse", "origin/main"))
	f.prs = []gh.HeadPR{{Number: 7, State: "OPEN", URL: "https://x/pull/7", HeadSHA: head}}
	code, stdout, stderr := f.run("v0.2.0")
	if want := "the release pull request #7 is open and contains origin's head: https://x/pull/7\nafter it merges, run: bot-sessions release v0.2.0\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("release = %d, stdout %q, stderr %q, want 0 and %q", code, stdout, stderr, want)
	}
	if len(*f.argvs) != 0 {
		t.Error("release opened a session while the pull request waits")
	}
}

func TestReleaseRecutsAfterMainMoves(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(t)
	f.cut(t)
	wt := f.worktree()
	mustGit(t, wt, "push", "-q", "origin", "HEAD:refs/heads/chore/release-v0.2.0")
	f.prs = []gh.HeadPR{{Number: 7, State: "OPEN", URL: "https://x/pull/7", HeadSHA: strings.TrimSpace(mustGit(t, wt, "rev-parse", "HEAD"))}}
	commitAll(t, f.root, "fix: third (#3)")
	mustGit(t, f.root, "push", "-q", "origin", "HEAD:refs/heads/main")
	code, stdout, stderr := f.run("v0.2.0")
	if code != 0 || !strings.HasPrefix(stdout, "origin moved after the release pull request #7; cutting v0.2.0 again\nclosing the release session for release-v0.2.0\n") {
		t.Errorf("release = %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	f.checkCut(t, 2)
	if got := readFile(t, filepath.Join(wt, "CHANGELOG.md")); !strings.Contains(got, "Issue 13") {
		t.Errorf("CHANGELOG.md lacks the new pull request's issue:\n%s", got)
	}
}

func TestReleaseTagsMergeCommit(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(t)
	f.cut(t)
	mustGit(t, f.worktree(), "push", "-q", "origin", "HEAD:refs/heads/chore/release-v0.2.0")
	merge := strings.TrimSpace(mustGit(t, f.root, "rev-parse", "origin/main"))
	f.prs = []gh.HeadPR{{Number: 7, State: "MERGED", MergeCommit: merge}}
	code, stdout, stderr := f.run("v0.2.0")
	if want := "tagged v0.2.0 at " + merge[:7] + " and pushed it to origin\nclosing the release session for release-v0.2.0\n"; code != 0 || !strings.HasPrefix(stdout, want) || stderr != "" {
		t.Errorf("release = %d, stdout %q, stderr %q, want 0 and %q", code, stdout, stderr, want)
	}
	if got := mustGit(t, f.root, "ls-remote", "--tags", "origin", "refs/tags/v0.2.0"); !strings.HasPrefix(got, merge) {
		t.Errorf("origin's tag = %q, want %s", got, merge)
	}
	if _, err := os.Stat(f.worktree()); !os.IsNotExist(err) {
		t.Errorf("the release worktree stayed: %v", err)
	}
	if f.reran != nil {
		t.Errorf("release reran %v after a green CI run", f.reran)
	}
	code, _, stderr = f.run("v0.2.0")
	if code != 1 || stderr != "bot-sessions release: v0.2.0 already exists on origin\n" {
		t.Errorf("release after the tag = %d, stderr %q", code, stderr)
	}
}

func TestReleaseRefusesRedMergeCommit(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(t)
	merge := strings.TrimSpace(mustGit(t, f.root, "rev-parse", "origin/main"))
	f.prs = []gh.HeadPR{{Number: 7, State: "MERGED", MergeCommit: merge}}
	f.runs = []gh.Run{{ID: 4, Workflow: "ci", Status: "in_progress", URL: "https://x/runs/4"}}
	code, _, stderr := f.run("v0.2.0")
	if code != 1 || !strings.HasSuffix(stderr, "  ci run 4 is in_progress: https://x/runs/4\n") {
		t.Errorf("release = %d, stderr %q", code, stderr)
	}
	if got := mustGit(t, f.root, "tag", "--list", "v0.2.0"); got != "" {
		t.Errorf("release tagged a commit whose CI is pending: %q", got)
	}
	if f.reran != nil {
		t.Errorf("release reran %v while CI was running", f.reran)
	}
}

func TestReleaseRerunsCanceledMergeCommitCI(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(t)
	merge := strings.TrimSpace(mustGit(t, f.root, "rev-parse", "origin/main"))
	f.prs = []gh.HeadPR{{Number: 7, State: "MERGED", MergeCommit: merge}}
	f.runs = []gh.Run{{ID: 4, Workflow: "ci", Status: "completed", Conclusion: "cancelled", URL: "https://x/runs/4", HeadBranch: "main", Attempt: 1}}
	code, stdout, stderr := f.run("v0.2.0")
	want := "reran ci run 4, which was cancelled: https://x/runs/4\ntagged v0.2.0 at " + merge[:7] + " and pushed it to origin\n"
	if code != 0 || stdout != want || stderr != "" {
		t.Errorf("release = %d, stdout %q, stderr %q, want 0 and %q", code, stdout, stderr, want)
	}
	if !slices.Equal(f.reran, []int64{4}) {
		t.Errorf("reran %v, want [4]", f.reran)
	}
	if got := mustGit(t, f.root, "ls-remote", "--tags", "origin", "refs/tags/v0.2.0"); !strings.HasPrefix(got, merge) {
		t.Errorf("origin's tag = %q, want %s", got, merge)
	}
}

func TestReleaseWaitsForRerunCI(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(t)
	merge := strings.TrimSpace(mustGit(t, f.root, "rev-parse", "origin/main"))
	f.prs = []gh.HeadPR{{Number: 7, State: "MERGED", MergeCommit: merge}}
	f.runs = []gh.Run{{ID: 4, Workflow: "ci", Status: "completed", Conclusion: "cancelled", URL: "https://x/runs/4", HeadBranch: "main", Attempt: 1}}
	f.rerunPolls = 2
	code, _, stderr := f.run("v0.2.0")
	if code != 0 || stderr != "" || f.sleeps != 2 {
		t.Errorf("release = %d, stderr %q, after %d sleeps, want 0 after 2", code, stderr, f.sleeps)
	}
	if got := mustGit(t, f.root, "ls-remote", "--tags", "origin", "refs/tags/v0.2.0"); !strings.HasPrefix(got, merge) {
		t.Errorf("origin's tag = %q, want %s", got, merge)
	}
}

func TestReleaseStopsWaitingForRerunCI(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(t)
	merge := strings.TrimSpace(mustGit(t, f.root, "rev-parse", "origin/main"))
	f.prs = []gh.HeadPR{{Number: 7, State: "MERGED", MergeCommit: merge}}
	f.runs = []gh.Run{{ID: 4, Workflow: "ci", Status: "completed", Conclusion: "cancelled", URL: "https://x/runs/4", HeadBranch: "main", Attempt: 1}}
	f.rerunPolls = 2
	f.e.sleep = func(context.Context, time.Duration) bool { return false }
	code, _, stderr := f.run("v0.2.0")
	if want := "bot-sessions release: stopped waiting for ci run 4: https://x/runs/4\n"; code != 1 || stderr != want {
		t.Errorf("release = %d, stderr %q, want 1 and %q", code, stderr, want)
	}
	if got := mustGit(t, f.root, "tag", "--list", "v0.2.0"); got != "" {
		t.Errorf("local tags = %q, want none", got)
	}
	if got := mustGit(t, f.root, "ls-remote", "--tags", "origin", "refs/tags/v0.2.0"); got != "" {
		t.Errorf("origin's tags = %q, want none", got)
	}
}

func TestReleaseRefusesFailedRerun(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(t)
	merge := strings.TrimSpace(mustGit(t, f.root, "rev-parse", "origin/main"))
	f.prs = []gh.HeadPR{{Number: 7, State: "MERGED", MergeCommit: merge}}
	f.runs = []gh.Run{{ID: 4, Workflow: "ci", Status: "completed", Conclusion: "failure", URL: "https://x/runs/4", HeadBranch: "main", Attempt: 1}}
	f.rerunEnds = map[int64]string{4: "failure"}
	code, _, stderr := f.run("v0.2.0")
	if code != 1 || !strings.HasSuffix(stderr, "  ci run 4 is failure: https://x/runs/4\n") {
		t.Errorf("release = %d, stderr %q", code, stderr)
	}
	if !slices.Equal(f.reran, []int64{4}) {
		t.Errorf("reran %v, want [4]", f.reran)
	}
	if got := mustGit(t, f.root, "tag", "--list", "v0.2.0"); got != "" {
		t.Errorf("local tags = %q, want none", got)
	}
	if got := mustGit(t, f.root, "ls-remote", "--tags", "origin", "refs/tags/v0.2.0"); got != "" {
		t.Errorf("origin's tags = %q, want none", got)
	}
}

func TestCIRuns(t *testing.T) {
	t.Parallel()
	ci := gh.Run{ID: 1, HeadBranch: "main"}
	tagRun := gh.Run{ID: 2, HeadBranch: "v0.2.0"}
	if got := ciRuns([]gh.Run{ci, tagRun}, "v0.2.0"); !slices.Equal(got, []gh.Run{ci}) {
		t.Errorf("ciRuns = %+v, want only the run on main", got)
	}
	if got := ciRuns([]gh.Run{ci, tagRun}, "v0.3.0"); len(got) != 2 {
		t.Errorf("ciRuns for another tag = %+v, want both runs", got)
	}
}

func TestReleaseNotesAndUsage(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "CHANGELOG.md"), "# Changelog\n\n## v0.1.0\n\n### Features\n\n- First ([#1](https://github.com/o/r/issues/1)).\n")
	e := testEnv(t, dir)
	for _, tt := range []struct {
		args           []string
		code           int
		stdout, stderr string
	}{
		{[]string{"--notes", "v0.1.0"}, 0, "### Features\n\n- First ([#1](https://github.com/o/r/issues/1)).\n", ""},
		{[]string{"--notes", "v0.2.0"}, 1, "", "bot-sessions release: CHANGELOG.md lacks a section for v0.2.0\n"},
		{[]string{"1.0"}, 2, "", "bot-sessions release: 1.0 lacks the form v<major>.<minor>.<patch>[-alpha|-beta|-rc]\nusage: bot-sessions release [--notes] TAG\n"},
		{nil, 2, "", "usage: bot-sessions release [--notes] TAG\n"},
	} {
		var stdout, stderr bytes.Buffer
		code := e.run(append([]string{"release"}, tt.args...), &stdout, &stderr)
		if code != tt.code || stdout.String() != tt.stdout || stderr.String() != tt.stderr {
			t.Errorf("release %q = %d, stdout %q, stderr %q, want %d, %q, %q", tt.args, code, stdout.String(), stderr.String(), tt.code, tt.stdout, tt.stderr)
		}
	}
}

func TestReleaseClosesSessionAfterTagExists(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(t)
	f.cut(t)
	mustGit(t, f.worktree(), "push", "-q", "origin", "HEAD:refs/heads/chore/release-v0.2.0")
	mustGit(t, f.root, "tag", "v0.2.0", "origin/main")
	mustGit(t, f.root, "push", "-q", "origin", "refs/tags/v0.2.0")
	code, stdout, stderr := f.run("v0.2.0")
	if code != 1 || stderr != "bot-sessions release: v0.2.0 already exists on origin\n" || !strings.HasPrefix(stdout, "closing the release session for release-v0.2.0\n") {
		t.Errorf("release = %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if f.reran != nil {
		t.Errorf("release reran %v without a failed tag run", f.reran)
	}
	if _, err := os.Stat(f.worktree()); !os.IsNotExist(err) {
		t.Errorf("the release worktree stayed: %v", err)
	}
}

// pushTag pushes v0.2.0 at origin's main, with a canceled ci run and a
// failed release run on that commit.
func (f *releaseFixture) pushTag(t *testing.T) {
	t.Helper()
	mustGit(t, f.root, "tag", "v0.2.0", "origin/main")
	mustGit(t, f.root, "push", "-q", "origin", "refs/tags/v0.2.0")
	f.runs = []gh.Run{
		{ID: 4, Workflow: "ci", Status: "completed", Conclusion: "cancelled", URL: "https://x/runs/4", HeadBranch: "main", Attempt: 1},
		{ID: 9, Workflow: "release", Status: "completed", Conclusion: "failure", URL: "https://x/runs/9", HeadBranch: "v0.2.0", Attempt: 1},
	}
}

func TestReleaseRerunsFailedTagRun(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(t)
	f.pushTag(t)
	code, stdout, stderr := f.run("v0.2.0")
	want := "reran ci run 4, which was cancelled: https://x/runs/4\nreran release run 9, which failed: https://x/runs/9\n"
	if code != 0 || stdout != want || stderr != "" {
		t.Errorf("release = %d, stdout %q, stderr %q, want 0 and %q", code, stdout, stderr, want)
	}
	if !slices.Equal(f.reran, []int64{4, 9}) {
		t.Errorf("reran %v, want [4 9]", f.reran)
	}
}

func TestReleaseKeepsTagRunWhenCIRerunFails(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(t)
	f.pushTag(t)
	f.rerunEnds = map[int64]string{4: "failure"}
	code, _, stderr := f.run("v0.2.0")
	if code != 1 || !strings.HasSuffix(stderr, "  ci run 4 is failure: https://x/runs/4\n") {
		t.Errorf("release = %d, stderr %q", code, stderr)
	}
	if !slices.Equal(f.reran, []int64{4}) {
		t.Errorf("reran %v, want only the ci run 4", f.reran)
	}
}

func TestReleaseKeepsPassingOrRunningTagRun(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"in_progress", "completed"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			f := newReleaseFixture(t)
			f.pushTag(t)
			f.runs[1].Status, f.runs[1].Conclusion = status, ""
			if status == "completed" {
				f.runs[1].Conclusion = "success"
			}
			code, _, stderr := f.run("v0.2.0")
			if code != 1 || stderr != "bot-sessions release: v0.2.0 already exists on origin\n" || f.reran != nil {
				t.Errorf("release = %d, stderr %q, reran %v, want 1, already exists, and no reruns", code, stderr, f.reran)
			}
		})
	}
}

func TestReleaseRefusesInsideSession(t *testing.T) {
	t.Setenv(worktreeEnv, t.TempDir())
	e := testEnv(t, t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"release", "v0.2.0"}, &stdout, &stderr); code != 1 || stderr.String() != "bot-sessions release: run it in a terminal outside the sessions that bot-sessions opens\n" {
		t.Errorf("release = %d, stderr %q", code, stderr.String())
	}
}

func TestReleaseKeepsWorktreeOfOpenedTab(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(t)
	wrapperRun(t, f.e, time.Minute, func(r *session.Session) { r.Error, r.Started = "boom", time.Now() })
	code, _, stderr := f.run("v0.2.0")
	if code != 1 || !strings.Contains(stderr, "failed to start: boom") {
		t.Errorf("release = %d, stderr %q", code, stderr)
	}
	if _, err := os.Stat(f.worktree()); err != nil {
		t.Errorf("the worktree of a tab that opened was removed: %v", err)
	}
	wrapperRun(t, f.e, 0, nil)
	code, stdout, stderr := f.run("v0.2.0")
	if want := "the release session for v0.2.0 failed to start: "; code != 0 || !strings.HasPrefix(stdout, want) || stderr != "" {
		t.Errorf("release after the failed start = %d, stdout %q, stderr %q, want 0 and %q", code, stdout, stderr, want)
	}
	f.checkCut(t, 2)
}

func TestReleaseRemovesWorktreeOfUnopenedTab(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(t)
	f.e.newRunner(f.e).(*fakeRunner).fail = func([]string) error { return errors.New("no terminal") }
	if code, _, stderr := f.run("v0.2.0"); code != 1 || !strings.Contains(stderr, "no terminal") {
		t.Errorf("release = %d, stderr %q", code, stderr)
	}
	if _, err := os.Stat(f.worktree()); !os.IsNotExist(err) {
		t.Errorf("the worktree of a tab that never opened stayed: %v", err)
	}
	if got := mustGit(t, f.root, "branch", "--list", "chore/release-v0.2.0"); got != "" {
		t.Errorf("the branch stayed: %q", got)
	}
}

func TestChangelogWrapsEveryCommand(t *testing.T) {
	t.Parallel()
	cmds := allCommands(newRootCmd(&env{}, io.Discard, io.Discard))
	if len(cmds) == 0 {
		t.Fatal("found no commands")
	}
	for _, c := range cmds {
		want := "Run `" + c.CommandPath() + "` now"
		if got := changelog.CodeSpans("Run " + c.CommandPath() + " now"); got != want {
			t.Errorf("CodeSpans = %q, want %q", got, want)
		}
	}
}
