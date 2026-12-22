package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/codex"
	"github.com/joshwlivingston/bot-sessions/internal/gh"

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

func TestNextReportsMissingGh(t *testing.T) {
	t.Parallel()
	for _, system := range []string{"windows", "darwin", "linux"} {
		t.Run(system, func(t *testing.T) {
			e := testEnv(t, newStartRepo(t))
			argvs := fakeStart(t, e, system)
			e.lookPath = missingTool("gh")
			code, stdout, stderr := runNextCode(e, "12")
			if code != 1 {
				t.Fatalf("exit code = %d, want 1", code)
			}
			assertGolden(t, "next-no-gh-"+system, stderr)
			if stdout != "" || len(*argvs) != 0 {
				t.Errorf("stdout = %q, commands = %q, want neither", stdout, *argvs)
			}
		})
	}
}

func TestNextReportsEveryProblem(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	if err := os.Remove(filepath.Join(e.dir, ".git", "hooks", "post-commit")); err != nil {
		t.Fatal(err)
	}
	e.ghAuth = ghSignedOut
	code, stdout, stderr := runNextCode(e, "12")
	stderr = withoutRepo(t, e, stderr)
	want := "bot-sessions: gh is signed out; run: gh auth login\n" +
		"bot-sessions: roborev does not review <repo>; run: roborev init\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if stdout != "" || len(*argvs) != 0 {
		t.Errorf("stdout = %q, commands = %q, want neither", stdout, *argvs)
	}
}

func TestRoborevStatusFollowsHooksPath(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
func fakeVersionOutput(tool, out string) func(*env, string) (vers.Info, error) {
	return func(e *env, name string) (vers.Info, error) {
		if name == tool {
			return vers.Parse(out), nil
		}
		return fakeVersions(e, name)
	}
}

func TestNextReportsOldTool(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "linux")
	setStages(t, e, map[int]gh.MergeTarget{12: openIssue}, []gh.Issue{issue(12)})
	e.toolVersion = fakeVersionOutput("claude", "2.1.331 (Claude Code)\n")
	code, stdout, stderr := runNextCode(e, "12")
	want := "bot-sessions: claude 2.1.331 is older than 2.1.332, the oldest version bot-sessions works with; update it with: claude update\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if stdout != "" || len(*argvs) != 0 {
		t.Errorf("stdout = %q, commands = %q, want neither", stdout, *argvs)
	}
}

func TestNextSkipsSignInCheckForOldGh(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "linux")
	e.toolVersion, e.ghAuth = fakeVersionOutput("gh", "gh version 2.16.1 (2022-09-28)\n"), ghSignedOut
	code, _, stderr := runNextCode(e, "12")
	want := "bot-sessions: gh 2.16.1 is older than 2.17.0, the oldest version bot-sessions works with; see https://github.com/cli/cli/blob/trunk/docs/install_linux.md\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
}

func TestToolVersionUsesAdapters(t *testing.T) {
	t.Parallel()
	adapter := func(label string) func(context.Context, string, ...string) *exec.Cmd {
		return func(context.Context, string, ...string) *exec.Cmd {
			return helperCommand("stdout", label, "1.2.3")
		}
	}
	e := testEnv(t, t.TempDir())
	e.git.Command, e.gh.Command, e.roborev.Command = adapter("adapter-git"), adapter("adapter-gh"), adapter("adapter-roborev")
	e.claude.NewCmd = func(context.Context, ...string) *exec.Cmd {
		return helperCommand("stdout", "adapter-claude", "1.2.3")
	}
	for _, name := range []string{"git", "gh", "roborev", "claude"} {
		info, err := e.toolVersion(e, name)
		if want := "adapter-" + name + " 1.2.3"; err != nil || info.Line != want || info.Number != "1.2.3" {
			t.Errorf("toolVersion(%s) = %+v, %v, want %q", name, info, err, want)
		}
	}
	if _, err := e.toolVersion(e, "wt"); err == nil {
		t.Error("toolVersion(wt) succeeded, want an error because wt has no version command")
	}
}

func TestAgentRequirements(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	e.lookPath = missingTool("claude", "codex")
	for _, a := range agentList(e.claude) {
		err := e.requireAgents(a.Name())
		fix := e.fixFor(a.Requirement().Install)
		if err == nil || !strings.HasPrefix(err.Error(), a.Name()+" is not installed") || !strings.Contains(err.Error(), fix) {
			t.Errorf("requireAgents(%s) = %v, want %s missing with fix %q", a.Name(), err, a.Name(), fix)
		}
	}
	e.lookPath = missingTool()
	e.toolVersion = fakeVersionOutput("codex", "codex-cli 0.176.0")
	if err := e.requireAgents("codex"); err != nil {
		t.Errorf("requireAgents(codex) with codex 0.176.0 = %v, want nil", err)
	}
}

func TestAgentPrerequisites(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ agent, missing, version, want string }{
		{"codex", "claude", "", ""},
		{"claude", "codex", "", ""},
		{"codex", "codex", "", codex.InstallPage},
		{"codex", "claude", "codex-cli 0.175.0", "0.176.0"},
	} {
		e := testEnv(t, newStartRepo(t))
		tabs := fakeStart(t, e, "windows")
		e.lookPath = missingTool(tt.missing)
		if tt.version != "" {
			e.toolVersion = fakeVersionOutput("codex", tt.version)
		}
		code, _, stderr := runPlanCode(e, "14", "--agent", tt.agent)
		if tt.want == "" {
			if code != 0 || len(*tabs) != 1 || !slices.Contains((*tabs)[0], tt.agent) {
				t.Errorf("agent %s: %v %s", tt.agent, *tabs, stderr)
			}
		} else if code != 1 || !strings.Contains(stderr, tt.want) || len(*tabs) != 0 {
			t.Errorf("expected %s, got %s, %v", tt.want, stderr, *tabs)
		}
	}
}
