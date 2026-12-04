package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func runAddHookCode(t *testing.T) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run([]string{"add-hook"}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func runAddHookOK(t *testing.T) string {
	t.Helper()
	code, stdout, stderr := runAddHookCode(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	return stdout
}

func defaultHook(dir string) string {
	return filepath.Join(dir, ".git", "hooks", "pre-commit")
}

// writeHook writes an executable hook, since Git skips any other.
func writeHook(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestAddHookCreatesHook(t *testing.T) {
	dir := newRepo(t)
	if got, want := runAddHookOK(t), "created .git/hooks/pre-commit\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	assertGolden(t, "add-hook-created.sh", readFile(t, defaultHook(dir)))
	if runtime.GOOS != "windows" {
		info, err := os.Stat(defaultHook(dir))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o111 == 0 {
			t.Errorf("hook mode = %v, want it executable", info.Mode())
		}
	}
}

func TestAddHookInsertsIntoShellHook(t *testing.T) {
	dir := newRepo(t)
	writeHook(t, defaultHook(dir), "#!/usr/bin/env bash\necho mine\nexec echo last\n")
	if got, want := runAddHookOK(t), "added bot-sessions check to .git/hooks/pre-commit\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	assertGolden(t, "add-hook-inserted.sh", readFile(t, defaultHook(dir)))
}

func TestAddHookKeepsCRLF(t *testing.T) {
	dir := newRepo(t)
	writeHook(t, defaultHook(dir), "#!/bin/sh\r\necho mine\r\n")
	runAddHookOK(t)
	got := readFile(t, defaultHook(dir))
	if strings.Count(got, "\n") != strings.Count(got, "\r\n") {
		t.Errorf("hook mixes line endings: %q", got)
	}
	if !strings.HasPrefix(got, "#!/bin/sh\r\n"+hookBegin+"\r\n") || !strings.HasSuffix(got, "\r\necho mine\r\n") {
		t.Errorf("hook = %q, want the block after the shebang and the hook's lines kept", got)
	}
}

func TestAddHookSecondRunChangesNothing(t *testing.T) {
	dir := newRepo(t)
	writeHook(t, defaultHook(dir), "#!/bin/sh\necho mine\n")
	runAddHookOK(t)
	before := readFile(t, defaultHook(dir))
	if got, want := runAddHookOK(t), ".git/hooks/pre-commit already runs bot-sessions check; nothing changed\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if after := readFile(t, defaultHook(dir)); after != before {
		t.Errorf("hook after second run = %q, want %q", after, before)
	}
}

func TestAddHookRefusesOtherScripts(t *testing.T) {
	for _, hook := range []string{"#!/usr/bin/env python\nprint('mine')\n", "echo mine\n"} {
		dir := newRepo(t)
		writeHook(t, defaultHook(dir), hook)
		code, stdout, stderr := runAddHookCode(t)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if want := "bot-sessions add-hook: .git/hooks/pre-commit is not a sh script; add this line to it by hand:\nif command -v bot-sessions >/dev/null 2>&1; then bot-sessions check || exit 1; else echo \"bot-sessions is not installed; skipping bot-sessions check\" >&2; fi\n"; stderr != want {
			t.Errorf("stderr = %q, want %q", stderr, want)
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want empty", stdout)
		}
		if got := readFile(t, defaultHook(dir)); got != hook {
			t.Errorf("hook = %q, want it unchanged", got)
		}
	}
}

func TestAddHookAcceptsShellPaths(t *testing.T) {
	for _, shebang := range []string{"#!/usr/bin/bash", "#!/usr/local/bin/bash", "#!/bin/dash", "#!/usr/bin/env sh", "#!/bin/sh -e"} {
		dir := newRepo(t)
		writeHook(t, defaultHook(dir), shebang+"\necho mine\n")
		runAddHookOK(t)
		if got, want := readFile(t, defaultHook(dir)), shebang+"\n"+hookBlock+"echo mine\n"; got != want {
			t.Errorf("hook = %q, want %q", got, want)
		}
	}
}

func TestAddHookRefusesHookGitSkips(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Git for Windows runs hooks without the executable bit")
	}
	dir := newRepo(t)
	if err := os.WriteFile(defaultHook(dir), []byte("#!/bin/sh\necho mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runAddHookCode(t)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if want := "bot-sessions add-hook: .git/hooks/pre-commit is not executable, so Git skips it; run chmod +x .git/hooks/pre-commit, then run add-hook again\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if got := readFile(t, defaultHook(dir)); got != "#!/bin/sh\necho mine\n" {
		t.Errorf("hook = %q, want it unchanged", got)
	}
}

func TestAddHookUsesHooksPath(t *testing.T) {
	dir := newRepo(t)
	git(t, dir, "config", "core.hooksPath", "githooks")
	if got, want := runAddHookOK(t), "created githooks/pre-commit and marked it executable for Git\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "githooks", "pre-commit")); err != nil {
		t.Errorf("hook missing from core.hooksPath: %v", err)
	}
	if _, err := os.Stat(defaultHook(dir)); err == nil {
		t.Errorf("hook written to .git/hooks")
	}
	if got := strings.TrimSpace(git(t, dir, "config", "core.hooksPath")); got != "githooks" {
		t.Errorf("core.hooksPath = %q, want githooks", got)
	}
}

// newTrackedHooksRepo reproduces Windows on any OS: Git ignores file modes,
// and hooks live in a folder the repository tracks.
func newTrackedHooksRepo(t *testing.T) string {
	t.Helper()
	dir := newRepo(t)
	git(t, dir, "config", "core.fileMode", "false")
	git(t, dir, "config", "core.hooksPath", "githooks")
	return dir
}

func TestAddHookMarksTrackedHookExecutable(t *testing.T) {
	dir := newTrackedHooksRepo(t)
	if got, want := runAddHookOK(t), "created githooks/pre-commit and marked it executable for Git\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	git(t, dir, "add", "githooks/pre-commit")
	if got := git(t, dir, "ls-files", "-s"); !strings.HasPrefix(got, "100755 ") {
		t.Errorf("index = %q, want mode 100755", got)
	}
	if got, want := runAddHookOK(t), "githooks/pre-commit already runs bot-sessions check; nothing changed\n"; got != want {
		t.Errorf("second run stdout = %q, want %q", got, want)
	}
	if got := git(t, dir, "ls-files", "-s"); !strings.HasPrefix(got, "100755 ") {
		t.Errorf("index after second run = %q, want mode 100755", got)
	}
}

func TestAddHookLeavesIndexForUntrackedHook(t *testing.T) {
	dir := newRepo(t)
	git(t, dir, "config", "core.fileMode", "false")
	if got, want := runAddHookOK(t), "created .git/hooks/pre-commit\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if got := git(t, dir, "ls-files", "-s"); got != "" {
		t.Errorf("index = %q, want empty", got)
	}
}

func TestAddHookLeavesIndexForIgnoredHook(t *testing.T) {
	dir := newTrackedHooksRepo(t)
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("githooks/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, want := runAddHookOK(t), "created githooks/pre-commit\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if got := git(t, dir, "ls-files", "-s"); got != "" {
		t.Errorf("index = %q, want empty", got)
	}
}

// commitTrackedHook commits an existing hook with index mode 100644, the mode
// a plain git add records with core.fileMode=false.
func commitTrackedHook(t *testing.T, dir, text string) string {
	t.Helper()
	path := filepath.Join(dir, "githooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeHook(t, path, text)
	git(t, dir, "add", "githooks/pre-commit")
	git(t, dir, "update-index", "--chmod=-x", "githooks/pre-commit")
	if out, err := gitCommit(t, dir, os.Getenv("PATH")); err != nil {
		t.Fatalf("commit failed: %v\n%s", err, out)
	}
	return path
}

func TestAddHookRefusesTrackedHookWithoutExecBit(t *testing.T) {
	dir := newTrackedHooksRepo(t)
	path := commitTrackedHook(t, dir, "#!/bin/sh\necho mine\n")
	code, stdout, stderr := runAddHookCode(t)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if want := "bot-sessions add-hook: githooks/pre-commit is tracked without the executable bit, so Git skips it in other clones; run git update-index --chmod=+x githooks/pre-commit, then run add-hook again\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if got := readFile(t, path); got != "#!/bin/sh\necho mine\n" {
		t.Errorf("hook = %q, want it unchanged", got)
	}
}

func TestAddHookAcceptsTrackedHookWithExecBit(t *testing.T) {
	dir := newTrackedHooksRepo(t)
	path := commitTrackedHook(t, dir, "#!/bin/sh\necho mine\n")
	git(t, dir, "update-index", "--chmod=+x", "githooks/pre-commit")
	if got, want := runAddHookOK(t), "added bot-sessions check to githooks/pre-commit\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if got, want := readFile(t, path), "#!/bin/sh\n"+hookBlock+"echo mine\n"; got != want {
		t.Errorf("hook = %q, want %q", got, want)
	}
}

func TestAddHookMarksUntrackedExistingHook(t *testing.T) {
	for _, tc := range []struct{ hook, want string }{
		{"#!/bin/sh\necho mine\n", "added bot-sessions check to githooks/pre-commit and marked it executable for Git\n"},
		{"#!/bin/sh\n" + hookBlock, "githooks/pre-commit already runs bot-sessions check; marked it executable for Git\n"},
	} {
		dir := newTrackedHooksRepo(t)
		if err := os.MkdirAll(filepath.Join(dir, "githooks"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeHook(t, filepath.Join(dir, "githooks", "pre-commit"), tc.hook)
		if got := runAddHookOK(t); got != tc.want {
			t.Errorf("stdout = %q, want %q", got, tc.want)
		}
		git(t, dir, "add", "githooks/pre-commit")
		if got := git(t, dir, "ls-files", "-s"); !strings.HasPrefix(got, "100755 ") {
			t.Errorf("index = %q, want mode 100755", got)
		}
	}
}

func TestAddHookInLinkedWorktree(t *testing.T) {
	dir := newRepo(t)
	if out, err := gitCommit(t, dir, os.Getenv("PATH")); err != nil {
		t.Fatalf("commit failed: %v\n%s", err, out)
	}
	wt := filepath.Join(t.TempDir(), "wt")
	git(t, dir, "worktree", "add", "-q", wt)
	t.Chdir(wt)
	runAddHookOK(t)
	if got := readFile(t, defaultHook(dir)); got != "#!/bin/sh\n"+hookBlock {
		t.Errorf("shared hook = %q, want the created hook", got)
	}
}

func TestAddHookRejectsArguments(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"add-hook", "extra"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if got, want := stderr.String(), "bot-sessions add-hook: unexpected argument \"extra\"\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}

func TestAddHookReportsMissingGit(t *testing.T) {
	dir := newRepo(t)
	saved := lookPath
	t.Cleanup(func() { lookPath = saved })
	lookPath = missingTool("git")
	code, stdout, stderr := runAddHookCode(t)
	if code != 1 || !strings.HasPrefix(stderr, "bot-sessions add-hook: git is not installed; install it with: ") {
		t.Errorf("exit code = %d, stderr = %q, want 1 and the missing git line", code, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if _, err := os.Stat(defaultHook(dir)); err == nil {
		t.Errorf("hook created without git")
	}
}

func TestAddHookOutsideRepository(t *testing.T) {
	t.Chdir(t.TempDir())
	code, stdout, stderr := runAddHookCode(t)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if want := "bot-sessions add-hook: not inside a Git repository\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
}

// hookPath builds a PATH with git and sh but without any real bot-sessions.
// A non-empty stubDir comes first.
func hookPath(t *testing.T, stubDir string) string {
	t.Helper()
	var dirs []string
	if stubDir != "" {
		dirs = append(dirs, stubDir)
	}
	for _, tool := range []string{"git", "sh"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("%s not found: %v", tool, err)
		}
		dirs = append(dirs, filepath.Dir(p))
	}
	if p, err := exec.LookPath("bot-sessions"); err == nil {
		for _, d := range dirs {
			if filepath.Dir(p) == d {
				t.Skipf("bot-sessions shares a folder with git or sh: %s", d)
			}
		}
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

// stubBotSessions writes a bot-sessions that prints a line and exits with code.
func stubBotSessions(t *testing.T, code string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "bot-sessions")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho stub check\nexit "+code+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func gitCommit(t *testing.T, dir, path string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "x")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+path)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestHookWarnsWithoutBotSessions(t *testing.T) {
	dir := newRepo(t)
	runAddHookOK(t)
	out, err := gitCommit(t, dir, hookPath(t, ""))
	if err != nil {
		t.Fatalf("commit failed: %v\n%s", err, out)
	}
	if want := "bot-sessions is not installed; skipping bot-sessions check"; !strings.Contains(out, want) {
		t.Errorf("output = %q, want it to contain %q", out, want)
	}
}

func TestHookBlocksFailedCheck(t *testing.T) {
	dir := newRepo(t)
	runAddHookOK(t)
	out, err := gitCommit(t, dir, hookPath(t, stubBotSessions(t, "1")))
	if err == nil {
		t.Fatalf("commit succeeded, want it blocked\n%s", out)
	}
	if !strings.Contains(out, "stub check") {
		t.Errorf("output = %q, want the check's output", out)
	}
}

func TestHookAllowsPassingCheck(t *testing.T) {
	dir := newRepo(t)
	runAddHookOK(t)
	out, err := gitCommit(t, dir, hookPath(t, stubBotSessions(t, "0")))
	if err != nil {
		t.Fatalf("commit failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "stub check") {
		t.Errorf("output = %q, want the check's output", out)
	}
}

func addHookToExisting(t *testing.T, dir string) {
	t.Helper()
	writeHook(t, defaultHook(dir), "#!/bin/sh\necho mine\nexec echo last\n")
	runAddHookOK(t)
}

func TestHookInExistingHookBlocksFailedCheck(t *testing.T) {
	dir := newRepo(t)
	addHookToExisting(t, dir)
	out, err := gitCommit(t, dir, hookPath(t, stubBotSessions(t, "1")))
	if err == nil {
		t.Fatalf("commit succeeded, want it blocked\n%s", out)
	}
	if strings.Contains(out, "mine") {
		t.Errorf("output = %q, want the hook to stop before its own commands", out)
	}
}

func TestReadmeShowsHookCommand(t *testing.T) {
	lines := strings.Split(strings.TrimSpace(hookBlock), "\n")
	if len(lines) != 3 {
		t.Fatalf("hook.sh has %d lines, want the begin marker, one command and the end marker", len(lines))
	}
	readme := readFile(t, filepath.Join(filepath.Dir(testdataDir), "README.md"))
	if got := strings.Count(readme, lines[1]); got != 3 {
		t.Errorf("README shows the hook command %d times, want 3 (husky, pre-commit, lefthook):\n%s", got, lines[1])
	}
}

func TestHookKeepsExistingHookThatExecs(t *testing.T) {
	dir := newRepo(t)
	addHookToExisting(t, dir)
	out, err := gitCommit(t, dir, hookPath(t, stubBotSessions(t, "0")))
	if err != nil {
		t.Fatalf("commit failed: %v\n%s", err, out)
	}
	for _, want := range []string{"stub check", "mine", "last"} {
		if !strings.Contains(out, want) {
			t.Errorf("output = %q, want it to contain %q", out, want)
		}
	}
}
