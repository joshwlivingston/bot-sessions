package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// newRepo creates an empty Git repository and makes it the working directory.
func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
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
	dir := newRepo(t)
	t.Setenv("PATH", t.TempDir())
	oldGOOS := goos
	t.Cleanup(func() { goos = oldGOOS })
	goos = "darwin"
	var stdout, stderr bytes.Buffer
	if code := run([]string{"init"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if got, want := stderr.String(), "bot-sessions init: git is not installed; install it with: brew install git\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, configFile)); err == nil {
		t.Errorf("config written without git")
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

func TestReplaceFileKeepsMode(t *testing.T) {
	dir := newRepo(t)
	path := filepath.Join(dir, agentsFile)
	writeFile(t, path, syncBefore+buildRulesBlock("old rules\n", "v0.0.1")+syncAfter)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := runSyncCmd(t); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
	}
	if got := readFile(t, path); !strings.Contains(got, rulesBlock(version, testParams(defaultConfig.PlanFile))) {
		t.Errorf("AGENTS.md lacks the new rules block:\n%s", got)
	}
	assertNoTempFiles(t, dir)
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("mode = %o, want 600", got)
	}
}

func TestReplaceFileFailedRename(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(target, "inside"), "kept\n")
	err := replaceFile(target, []byte("new\n"))
	if err == nil {
		t.Fatal("replaceFile over a non-empty directory succeeded")
	}
	if !strings.Contains(err.Error(), target) {
		t.Errorf("error = %v, want one naming the target", err)
	}
	if got := readFile(t, filepath.Join(target, "inside")); got != "kept\n" {
		t.Errorf("directory contents = %q, want %q", got, "kept\n")
	}
	assertNoTempFiles(t, dir)
}

func TestReplaceFileKeepsSymlink(t *testing.T) {
	dir := newRepo(t)
	real := filepath.Join(dir, "rules.md")
	writeFile(t, real, syncBefore+buildRulesBlock("old rules\n", "v0.0.1")+syncAfter)
	link := filepath.Join(dir, agentsFile)
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("cannot create a symlink: %v", err)
	}
	if code, _, errOut := runSyncCmd(t); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("AGENTS.md is no longer a symlink")
	}
	if got := readFile(t, real); !strings.Contains(got, rulesBlock(version, testParams(defaultConfig.PlanFile))) {
		t.Errorf("symlink target lacks the new rules block:\n%s", got)
	}
	assertNoTempFiles(t, dir)
}
