package main

import (
	"strings"
	"testing"
)

func TestFreshBaseEmptyRemote(t *testing.T) {
	dir := newRepo(t)
	origin := t.TempDir()
	mustGit(t, origin, "init", "-q", "--bare", "-b", "main")
	mustGit(t, dir, "remote", "add", "origin", origin)
	_, err := freshBase(dir, "origin")
	want := "origin has no commits; push the first commit to origin before you start a session"
	if err == nil || err.Error() != want {
		t.Fatalf("freshBase() error = %v, want %q", err, want)
	}
	if strings.Contains(err.Error(), "set-head") {
		t.Errorf("error %q names git remote set-head, which fails on an empty remote", err)
	}
}

func TestFreshBaseRemoteWithoutMainOrHead(t *testing.T) {
	dir := newRepo(t)
	origin := t.TempDir()
	mustGit(t, origin, "init", "-q", "--bare", "-b", "main")
	commitAll(t, dir, "init")
	mustGit(t, dir, "remote", "add", "origin", origin)
	mustGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/dev", "HEAD:refs/heads/feature")
	_, err := freshBase(dir, "origin")
	want := "origin has neither a default branch nor a main branch; its branches are dev, feature; run: git remote set-head origin <branch>"
	if err == nil || err.Error() != want {
		t.Fatalf("freshBase() error = %v, want %q", err, want)
	}
	mustGit(t, dir, "remote", "set-head", "origin", "dev")
	base, err := freshBase(dir, "origin")
	if want := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD")); err != nil || base != want {
		t.Errorf("after set-head, freshBase() = %q, %v, want %q", base, err, want)
	}
}
