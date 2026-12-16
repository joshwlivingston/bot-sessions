package changes

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/git"
)

func gitRepo(t *testing.T) (string, func(args ...string) string) {
	dir := t.TempDir()
	gitRun := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	gitRun("init", "-q")
	return dir, gitRun
}

func commit(gitRun func(args ...string) string, subject string) (full, short string) {
	gitRun("commit", "-q", "--allow-empty", "-m", subject)
	return gitRun("rev-parse", "HEAD"), gitRun("rev-parse", "--short", "HEAD")
}

func TestSince(t *testing.T) {
	t.Parallel()
	dir, gitRun := gitRepo(t)
	a, _ := commit(gitRun, "feat: first")
	b, bShort := commit(gitRun, "feat: second (#2)")
	c, cShort := commit(gitRun, "fix: third (#3)")
	for _, tt := range []struct {
		results map[string]string
		want    string
	}{
		{
			map[string]string{c: "failure", a: "success"},
			"Commits since the last green run:\n" + cShort + " fix: third (#3)\n" + bShort + " feat: second (#2)\n\nPull requests:\n#3\n#2\n",
		},
		{
			map[string]string{c: "failure", b: "success", a: "success"},
			"Commits since the last green run:\n" + cShort + " fix: third (#3)\n\nPull requests:\n#3\n",
		},
	} {
		got, err := Since(git.Git{}, dir, c, tt.results)
		if err != nil || got != tt.want {
			t.Errorf("Since with results %v = %q, %v, want %q", tt.results, got, err, tt.want)
		}
	}
}

func TestSinceWithoutGreenRun(t *testing.T) {
	t.Parallel()
	dir, gitRun := gitRepo(t)
	a, _ := commit(gitRun, "feat: first")
	c, cShort := commit(gitRun, "fix: second (#2)")
	got, err := Since(git.Git{}, dir, c, map[string]string{c: "failure", a: "failure"})
	want := "No earlier commit passed the tests.\n\nCommits:\n" + cShort + "\n"
	if err != nil || got != want {
		t.Errorf("Since = %q, %v, want %q", got, err, want)
	}
}

func TestSinceUnknownCommit(t *testing.T) {
	t.Parallel()
	dir, gitRun := gitRepo(t)
	commit(gitRun, "feat: first")
	_, err := Since(git.Git{}, dir, "0000000000000000000000000000000000000000", nil)
	if err == nil || !strings.HasPrefix(err.Error(), "git log --first-parent 0000000000000000000000000000000000000000: ") || !strings.Contains(err.Error(), "fatal: ") {
		t.Errorf("Since on an unknown commit = %v, want a git log error with git's message", err)
	}
}
