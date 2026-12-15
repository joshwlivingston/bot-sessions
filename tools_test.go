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
	// main.go's version variable holds the build's own version.
	vers "github.com/joshwlivingston/bot-sessions/internal/version"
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
			e := testEnv(t, newStartRepo(t))
			argvs := fakeStart(t, e, system)
			lookPath = missingTool("gh")
			code, stdout, stderr := runStartCode(e, "12")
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
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	if err := os.Remove(filepath.Join(e.dir, ".git", "hooks", "post-commit")); err != nil {
		t.Fatal(err)
	}
	ghAuth = ghSignedOut
	code, stdout, stderr := runStartCode(e, "12")
	stderr = withoutRepo(t, e, stderr)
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
	e := testEnv(t, dir)
	mustGit(t, dir, "config", "core.hooksPath", "custom-hooks")
	writeRoborevHook(t, filepath.Join(dir, ".git", "hooks"))
	if err := os.Mkdir(filepath.Join(dir, "custom-hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "custom-hooks", "post-commit"), "#!/bin/sh\necho committed\n")
	if _, p := e.roborevStatus(); p.isZero() {
		t.Error("roborevStatus accepted a post-commit hook without roborev")
	}
	writeRoborevHook(t, filepath.Join(dir, "custom-hooks"))
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	e.moveTo(sub)
	if status, p := e.roborevStatus(); withoutRepo(t, e, status) != "reviews <repo>" || !p.isZero() {
		t.Errorf("e.roborevStatus() = %q, %q, want it to find the hook in custom-hooks", status, p)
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
func fakeVersionOutput(tool, out string) func(string) (vers.Info, error) {
	return func(name string) (vers.Info, error) {
		if name == tool {
			return vers.Parse(out), nil
		}
		return fakeVersions(name)
	}
}

func TestStartReportsOldTool(t *testing.T) {
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "linux")
	toolVersion = fakeVersionOutput("claude", "2.1.331 (Claude Code)\n")
	code, stdout, stderr := runStartCode(e, "12")
	want := "bot-sessions start: claude 2.1.331 is older than 2.1.332, the oldest version bot-sessions works with; update it with: claude update\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if stdout != "" || len(*argvs) != 0 {
		t.Errorf("stdout = %q, commands = %q, want neither", stdout, *argvs)
	}
}

func TestStartSkipsSignInCheckForOldGh(t *testing.T) {
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "linux")
	toolVersion, ghAuth = fakeVersionOutput("gh", "gh version 2.16.1 (2022-09-28)\n"), ghSignedOut
	code, _, stderr := runStartCode(e, "12")
	want := "bot-sessions start: gh 2.16.1 is older than 2.17.0, the oldest version bot-sessions works with; see https://github.com/cli/cli/blob/trunk/docs/install_linux.md\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
}

func TestToolVersionUsesAdapters(t *testing.T) {
	oldGit, oldGh, oldRoborev, oldClaude := git.Command, gh.Command, roborev.Command, claude.Command
	t.Cleanup(func() {
		git.Command, gh.Command, roborev.Command, claude.Command = oldGit, oldGh, oldRoborev, oldClaude
	})
	adapter := func(label string) func(context.Context, string, ...string) *exec.Cmd {
		return func(context.Context, string, ...string) *exec.Cmd {
			return helperCommand("stdout", label, "1.2.3")
		}
	}
	git.Command, gh.Command, roborev.Command = adapter("adapter-git"), adapter("adapter-gh"), adapter("adapter-roborev")
	claude.Command = func(context.Context, ...string) *exec.Cmd {
		return helperCommand("stdout", "adapter-claude", "1.2.3")
	}
	for _, name := range []string{"git", "gh", "roborev", "claude"} {
		info, err := toolVersion(name)
		if want := "adapter-" + name + " 1.2.3"; err != nil || info.Line != want || info.Number != "1.2.3" {
			t.Errorf("toolVersion(%s) = %+v, %v, want %q", name, info, err, want)
		}
	}
	if _, err := toolVersion("wt"); err == nil {
		t.Error("toolVersion(wt) succeeded, want an error because wt has no version command")
	}
}
