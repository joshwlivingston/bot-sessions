package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestRoot(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := Root(sub)
	if err != nil || !samePath(got, dir) {
		t.Errorf("Root(%s) = %q, %v, want %q", sub, got, err, dir)
	}
	outside := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(outside))
	if got, err := Root(outside); err == nil || err.Error() != "not inside a Git repository" {
		t.Errorf("Root outside a repository = %q, %v, want error %q", got, err, "not inside a Git repository")
	}
}

func samePath(a, b string) bool {
	ea, _ := filepath.EvalSymlinks(a)
	eb, _ := filepath.EvalSymlinks(b)
	return strings.EqualFold(filepath.Clean(ea), filepath.Clean(eb))
}

func TestParseWorktrees(t *testing.T) {
	tests := []struct {
		name, out string
		want      []worktree
	}{
		{
			name: "plain",
			out:  "worktree /r\nHEAD abc\nbranch refs/heads/main\n\nworktree /r/wt\nHEAD def\ndetached\n",
			want: []worktree{{path: "/r", branch: "refs/heads/main"}, {path: "/r/wt"}},
		},
		{
			name: "bare",
			out:  "worktree /r.git\r\nbare\r\n\r\nworktree /r/main\r\nHEAD abc\r\nbranch refs/heads/main\r\n",
			want: []worktree{{path: "/r.git", bare: true}, {path: "/r/main", branch: "refs/heads/main"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseWorktrees(tt.out); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("parseWorktrees = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	if err := Run(dir, "status", "--porcelain"); err != nil {
		t.Errorf("Run(status) = %v, want nil", err)
	}
	err := Run(dir, "rev-parse", "--verify", "nosuchref")
	if err == nil || !strings.HasPrefix(err.Error(), "git rev-parse --verify nosuchref: exit status 128: fatal:") {
		t.Errorf("Run(rev-parse nosuchref) = %v, want git's output in the error", err)
	}
}

func TestOutputLeavesOutStderr(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	out, err := Output(dir, "rev-parse", "--git-dir")
	if err != nil || out != ".git" {
		t.Errorf("Output(rev-parse --git-dir) = %q, %v, want .git", out, err)
	}
	_, err = Output(dir, "rev-parse", "--verify", "nosuchref")
	if err == nil || err.Error() != "exit status 128" {
		t.Errorf("Output(rev-parse nosuchref) = %v, want exit status 128", err)
	}
}

func TestRemoteRepoSkipsSSHConfig(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "remote", "add", "fork", "git@github-work:me/n.git")
	if got := RemoteRepo(dir, "fork"); got != "me/n" {
		t.Errorf("RemoteRepo = %q, want me/n", got)
	}
	if got := RemoteRepo(dir, "missing"); got != "" {
		t.Errorf("RemoteRepo of a missing remote = %q, want empty", got)
	}
}

func TestWorktreeErrors(t *testing.T) {
	outside := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(outside))
	t.Setenv("LC_ALL", "C")
	if _, err := AllWorktreePaths(outside); err == nil || err.Error() != "exit status 128" {
		t.Errorf("AllWorktreePaths outside a repository = %v, want exit status 128", err)
	}
	if _, err := WorktreePaths(outside); err == nil || err.Error() != "not inside a Git repository" {
		t.Errorf("WorktreePaths outside a repository = %v, want %q", err, "not inside a Git repository")
	}
}

func TestMissingGit(t *testing.T) {
	old := Command
	t.Cleanup(func() { Command = old })
	Command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "git-does-not-exist", args...)
	}
	if _, err := Output("", "status"); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("Output without git = %v, want exec's error", err)
	}
	if err := Run("", "status"); !errors.Is(err, exec.ErrNotFound) || !strings.HasPrefix(err.Error(), "git status: ") {
		t.Errorf("Run without git = %v, want exec's error after git status", err)
	}
	if _, err := Root(""); err != ErrNotInstalled {
		t.Errorf("Root without git = %v, want %v", err, ErrNotInstalled)
	}
	if _, err := WorktreePaths(""); err != ErrNotInstalled {
		t.Errorf("WorktreePaths without git = %v, want %v", err, ErrNotInstalled)
	}
}
