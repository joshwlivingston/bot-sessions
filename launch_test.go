package main

import (
	"os"
	"strings"
	"testing"
)

func TestParseSessionArgs(t *testing.T) {
	t.Parallel()
	for _, s := range []session{{issue: 422, mode: "plan"}, {issue: 7, mode: "build", replace: true, fresh: "abc"}, {mode: "draft", promptFile: "p.txt"}} {
		got, ok := parseSessionArgs(sessionArgs(os.Args[0], s))
		if want := (sessionProcess{issue: s.issue, mode: s.mode}); !ok || got != want {
			t.Errorf("parseSessionArgs(sessionArgs(%+v)) = %+v, %v, want %+v, true", s, got, ok, want)
		}
	}
	if got, ok := parseSessionArgs([]string{os.Args[0], "session", "--issue=7", "--mode=review", "--", "claude"}); !ok || got != (sessionProcess{issue: 7, mode: "review"}) {
		t.Errorf("parseSessionArgs with --issue=7 = %+v, %v, want #7 in review, true", got, ok)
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
