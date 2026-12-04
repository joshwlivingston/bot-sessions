package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func worktreeOf(t *testing.T, issue int) string {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(filepath.FromSlash(root), ".claude", "worktrees", "issue-"+strconv.Itoa(issue))
}

func TestStartCreatesWorktreeOnFreshMain(t *testing.T) {
	dir := newStartRepo(t)
	origin := strings.TrimSpace(git(t, dir, "remote", "get-url", "origin"))
	other := t.TempDir()
	git(t, other, "clone", "-q", origin, ".")
	commitAll(t, other, "upstream")
	git(t, other, "push", "-q", "origin", "HEAD:main")
	tip := git(t, other, "rev-parse", "HEAD")
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	if got := git(t, wt, "rev-parse", "HEAD"); got != tip {
		t.Errorf("worktree HEAD = %s, want origin's tip %s", got, tip)
	}
	if got := git(t, dir, "rev-parse", "HEAD"); got == tip {
		t.Errorf("the main worktree moved to origin's tip")
	}
	records, err := loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Issue != 14 || records[0].Mode != "plan" || records[0].Worktree != wt || records[0].Started.IsZero() {
		t.Errorf("records = %+v, want one plan session for 14 in %s", records, wt)
	}
}

func TestStartRefusesTakenWorktreePath(t *testing.T) {
	t.Run("unrecorded", func(t *testing.T) {
		newStartRepo(t)
		wt := worktreeOf(t, 14)
		if err := os.MkdirAll(wt, 0o755); err != nil {
			t.Fatal(err)
		}
		argvs := fakeStart(t, "windows")
		code, _, stderr := runStartCode("12", "14")
		if want := "bot-sessions start: " + wt + " exists, and bot-sessions didn't create it; move or remove it\n"; code != 1 || stderr != want {
			t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
		}
		if len(*argvs) != 0 {
			t.Errorf("commands = %q, want none", *argvs)
		}
		if _, err := os.Stat(worktreeOf(t, 12)); !os.IsNotExist(err) {
			t.Errorf("start created the worktree for 12: %v", err)
		}
	})
	t.Run("recorded", func(t *testing.T) {
		newStartRepo(t)
		wt := worktreeOf(t, 14)
		addRecord(t, sessionRecord{Issue: 14, Mode: "plan", Worktree: wt})
		argvs := fakeStart(t, "windows")
		code, _, stderr := runStartCode("14")
		if want := "bot-sessions start: issue 14 already has a plan session in " + wt + "; end it or run bot-sessions prune\n"; code != 1 || stderr != want {
			t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
		}
		if len(*argvs) != 0 {
			t.Errorf("commands = %q, want none", *argvs)
		}
	})
}

func TestStartWithoutOrigin(t *testing.T) {
	dir := newRepo(t)
	runInitOK(t)
	commitAll(t, dir, "init")
	argvs := fakeStart(t, "windows")
	code, _, stderr := runStartCode("14")
	if code != 1 || !strings.HasPrefix(stderr, "bot-sessions start: git fetch origin: ") {
		t.Errorf("exit code = %d, stderr = %q, want 1 and a git fetch error", code, stderr)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
}
