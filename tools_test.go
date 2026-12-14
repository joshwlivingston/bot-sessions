package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/roborev"
)

func writeRoborevHook(t *testing.T, hooks string) {
	t.Helper()
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	// Running the real roborev would queue a job in the developer's daemon,
	// and the daemon would hold the test worktree open while prune removes it.
	writeFile(t, filepath.Join(hooks, "post-commit"), "#!/bin/sh\n# roborev post-commit\n")
}

func missingTool(names ...string) func(string) (string, error) {
	return func(file string) (string, error) {
		if slices.Contains(names, file) {
			return "", errors.New("not found")
		}
		return file, nil
	}
}

func TestStartReportsMissingGh(t *testing.T) {
	for _, system := range []string{"windows", "darwin", "linux"} {
		t.Run(system, func(t *testing.T) {
			newStartRepo(t)
			argvs := fakeStart(t, system)
			lookPath = missingTool("gh")
			code, stdout, stderr := runStartCode("12")
			if code != 1 {
				t.Fatalf("exit code = %d, want 1", code)
			}
			assertGolden(t, "start-no-gh-"+system, stderr)
			if stdout != "" || len(*argvs) != 0 {
				t.Errorf("stdout = %q, commands = %q, want neither", stdout, *argvs)
			}
		})
	}
}

func TestStartReportsEveryProblem(t *testing.T) {
	newStartRepo(t)
	argvs := fakeStart(t, "windows")
	if err := os.Remove(filepath.Join(".git", "hooks", "post-commit")); err != nil {
		t.Fatal(err)
	}
	runTool = ghSignedOut
	code, stdout, stderr := runStartCode("12")
	stderr = withoutRepo(t, stderr)
	want := "bot-sessions start: gh is signed out; run: gh auth login\n" +
		"bot-sessions start: roborev does not review <repo>; run: roborev init\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if stdout != "" || len(*argvs) != 0 {
		t.Errorf("stdout = %q, commands = %q, want neither", stdout, *argvs)
	}
}

func TestRoborevStatusFollowsHooksPath(t *testing.T) {
	dir := newRepo(t)
	mustGit(t, dir, "config", "core.hooksPath", "custom-hooks")
	writeRoborevHook(t, filepath.Join(dir, ".git", "hooks"))
	if err := os.Mkdir(filepath.Join(dir, "custom-hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "custom-hooks", "post-commit"), "#!/bin/sh\necho committed\n")
	if _, p := roborevStatus(); p.isZero() {
		t.Error("roborevStatus accepted a post-commit hook without roborev")
	}
	writeRoborevHook(t, filepath.Join(dir, "custom-hooks"))
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	if status, p := roborevStatus(); withoutRepo(t, status) != "reviews <repo>" || !p.isZero() {
		t.Errorf("roborevStatus() = %q, %q, want it to find the hook in custom-hooks", status, p)
	}
}

func TestParseVersion(t *testing.T) {
	for _, tc := range []struct {
		out  string
		want []int
	}{
		{"git version 2.49.0.windows.1\n", []int{2, 49, 0}},
		{"gh version 2.86.0 (2026-01-21)\nhttps://github.com/cli/cli/releases/tag/v2.86.0\n", []int{2, 86, 0}},
		{"roborev v0.69.0\n", []int{0, 69, 0}},
		{"roborev v0.69.0 (no embedded web assets; build with make build)\n", []int{0, 69, 0}},
		{"2.1.332 (Claude Code)\n", []int{2, 1, 332}},
		{"roborev dev\n", nil},
	} {
		got, ok := parseVersion(tc.out)
		if !slices.Equal(got, tc.want) || ok != (tc.want != nil) {
			t.Errorf("parseVersion(%q) = %v, %v, want %v", tc.out, got, ok, tc.want)
		}
	}
}

func TestVersionAtLeast(t *testing.T) {
	for _, tc := range []struct {
		have, want []int
		ok         bool
	}{
		{[]int{2, 31, 0}, []int{2, 31, 0}, true},
		{[]int{2, 30, 9}, []int{2, 31, 0}, false},
		{[]int{2, 100, 0}, []int{2, 31, 0}, true},
		{[]int{2, 31}, []int{2, 31, 0}, true},
		{[]int{2, 30}, []int{2, 31, 0}, false},
	} {
		if got := versionAtLeast(tc.have, tc.want); got != tc.ok {
			t.Errorf("versionAtLeast(%v, %v) = %v, want %v", tc.have, tc.want, got, tc.ok)
		}
	}
}

// fakeVersionOutput is fakeVersions with one tool's version output replaced.
func fakeVersionOutput(tool, out string, next func(string, ...string) (string, error)) func(string, ...string) (string, error) {
	return func(name string, args ...string) (string, error) {
		if name == tool && !(len(args) > 0 && args[0] == "auth") {
			return out, nil
		}
		return next(name, args...)
	}
}

func TestStartReportsOldTool(t *testing.T) {
	newStartRepo(t)
	argvs := fakeStart(t, "linux")
	runTool = fakeVersionOutput("claude", "2.1.331 (Claude Code)\n", fakeVersions)
	code, stdout, stderr := runStartCode("12")
	want := "bot-sessions start: claude 2.1.331 is older than 2.1.332, the oldest version bot-sessions works with; update it with: claude update\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if stdout != "" || len(*argvs) != 0 {
		t.Errorf("stdout = %q, commands = %q, want neither", stdout, *argvs)
	}
}

func TestStartSkipsSignInCheckForOldGh(t *testing.T) {
	newStartRepo(t)
	fakeStart(t, "linux")
	runTool = fakeVersionOutput("gh", "gh version 2.16.1 (2022-09-28)\n", ghSignedOut)
	code, _, stderr := runStartCode("12")
	want := "bot-sessions start: gh 2.16.1 is older than 2.17.0, the oldest version bot-sessions works with; see https://github.com/cli/cli/blob/trunk/docs/install_linux.md\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
}

func TestRunToolRunsGhThroughOutput(t *testing.T) {
	old := gh.Command
	t.Cleanup(func() { gh.Command = old })
	gh.Command = func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "gh-does-not-exist", args...)
	}
	if _, err := runTool("gh", "--version"); err != gh.ErrNotInstalled {
		t.Errorf("runTool(gh) without gh = %v, want %v", err, gh.ErrNotInstalled)
	}
	gh.Command = func(_ context.Context, _ string, _ ...string) *exec.Cmd {
		return helperCommand("stderr", "gh: bad flag")
	}
	var ge *gh.Error
	if _, err := runTool("gh", "--version"); !errors.As(err, &ge) || err.Error() != "gh: bad flag" {
		t.Errorf("runTool(gh) when gh fails = %v, want a *gh.Error with gh's stderr", err)
	}
	gh.Command = func(_ context.Context, _ string, _ ...string) *exec.Cmd {
		return helperCommand("stdout", "gh version 2.40.0")
	}
	if out, err := runTool("gh", "--version"); err != nil || out != "gh version 2.40.0\n" {
		t.Errorf("runTool(gh) = %q, %v, want %q", out, err, "gh version 2.40.0\n")
	}
}

func TestToolCommandUsesAdapters(t *testing.T) {
	oldGit, oldGh, oldRoborev, oldClaude := git.Command, gh.Command, roborev.Command, claude.Command
	t.Cleanup(func() {
		git.Command, gh.Command, roborev.Command, claude.Command = oldGit, oldGh, oldRoborev, oldClaude
	})
	adapter := func(label string) func(context.Context, string, ...string) *exec.Cmd {
		return func(ctx context.Context, _ string, args ...string) *exec.Cmd {
			return exec.CommandContext(ctx, label, args...)
		}
	}
	git.Command, gh.Command, roborev.Command = adapter("adapter-git"), adapter("adapter-gh"), adapter("adapter-roborev")
	claude.Command = func(ctx context.Context, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "adapter-claude", args...)
	}
	for name, want := range map[string]string{
		"git":     "adapter-git",
		"gh":      "adapter-gh",
		"roborev": "adapter-roborev",
		"claude":  "adapter-claude",
		"tmux":    "tmux",
	} {
		if got := toolCommand(name, "--version").Args; !slices.Equal(got, []string{want, "--version"}) {
			t.Errorf("toolCommand(%s) args = %q, want %q", name, got, []string{want, "--version"})
		}
	}
}
