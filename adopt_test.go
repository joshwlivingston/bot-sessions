package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newRepo creates an empty Git repository and makes it the working directory.
func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	t.Chdir(dir)
	return dir
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func runInitOK(t *testing.T) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := run([]string{"init"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr.String())
	}
	return stdout.String()
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestInitWritesConfig(t *testing.T) {
	dir := newRepo(t)
	out := runInitOK(t)
	assertGolden(t, "bot-sessions.json", readFile(t, filepath.Join(dir, configFile)))
	if want := "created .bot-sessions.json\n"; !bytes.Contains([]byte(out), []byte(want)) {
		t.Errorf("output = %q, want it to contain %q", out, want)
	}
}

func TestInitOutputSnapshot(t *testing.T) {
	newRepo(t)
	assertGolden(t, "init-output", runInitOK(t))
}

func TestInitLeavesHooksAlone(t *testing.T) {
	dir := newRepo(t)
	git(t, dir, "config", "core.hooksPath", ".husky/_")
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	writeFile(t, hook, "#!/bin/sh\necho mine\n")
	runInitOK(t)
	if got := strings.TrimSpace(git(t, dir, "config", "core.hooksPath")); got != ".husky/_" {
		t.Errorf("core.hooksPath = %q, want .husky/_", got)
	}
	if got := readFile(t, hook); got != "#!/bin/sh\necho mine\n" {
		t.Errorf("pre-commit hook changed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".githooks")); err == nil {
		t.Errorf(".githooks created")
	}
}

func TestInitKeepsExistingConfig(t *testing.T) {
	dir := newRepo(t)
	custom := "{\n  \"planPrompt\": \"/plan {n}\"\n}\n"
	if err := os.WriteFile(filepath.Join(dir, configFile), []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	runInitOK(t)
	if got := readFile(t, filepath.Join(dir, configFile)); got != custom {
		t.Errorf("config = %q, want %q", got, custom)
	}
}

func TestInitFromSubfolderWritesAtRoot(t *testing.T) {
	dir := newRepo(t)
	sub := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	runInitOK(t)
	if _, err := os.Stat(filepath.Join(dir, configFile)); err != nil {
		t.Errorf("config at root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sub, configFile)); err == nil {
		t.Errorf("config written in subfolder")
	}
}

func TestInitTwiceChangesNothing(t *testing.T) {
	dir := newRepo(t)
	writeFile(t, filepath.Join(dir, agentsFile), existingAgents)
	runInitOK(t)
	files := []string{configFile, agentsFile}
	type state struct {
		data    string
		modTime time.Time
	}
	before := map[string]state{}
	for _, f := range files {
		path := filepath.Join(dir, f)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		before[f] = state{readFile(t, path), info.ModTime()}
	}
	if got := runInitOK(t); got != "already adopted; nothing changed\n" {
		t.Errorf("second run output = %q", got)
	}
	for _, f := range files {
		path := filepath.Join(dir, f)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if after := (state{readFile(t, path), info.ModTime()}); after != before[f] {
			t.Errorf("%s changed on the second run", f)
		}
	}
}

func TestInitRejectsArguments(t *testing.T) {
	dir := newRepo(t)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"init", "extra"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if got, want := stderr.String(), "bot-sessions init: unexpected argument \"extra\"\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, configFile)); err == nil {
		t.Errorf("config written despite the error")
	}
}

func TestInitWithoutGit(t *testing.T) {
	newRepo(t)
	t.Setenv("PATH", t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := run([]string{"init"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if got, want := stderr.String(), "bot-sessions init: git is not installed or not on PATH\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}

func TestInitOutsideRepository(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	t.Chdir(dir)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"init"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if got, want := stderr.String(), "bot-sessions init: not inside a Git repository\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, configFile)); err == nil {
		t.Errorf("config written outside a repository")
	}
}
