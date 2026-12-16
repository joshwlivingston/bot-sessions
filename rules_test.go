package main

import (
	"testing"
)

func TestRenderRules(t *testing.T) {
	t.Parallel()
	p := rulesParams{PushRemote: "fork", UpstreamRemote: "upstream", BaseBranch: "trunk", UpstreamRepo: "o/r"}
	got := renderRules("{upstreamRemote}/{baseBranch}; push -u {pushRemote}; --repo {upstreamRepo}", p)
	if want := "upstream/trunk; push -u fork; --repo o/r"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRulesParamsFor(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e := testEnv(t, dir)
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init")
	mustGit(t, dir, "remote", "add", "origin", "git@github.com:me/r.git")
	mustGit(t, dir, "update-ref", "refs/remotes/origin/dev", "HEAD")
	mustGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/dev")
	if got, want := e.rulesParamsFor(dir, "main"), (rulesParams{PushRemote: "origin", UpstreamRemote: "origin", BaseBranch: "dev", UpstreamRepo: "me/r"}); got != want {
		t.Errorf("with origin only: got %+v, want %+v", got, want)
	}
	mustGit(t, dir, "remote", "add", "upstream", "git@github.com:o/r.git")
	mustGit(t, dir, "remote", "add", "fork", "git@github.com:bot/r.git")
	if got, want := e.rulesParamsFor(dir, "main"), (rulesParams{PushRemote: "fork", UpstreamRemote: "upstream", BaseBranch: "main", UpstreamRepo: "o/r"}); got != want {
		t.Errorf("with upstream and fork, before upstream/HEAD: got %+v, want %+v", got, want)
	}
	mustGit(t, dir, "update-ref", "refs/remotes/upstream/trunk", "HEAD")
	mustGit(t, dir, "symbolic-ref", "refs/remotes/upstream/HEAD", "refs/remotes/upstream/trunk")
	if got := e.rulesParamsFor(dir, "main"); got.BaseBranch != "trunk" {
		t.Errorf("with upstream/HEAD: got %+v, want trunk", got)
	}
}
