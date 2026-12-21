package main

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func TestParseSessionArgs(t *testing.T) {
	t.Parallel()
	for _, s := range []opening{
		{Session: &session.Session{Issue: 422, Mode: "plan"}},
		{Session: &session.Session{Provider: "codex", Issue: 7, Mode: "build"}, replace: true, fresh: "abc"},
		{Session: &session.Session{Mode: "draft", Worktree: "/r/.bot-sessions/worktrees/draft-1"}, promptFile: "p.txt"},
	} {
		got, ok := parseSessionArgs(sessionArgs("/r", os.Args[0], s))
		if want := (session.Session{Provider: s.Provider, Issue: s.Issue, Mode: s.Mode}); !ok || !reflect.DeepEqual(*got, want) {
			t.Errorf("parseSessionArgs(sessionArgs(%+v)) = %+v, %v, want %+v, true", s, got, ok, want)
		}
	}
	if got, ok := parseSessionArgs([]string{os.Args[0], "session", "--issue=7", "--mode=review", "--", "claude"}); !ok || got.Issue != 7 || got.Mode != "review" {
		t.Errorf("parseSessionArgs with --issue=7 = %+v, %v, want #7 in review, true", got, ok)
	}
	got, ok := parseSessionArgs([]string{os.Args[0], "session", "--issue", "7", "--mode", "execute"})
	if !ok || got.Issue != 7 || got.Describe() != "the execute session for #7" {
		t.Errorf("parseSessionArgs in an older release's mode = %+v, %v, want the execute session for #7", got, ok)
	}
	for _, argv := range [][]string{
		{"claude.exe", "session", "--issue", "7", "--mode", "plan"},
		{os.Args[0], "end", "--issue", "7", "--mode", "plan"},
		{os.Args[0], "session", "--mode", "plan", "--", "--issue", "7"},
	} {
		if got, ok := parseSessionArgs(argv); ok {
			t.Errorf("parseSessionArgs(%q) = %+v, true, want false", argv, got)
		}
	}
}

func TestFreshBaseEmptyRemote(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	origin := t.TempDir()
	mustGit(t, origin, "init", "-q", "--bare", "-b", "main")
	mustGit(t, dir, "remote", "add", "origin", origin)
	_, err := e.freshBase(dir, "origin")
	want := "origin has no commits; push the first commit to origin before you start a session"
	if err == nil || err.Error() != want {
		t.Fatalf("freshBase() error = %v, want %q", err, want)
	}
	if strings.Contains(err.Error(), "set-head") {
		t.Errorf("error %q names git remote set-head, which fails on an empty remote", err)
	}
}

func TestFreshBaseRemoteWithoutMainOrHead(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	origin := t.TempDir()
	mustGit(t, origin, "init", "-q", "--bare", "-b", "main")
	commitAll(t, dir, "init")
	mustGit(t, dir, "remote", "add", "origin", origin)
	mustGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/dev", "HEAD:refs/heads/feature")
	_, err := e.freshBase(dir, "origin")
	want := "origin has neither a default branch nor a main branch; its branches are dev, feature; run: git remote set-head origin <branch>"
	if err == nil || err.Error() != want {
		t.Fatalf("freshBase() error = %v, want %q", err, want)
	}
	mustGit(t, dir, "remote", "set-head", "origin", "dev")
	base, err := e.freshBase(dir, "origin")
	if want := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD")); err != nil || base != want {
		t.Errorf("after set-head, freshBase() = %q, %v, want %q", base, err, want)
	}
}

func TestDraftFolders(t *testing.T) {
	t.Parallel()
	root := filepath.Join("repo", "main")
	plans := []string{filepath.Join(root, "plans")}
	for _, c := range []struct {
		mode string
		want []string
	}{
		{"draft", []string{os.TempDir()}},
		{"plan", plans},
		{"build", plans},
		{"review", plans},
		{"setup", nil},
		{"", nil},
	} {
		if got := draftFolders(root, c.mode); !slices.Equal(got, c.want) {
			t.Errorf("draftFolders(%q) = %q, want %q", c.mode, got, c.want)
		}
	}
}
