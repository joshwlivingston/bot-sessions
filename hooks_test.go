package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// commitEnv is an environment whose PATH holds git, the sh that runs hooks
// and, when binDir is set, the bot-sessions in binDir.
func commitEnv(t *testing.T, binDir string) []string {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shPath, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	dirs := []string{filepath.Dir(gitPath), filepath.Dir(shPath)}
	if binDir != "" {
		dirs = append([]string{binDir}, dirs...)
	}
	return append(os.Environ(), "PATH="+strings.Join(dirs, string(os.PathListSeparator)))
}

// buildBotSessions builds pkg as bot-sessions in a new directory and returns
// that directory.
func buildBotSessions(t *testing.T, pkg string) string {
	t.Helper()
	bin := t.TempDir()
	build := exec.Command("go", "build", "-o", filepath.Join(bin, "bot-sessions"+exeSuffix()), pkg)
	build.Dir = filepath.Dir(testdataDir)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

func exeSuffix() string {
	if os.PathSeparator == '\\' {
		return ".exe"
	}
	return ""
}

// fakeBotSessions is a bot-sessions whose every command prints a failure
// and exits with exitCode.
func fakeBotSessions(t *testing.T, exitCode string) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "main.go")
	writeFile(t, src, `package main

import "os"

func main() {
	os.Stderr.WriteString("fake check failed\n")
	os.Exit(`+exitCode+`)
}
`)
	return buildBotSessions(t, src)
}

func tryCommit(t *testing.T, dir string, env []string) (string, error) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "file.txt"), "x\n")
	git(t, dir, "add", "file.txt")
	cmd := exec.Command("git", "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-q", "-m", "test")
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestHookAllowsCommitWithoutBinary(t *testing.T) {
	dir := newRepo(t)
	runInitOK(t)
	out, err := tryCommit(t, dir, commitEnv(t, ""))
	if err != nil {
		t.Fatalf("commit failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "warning: bot-sessions is not installed; skipping bot-sessions check") {
		t.Errorf("commit output = %q", out)
	}
}

func TestHookAllowsCommitWithoutCheckCommand(t *testing.T) {
	dir := newRepo(t)
	runInitOK(t)
	out, err := tryCommit(t, dir, commitEnv(t, buildBotSessions(t, ".")))
	if err != nil {
		t.Fatalf("commit failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "warning: this bot-sessions has no check command; skipping bot-sessions check") {
		t.Errorf("commit output = %q", out)
	}
}

func TestHookRunsCheck(t *testing.T) {
	for _, exitCode := range []string{"1", "2"} {
		t.Run("exit "+exitCode, func(t *testing.T) {
			dir := newRepo(t)
			runInitOK(t)
			out, err := tryCommit(t, dir, commitEnv(t, fakeBotSessions(t, exitCode)))
			if err == nil {
				t.Fatalf("commit succeeded; want the hook to refuse it\n%s", out)
			}
			if !strings.Contains(out, "fake check failed") {
				t.Errorf("commit output = %q", out)
			}
		})
	}
}

func TestInitWritesHookAndHooksPath(t *testing.T) {
	dir := newRepo(t)
	out := runInitOK(t)
	assertGolden(t, "init-output", out)
	if got := readFile(t, filepath.Join(dir, ".githooks", "pre-commit")); got != preCommitHook {
		t.Errorf("pre-commit = %q", got)
	}
	if got := strings.TrimSpace(git(t, dir, "config", "core.hooksPath")); got != ".githooks" {
		t.Errorf("core.hooksPath = %q", got)
	}
}

// snapshotFiles lists every file in dir except .git, with its contents.
func snapshotFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			b, err := os.ReadFile(path)
			files[path] = string(b)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func assertInitFails(t *testing.T, dir, wantErr string) {
	t.Helper()
	before := snapshotFiles(t, dir)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"init"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if got := stderr.String(); got != "bot-sessions init: "+wantErr+"\n" {
		t.Errorf("stderr = %q, want %q", got, wantErr)
	}
	after := snapshotFiles(t, dir)
	if len(after) != len(before) {
		t.Errorf("files before = %v, after = %v", before, after)
	}
	for path, data := range before {
		if after[path] != data {
			t.Errorf("%s changed", path)
		}
	}
}

func TestInitRefusesOtherHooksPath(t *testing.T) {
	dir := newRepo(t)
	git(t, dir, "config", "core.hooksPath", ".husky")
	assertInitFails(t, dir, `core.hooksPath is already set to ".husky"; bot-sessions needs ".githooks"`)
	if got := strings.TrimSpace(git(t, dir, "config", "core.hooksPath")); got != ".husky" {
		t.Errorf("core.hooksPath = %q", got)
	}
}

func TestInitRefusesHookWithoutCheck(t *testing.T) {
	dir := newRepo(t)
	if err := os.MkdirAll(filepath.Join(dir, ".githooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, ".githooks", "pre-commit"), "#!/bin/sh\nmake lint\n")
	assertInitFails(t, dir, ".githooks/pre-commit exists and does not run the check; add this line to it: bot-sessions check")
	cmd := exec.Command("git", "config", "core.hooksPath")
	cmd.Dir = dir
	if out, err := cmd.Output(); err == nil {
		t.Errorf("core.hooksPath set to %q", out)
	}
}

func TestInitKeepsHookThatRunsCheck(t *testing.T) {
	dir := newRepo(t)
	if err := os.MkdirAll(filepath.Join(dir, ".githooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	hook := "#!/bin/sh\nmake lint\nbot-sessions check\n"
	writeFile(t, filepath.Join(dir, ".githooks", "pre-commit"), hook)
	out := runInitOK(t)
	if got := readFile(t, filepath.Join(dir, ".githooks", "pre-commit")); got != hook {
		t.Errorf("pre-commit changed: %q", got)
	}
	if strings.Contains(out, "pre-commit") {
		t.Errorf("output mentions pre-commit: %q", out)
	}
}

func TestInitWarnsAboutStrandedHooks(t *testing.T) {
	dir := newRepo(t)
	writeFile(t, filepath.Join(dir, ".git", "hooks", "post-commit"), "#!/bin/sh\n")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"init"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d\n%s", code, stderr.String())
	}
	got := stderr.String()
	if !strings.HasPrefix(got, "warning: Git stops running these hooks in ") ||
		!strings.Contains(got, "/.git/hooks: post-commit. Reinstall them into .githooks, for example with `roborev install-hook`.\n") {
		t.Errorf("stderr = %q", got)
	}
	if strings.Contains(got, ".sample") {
		t.Errorf("warning lists sample hooks: %q", got)
	}
}

func TestInitNoWarningWithOnlySampleHooks(t *testing.T) {
	newRepo(t)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"init"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d\n%s", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty", stderr.String())
	}
}
