package gittest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitOutput(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func TestIsolateIgnoresDeveloperGit(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[bot-sessions]\n\tleak = global\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".config", "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".config", "git", "ignore"), []byte("leak.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".config", "git", "attributes"), []byte("leak.txt leak\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	system := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(system, []byte("[bot-sessions]\n\tleak = system\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if _, err := gitOutput(t, other, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_GLOBAL", "")
	os.Unsetenv("GIT_CONFIG_GLOBAL")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "")
	os.Unsetenv("GIT_CONFIG_NOSYSTEM")
	t.Setenv("GIT_CONFIG_SYSTEM", system)

	got, err := gitOutput(t, t.TempDir(), "config", "--get", "bot-sessions.leak")
	if err != nil || got != "global" {
		t.Fatalf("before isolate: git config --get bot-sessions.leak = %q, %v; want global", got, err)
	}
	if err := os.WriteFile(filepath.Join(other, "leak.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := gitOutput(t, other, "status", "--porcelain"); err != nil || got != "" {
		t.Fatalf("before isolate: git status --porcelain = %q, %v; want empty output", got, err)
	}
	if got, err := gitOutput(t, other, "check-attr", "leak", "--", "leak.txt"); err != nil || got != "leak.txt: leak: set" {
		t.Fatalf("before isolate: git check-attr leak = %q, %v; want leak.txt: leak: set", got, err)
	}

	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	cleanup, err := isolate()
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	repo := t.TempDir()
	if _, err := gitOutput(t, repo, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "leak.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := gitOutput(t, repo, "status", "--porcelain"); err != nil || got != "?? leak.txt" {
		t.Errorf("after isolate: git status --porcelain = %q, %v; want ?? leak.txt", got, err)
	}
	if got, err := gitOutput(t, repo, "check-attr", "leak", "--", "leak.txt"); err != nil || got != "leak.txt: leak: unspecified" {
		t.Errorf("after isolate: git check-attr leak = %q, %v; want leak.txt: leak: unspecified", got, err)
	}
	got, err = gitOutput(t, repo, "config", "--show-scope", "--get-all", "bot-sessions.leak")
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || got != "" {
		t.Errorf("after isolate: git config --get-all bot-sessions.leak = %q, %v; want empty output and exit 1", got, err)
	}
	got, err = gitOutput(t, repo, "rev-parse", "--absolute-git-dir")
	want, _ := filepath.EvalSymlinks(filepath.Join(repo, ".git"))
	if gotReal, _ := filepath.EvalSymlinks(got); err != nil || gotReal != want {
		t.Errorf("git rev-parse --absolute-git-dir = %q, %v; want %q", got, err, want)
	}
}
