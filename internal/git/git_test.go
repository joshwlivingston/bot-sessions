package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/gittest"
)

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// TestMain unsets a developer's own gh.TokenEnv, and runs git without the
// developer's Git configuration, so neither can change the tests.
func TestMain(m *testing.M) {
	os.Unsetenv(gh.TokenEnv)
	os.Exit(gittest.Run(m.Run))
}

func TestCommandUsesBotSessionsToken(t *testing.T) {
	var got []string
	var last *exec.Cmd
	g := Git{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		got = args
		last = exec.CommandContext(ctx, "git", args...)
		last.Dir = dir
		return last
	}}
	t.Run("set", func(t *testing.T) {
		t.Setenv(gh.TokenEnv, "bot")
		cmd := g.Cmd("", "fetch", "origin")
		if want := []string{"-c", "credential.https://github.com.helper=", "-c", "credential.https://github.com.helper=!gh auth git-credential", "fetch", "origin"}; !slices.Equal(got, want) {
			t.Errorf("args = %q, want %q", got, want)
		}
		if !slices.Contains(cmd.Env, "GH_TOKEN=bot") || !slices.Contains(cmd.Env, "GH_ENTERPRISE_TOKEN=bot") {
			t.Errorf("environment lacks GH_TOKEN=bot and GH_ENTERPRISE_TOKEN=bot")
		}
		dir := t.TempDir()
		mustGit(t, dir, "init", "-q")
		if err := g.CheckRepo(dir); err != nil || !slices.Contains(last.Env, "GH_TOKEN=bot") {
			t.Errorf("CheckRepo = %v, want nil and GH_TOKEN=bot in git's environment", err)
		}
	})
	t.Run("unset", func(t *testing.T) {
		t.Setenv(gh.TokenEnv, "")
		cmd := g.Cmd("", "fetch", "origin")
		if want := []string{"fetch", "origin"}; !slices.Equal(got, want) {
			t.Errorf("args = %q, want %q", got, want)
		}
		if cmd.Env != nil {
			t.Errorf("environment = %q, want the inherited one", cmd.Env)
		}
	})
}

func TestRoot(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := (Git{}).Root(sub)
	if err != nil || !samePath(got, dir) {
		t.Errorf("Root(%s) = %q, %v, want %q", sub, got, err, dir)
	}
	outside := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(outside))
	if got, err := (Git{}).Root(outside); err == nil || err.Error() != "not inside a Git repository" {
		t.Errorf("Root outside a repository = %q, %v, want error %q", got, err, "not inside a Git repository")
	}
}

func TestCommonDir(t *testing.T) {
	dir := commitRepo(t)
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(t.TempDir(), "linked")
	mustGit(t, dir, "worktree", "add", "-q", "--detach", linked)
	want := filepath.Join(dir, ".git")
	for _, in := range []string{sub, linked} {
		if got, err := (Git{}).CommonDir(in); err != nil || !samePath(got, want) {
			t.Errorf("CommonDir(%s) = %q, %v, want %q", in, got, err, want)
		}
	}
	outside := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(outside))
	if got, err := (Git{}).CommonDir(outside); err == nil || err.Error() != "not inside a Git repository" {
		t.Errorf("CommonDir outside a repository = %q, %v, want error %q", got, err, "not inside a Git repository")
	}
}

func samePath(a, b string) bool {
	ea, _ := filepath.EvalSymlinks(a)
	eb, _ := filepath.EvalSymlinks(b)
	return strings.EqualFold(filepath.Clean(ea), filepath.Clean(eb))
}

func TestParseWorktrees(t *testing.T) {
	t.Parallel()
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
		{
			name: "prunable",
			out:  "worktree /r\nbranch refs/heads/main\n\nworktree /r/gone\nbranch refs/heads/a\nprunable gitdir file points to non-existent location\n\nworktree /r/bare\nprunable\n",
			want: []worktree{{path: "/r", branch: "refs/heads/main"}, {path: "/r/gone", branch: "refs/heads/a", prunable: true}, {path: "/r/bare", prunable: true}},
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

func TestBranchWorktree(t *testing.T) {
	t.Parallel()
	dir := commitRepo(t)
	linked := filepath.Join(t.TempDir(), "linked")
	mustGit(t, dir, "worktree", "add", "-q", "-b", "feat/x", linked)
	mustGit(t, dir, "branch", "feat/y")
	g := Git{}
	for _, tc := range []struct{ branch, want string }{
		{"feat/x", linked},
		{"main", dir},
		{"feat/y", ""},
	} {
		got, err := g.BranchWorktree(dir, tc.branch)
		if err != nil {
			t.Fatalf("BranchWorktree(%s): %v", tc.branch, err)
		}
		if !samePath(got, tc.want) {
			t.Errorf("BranchWorktree(%s) = %q, want %q", tc.branch, got, tc.want)
		}
	}
	if err := os.RemoveAll(linked); err != nil {
		t.Fatal(err)
	}
	if got, err := g.BranchWorktree(dir, "feat/x"); err != nil || got != "" {
		t.Errorf("BranchWorktree(feat/x) after its folder is gone = %q, %v, want \"\"", got, err)
	}
}

func TestPruneWorktrees(t *testing.T) {
	t.Parallel()
	dir := commitRepo(t)
	parent := t.TempDir()
	gone := filepath.Join(parent, "gone")
	live := filepath.Join(parent, "live")
	locked := filepath.Join(parent, "locked")
	for _, wt := range []string{gone, live, locked} {
		mustGit(t, dir, "worktree", "add", "-q", "--detach", wt)
	}
	mustGit(t, dir, "worktree", "lock", locked)
	for _, wt := range []string{gone, locked} {
		if err := os.RemoveAll(wt); err != nil {
			t.Fatal(err)
		}
	}
	got, err := (Git{}).PrunableWorktrees(dir)
	if err != nil || len(got) != 1 || !samePath(got[0], gone) {
		t.Fatalf("PrunableWorktrees = %q, %v, want only %q", got, err, gone)
	}
	if err := (Git{}).PruneWorktrees(dir); err != nil {
		t.Fatalf("PruneWorktrees = %v", err)
	}
	paths, err := (Git{}).AllWorktreePaths(dir)
	has := func(want string) bool {
		return slices.ContainsFunc(paths, func(p string) bool { return samePath(p, want) })
	}
	if err != nil || len(paths) != 3 || !has(live) || !has(locked) {
		t.Errorf("worktrees after PruneWorktrees = %q, %v, want the main, %q and %q", paths, err, live, locked)
	}
	if got, err := (Git{}).PrunableWorktrees(dir); err != nil || got != nil {
		t.Errorf("PrunableWorktrees after PruneWorktrees = %q, %v, want none", got, err)
	}
}

func TestRun(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	if err := (Git{}).Run(dir, "status", "--porcelain"); err != nil {
		t.Errorf("Run(status) = %v, want nil", err)
	}
	err := (Git{}).Run(dir, "rev-parse", "--verify", "nosuchref")
	if err == nil || !strings.HasPrefix(err.Error(), "git rev-parse --verify nosuchref: exit status 128: fatal:") {
		t.Errorf("Run(rev-parse nosuchref) = %v, want git's output in the error", err)
	}
}

func TestOutputLeavesOutStderr(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	out, err := (Git{}).Output(dir, "rev-parse", "--git-dir")
	if err != nil || out != ".git" {
		t.Errorf("Output(rev-parse --git-dir) = %q, %v, want .git", out, err)
	}
	_, err = (Git{}).Output(dir, "rev-parse", "--verify", "nosuchref")
	if err == nil || err.Error() != "exit status 128" {
		t.Errorf("Output(rev-parse nosuchref) = %v, want exit status 128", err)
	}
}

func TestRemoteRepoSkipsSSHConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "remote", "add", "fork", "git@github-work:me/n.git")
	if got := (Git{}).RemoteRepo(dir, "fork"); got != "me/n" {
		t.Errorf("RemoteRepo = %q, want me/n", got)
	}
	if got := (Git{}).RemoteRepo(dir, "missing"); got != "" {
		t.Errorf("RemoteRepo of a missing remote = %q, want empty", got)
	}
}

func TestWorktreeErrors(t *testing.T) {
	outside := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(outside))
	t.Setenv("LC_ALL", "C")
	if _, err := (Git{}).AllWorktreePaths(outside); err == nil || err.Error() != "exit status 128" {
		t.Errorf("AllWorktreePaths outside a repository = %v, want exit status 128", err)
	}
	if _, err := (Git{}).WorktreePaths(outside); err == nil || err.Error() != "not inside a Git repository" {
		t.Errorf("WorktreePaths outside a repository = %v, want %q", err, "not inside a Git repository")
	}
}

func TestMissingGit(t *testing.T) {
	t.Parallel()
	g := Git{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "git-does-not-exist", args...)
	}}
	if _, err := g.Output("", "status"); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("Output without git = %v, want exec's error", err)
	}
	if err := g.Run("", "status"); !errors.Is(err, exec.ErrNotFound) || !strings.HasPrefix(err.Error(), "git status: ") {
		t.Errorf("Run without git = %v, want exec's error after git status", err)
	}
	if _, err := g.Root(""); err != ErrNotInstalled {
		t.Errorf("Root without git = %v, want %v", err, ErrNotInstalled)
	}
	if _, err := g.CommonDir(""); err != ErrNotInstalled {
		t.Errorf("CommonDir without git = %v, want %v", err, ErrNotInstalled)
	}
	if _, err := g.WorktreePaths(""); err != ErrNotInstalled {
		t.Errorf("WorktreePaths without git = %v, want %v", err, ErrNotInstalled)
	}
}

// commitRepo is a repository on main with one commit.
func commitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "init")
	return dir
}

func TestRemoteHeads(t *testing.T) {
	t.Parallel()
	dir := commitRepo(t)
	origin := t.TempDir()
	mustGit(t, origin, "init", "-q", "--bare", "-b", "main")
	mustGit(t, dir, "remote", "add", "origin", origin)
	if got, err := (Git{}).RemoteHeads(dir, "origin"); err != nil || len(got) != 0 {
		t.Errorf("RemoteHeads of a remote without branches = %q, %v, want none", got, err)
	}
	mustGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/main", "HEAD:refs/heads/dev")
	if got, err := (Git{}).RemoteHeads(dir, "origin"); err != nil || !reflect.DeepEqual(got, []string{"dev", "main"}) {
		t.Errorf("RemoteHeads = %q, %v, want [dev main]", got, err)
	}
	if _, err := (Git{}).RemoteHeads(dir, "nosuch"); err == nil || !strings.HasPrefix(err.Error(), "git ls-remote nosuch: exit status 128: ") {
		t.Errorf("RemoteHeads of a missing remote = %v, want the git ls-remote error", err)
	}
}

func TestDirtyAndUnpushed(t *testing.T) {
	dir := commitRepo(t)
	if dirty, err := (Git{}).Dirty(dir); err != nil || dirty {
		t.Errorf("Dirty of a clean tree = %v, %v, want false", dirty, err)
	}
	if n, err := (Git{}).Unpushed(dir); err != nil || n != 1 {
		t.Errorf("Unpushed without remotes = %d, %v, want 1", n, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if dirty, err := (Git{}).Dirty(dir); err != nil || !dirty {
		t.Errorf("Dirty with an untracked file = %v, %v, want true", dirty, err)
	}
	origin := t.TempDir()
	mustGit(t, origin, "init", "-q", "--bare", "-b", "main")
	mustGit(t, dir, "remote", "add", "origin", origin)
	mustGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/main")
	if n, err := (Git{}).Unpushed(dir); err != nil || n != 0 {
		t.Errorf("Unpushed after a push = %d, %v, want 0", n, err)
	}
	outside := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(outside))
	if _, err := (Git{}).Dirty(outside); err == nil {
		t.Error("Dirty outside a repository succeeded")
	}
}

func TestRemotes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	if got, err := (Git{}).Remotes(dir); err != nil || len(got) != 0 {
		t.Errorf("Remotes without remotes = %q, %v, want none", got, err)
	}
	mustGit(t, dir, "remote", "add", "upstream", "https://github.com/o/n.git")
	mustGit(t, dir, "remote", "add", "origin", "https://github.com/me/n.git")
	if got, err := (Git{}).Remotes(dir); err != nil || !reflect.DeepEqual(got, []string{"origin", "upstream"}) {
		t.Errorf("Remotes = %q, %v, want [origin upstream]", got, err)
	}
}

func TestConfigMatches(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	pattern := `^remote\..*\.gh-resolved$`
	if got, _ := (Git{}).ConfigMatches(dir, pattern); len(got) != 0 {
		t.Errorf("ConfigMatches without a match = %q, want none", got)
	}
	mustGit(t, dir, "config", "remote.origin.gh-resolved", "base")
	mustGit(t, dir, "config", "remote.upstream.url", "https://github.com/o/n.git")
	mustGit(t, dir, "config", "remote.upstream.gh-resolved", "o/n")
	want := []ConfigEntry{
		{Key: "remote.origin.gh-resolved", Value: "base"},
		{Key: "remote.upstream.gh-resolved", Value: "o/n"},
	}
	if got, err := (Git{}).ConfigMatches(dir, pattern); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("ConfigMatches = %q, %v, want %q", got, err, want)
	}
}

func TestCheckRepo(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	if err := (Git{}).CheckRepo(dir); err != nil {
		t.Errorf("CheckRepo in a repository = %v, want nil", err)
	}
	outside := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(outside))
	if err := (Git{}).CheckRepo(outside); !errors.Is(err, ErrNotRepository) {
		t.Errorf("CheckRepo outside a repository = %v, want %v", err, ErrNotRepository)
	}
}

func TestSubjects(t *testing.T) {
	t.Parallel()
	dir := commitRepo(t)
	mustGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "feat: second (#12)")
	if got, err := (Git{}).Subjects(dir, "HEAD"); err != nil || !reflect.DeepEqual(got, []string{"feat: second (#12)", "init"}) {
		t.Errorf("Subjects(HEAD) = %q, %v, want both subjects", got, err)
	}
	if got, err := (Git{}).Subjects(dir, "HEAD..HEAD"); err != nil || got != nil {
		t.Errorf("Subjects of an empty range = %q, %v, want none", got, err)
	}
	if _, err := (Git{}).Subjects(dir, "nosuch"); err == nil || !strings.HasPrefix(err.Error(), "git log --format=%s nosuch: exit status 128: fatal: ") {
		t.Errorf("Subjects of a missing ref = %v, want the git log error", err)
	}
}

func TestVersion(t *testing.T) {
	t.Parallel()
	if info, err := (Git{}).Version(); err != nil || !strings.HasPrefix(info.Line, "git version ") || len(info.Parts) < 2 {
		t.Errorf("Version() = %+v, %v, want git's version line and number", info, err)
	}
	failing := Git{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "git", "no-such-command")
	}}
	if info, err := failing.Version(); err == nil || info.Line != "" {
		t.Errorf("Version() when git fails = %+v, %v, want an error and no line", info, err)
	}
}

// resolvedTempDir is a new temp folder, spelled as git prints it.
func resolvedTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// samePaths reports whether a and b list the same paths, as samePath
// compares them. Files keeps links and short names that git resolves.
func samePaths(a, b []string) bool {
	return slices.EqualFunc(a, b, samePath)
}

// checkFiles compares each Files method with the git command that it
// replaces, in dir.
func checkFiles(t *testing.T, dir string) {
	t.Helper()
	g := Git{}
	f, err := OpenFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	wantCommon, err := g.CommonDir(dir)
	if err != nil || !samePath(f.Common, wantCommon) {
		t.Errorf("OpenFiles(%s).Common = %q, want %q, %v", dir, f.Common, wantCommon, err)
	}
	wantPaths, wantErr := g.WorktreePaths(dir)
	gotPaths, gotErr := f.WorktreePaths()
	if !samePaths(gotPaths, wantPaths) || fmt.Sprint(gotErr) != fmt.Sprint(wantErr) {
		t.Errorf("WorktreePaths in %s = %q, %v, want %q, %v", dir, gotPaths, gotErr, wantPaths, wantErr)
	}
	gotMain, gotErr := f.MainWorktree()
	wantMain := ""
	if len(wantPaths) > 0 {
		wantMain = wantPaths[0]
	}
	if (wantMain == "") != (gotMain == "") || wantMain != "" && !samePath(gotMain, wantMain) || fmt.Sprint(gotErr) != fmt.Sprint(wantErr) {
		t.Errorf("MainWorktree in %s = %q, %v, want %q, %v", dir, gotMain, gotErr, wantMain, wantErr)
	}
	wantRemotes, err := g.Remotes(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Remotes(); !slices.Equal(got, wantRemotes) {
		t.Errorf("Remotes in %s = %q, want %q", dir, got, wantRemotes)
	}
	for _, remote := range append(wantRemotes, "missing") {
		want, wantErr := g.Output(dir, "remote", "get-url", remote)
		got, err := f.RemoteURL(remote)
		if got != want || (err == nil) != (wantErr == nil) {
			t.Errorf("RemoteURL(%s) in %s = %q, %v, want %q, %v", remote, dir, got, err, want, wantErr)
		}
	}
	if got, want := f.UpstreamRemote(), g.UpstreamRemote(dir); got != want {
		t.Errorf("UpstreamRemote in %s = %q, want %q", dir, got, want)
	}
}

func TestFilesGhDefault(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		config []string
		want   bool
	}{
		{nil, true},
		{[]string{"remote.upstream.url=u", "remote.github.url=g"}, true},
		{[]string{"remote.github.url=g"}, false},
		{[]string{"remote.origin.gh-resolved=base"}, false},
	} {
		dir := commitRepo(t)
		mustGit(t, dir, "remote", "add", "origin", "https://github.com/o/r.git")
		for _, c := range tt.config {
			key, value, _ := strings.Cut(c, "=")
			mustGit(t, dir, "config", key, value)
		}
		f, err := OpenFiles(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := f.GhDefault(); got != tt.want {
			t.Errorf("GhDefault with %q = %v, want %v", tt.config, got, tt.want)
		}
	}
}

func TestFilesMatchGit(t *testing.T) {
	t.Parallel()
	t.Run("clone", func(t *testing.T) {
		t.Parallel()
		src := commitRepo(t)
		dir := filepath.Join(resolvedTempDir(t), "clone")
		mustGit(t, src, "clone", "-q", src, dir)
		sub := filepath.Join(dir, "sub")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		checkFiles(t, dir)
		checkFiles(t, sub)
	})
	t.Run("linked worktrees", func(t *testing.T) {
		t.Parallel()
		dir := commitRepo(t)
		outside := resolvedTempDir(t)
		for _, name := range []string{"b", "a"} {
			mustGit(t, dir, "worktree", "add", "-q", "--detach", filepath.Join(outside, name))
		}
		mustGit(t, dir, "worktree", "add", "-q", "--detach", filepath.Join(dir, "inside"))
		checkFiles(t, dir)
		checkFiles(t, filepath.Join(outside, "a"))
		checkFiles(t, filepath.Join(dir, "inside"))
		f, err := OpenFiles(filepath.Join(outside, "a"))
		if err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]bool{
			dir:                          true,
			filepath.Join(outside, "b"):  true,
			filepath.Join(dir, "inside"): true,
			commitRepo(t):                false,
			filepath.Join(dir, "gone"):   false,
			f.Common:                     false,
		} {
			if got := f.Holds(path); got != want {
				t.Errorf("Holds(%s) = %v, want %v", path, got, want)
			}
		}
	})
	t.Run("bare", func(t *testing.T) {
		t.Parallel()
		src := commitRepo(t)
		root := resolvedTempDir(t)
		bare := filepath.Join(root, "bare.git")
		mustGit(t, root, "clone", "-q", "--bare", src, bare)
		mustGit(t, bare, "worktree", "add", "-q", "-b", "other", filepath.Join(root, "other"))
		checkFiles(t, bare)
		mustGit(t, bare, "worktree", "add", "-q", filepath.Join(root, "main"), "main")
		checkFiles(t, bare)
		checkFiles(t, filepath.Join(root, "other"))
	})
	t.Run("config", func(t *testing.T) {
		t.Parallel()
		dir := commitRepo(t)
		mustGit(t, dir, "remote", "add", "origin", "https://github.com/me/n.git")
		mustGit(t, dir, "remote", "add", "upstream", "https://github.com/o/n.git")
		config := filepath.Join(dir, ".git", "config")
		f, err := os.OpenFile(config, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteString("# a comment\n[remote]\n\tpushDefault = origin\n[Remote \"fork\"] ; a comment\n\tURL = \"git@github.com:me/fork.git\" # a comment\n\tfetch = +refs/heads/*:refs/remotes/fork/*\n[remote.old]\n\turl = git@github.com:me/old.git\n")
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		checkFiles(t, dir)
	})
	t.Run("separate git dir", func(t *testing.T) {
		t.Parallel()
		root := resolvedTempDir(t)
		dir := filepath.Join(root, "work")
		mustGit(t, root, "init", "-q", "--separate-git-dir", filepath.Join(root, "store.git"), dir)
		checkFiles(t, dir)
		if f, err := OpenFiles(dir); err != nil || !f.Holds(dir) {
			t.Errorf("Holds(%s) = false, %v, want true", dir, err)
		}
	})
	t.Run("bare flag as a number", func(t *testing.T) {
		t.Parallel()
		src := commitRepo(t)
		root := resolvedTempDir(t)
		bare := filepath.Join(root, "bare.git")
		mustGit(t, root, "clone", "-q", "--bare", src, bare)
		mustGit(t, bare, "config", "core.bare", "1")
		mustGit(t, bare, "worktree", "add", "-q", filepath.Join(root, "main"), "main")
		checkFiles(t, bare)
	})
	t.Run("symbolic link", func(t *testing.T) {
		t.Parallel()
		dir := commitRepo(t)
		link := filepath.Join(resolvedTempDir(t), "link")
		if err := os.Symlink(dir, link); err != nil {
			t.Skip(err)
		}
		checkFiles(t, link)
		f, err := OpenFiles(dir)
		if err != nil || !f.Holds(link) {
			t.Errorf("Holds(%s) = false, %v, want true", link, err)
		}
	})
	t.Run("outside", func(t *testing.T) {
		t.Parallel()
		if _, err := OpenFiles(t.TempDir()); err == nil || err.Error() != "not inside a Git repository" {
			t.Errorf("OpenFiles outside a repository = %v, want %q", err, "not inside a Git repository")
		}
	})
}

func TestParseConfig(t *testing.T) {
	t.Parallel()
	got := parseConfig("[core]\n\tbare\n[remote \"a\\\"b\"]\n\turl = \"x ; y\" z \t# c\n\tpush = one\t\\\n two\\b\n")
	want := configFile{
		{"core", "", "bare", "true"},
		{"remote", `a"b`, "url", "x ; y z"},
		{"remote", `a"b`, "push", "one  two\b"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseConfig = %q, want %q", got, want)
	}
}
