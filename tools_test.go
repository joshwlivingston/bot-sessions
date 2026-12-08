package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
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
	runTool = func(name string, args ...string) (string, error) {
		return "", errors.New("exit status 1")
	}
	code, stdout, stderr := runStartCode("12")
	want := "bot-sessions start: gh is signed out; run: gh auth login\n" +
		"bot-sessions start: roborev does not review this repository; run: roborev init\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if stdout != "" || len(*argvs) != 0 {
		t.Errorf("stdout = %q, commands = %q, want neither", stdout, *argvs)
	}
}

func TestRoborevStatusFollowsHooksPath(t *testing.T) {
	dir := newRepo(t)
	git(t, dir, "config", "core.hooksPath", "custom-hooks")
	writeRoborevHook(t, filepath.Join(dir, ".git", "hooks"))
	if err := os.Mkdir(filepath.Join(dir, "custom-hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "custom-hooks", "post-commit"), "#!/bin/sh\necho committed\n")
	if _, problem := roborevStatus(); problem == "" {
		t.Error("roborevStatus accepted a post-commit hook without roborev")
	}
	writeRoborevHook(t, filepath.Join(dir, "custom-hooks"))
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	if status, problem := roborevStatus(); status != "reviews this repository" || problem != "" {
		t.Errorf("roborevStatus() = %q, %q, want it to find the hook in custom-hooks", status, problem)
	}
}
