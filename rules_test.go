package main

import (
	"testing"
)

func TestRenderRules(t *testing.T) {
	p := rulesParams{PlanFile: "docs/plans/{n}.md", PushRemote: "fork", UpstreamRemote: "upstream", BaseBranch: "trunk", UpstreamRepo: "o/r"}
	got := renderRules("save `{planFile}`; `{planDir}` is gitignored; {upstreamRemote}/{baseBranch}; push -u {pushRemote}; --repo {upstreamRepo}", p)
	if want := "save `docs/plans/N.md`; `docs/plans/` is gitignored; upstream/trunk; push -u fork; --repo o/r"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRulesParamsFor(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	cfg := defaultConfig
	cfg.UpstreamRemote = "upstream"
	if got, want := rulesParamsFor(dir, cfg, "main"), (rulesParams{PlanFile: "plans/{n}.md", PushRemote: "origin", UpstreamRemote: "upstream", BaseBranch: "main", UpstreamRepo: "<owner>/<repo>"}); got != want {
		t.Errorf("without the remote: got %+v, want %+v", got, want)
	}
	git(t, dir, "remote", "add", "upstream", "git@github.com:o/r.git")
	git(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init")
	git(t, dir, "update-ref", "refs/remotes/upstream/trunk", "HEAD")
	git(t, dir, "symbolic-ref", "refs/remotes/upstream/HEAD", "refs/remotes/upstream/trunk")
	if got := rulesParamsFor(dir, cfg, "main"); got.BaseBranch != "trunk" || got.UpstreamRepo != "o/r" {
		t.Errorf("with the remote: got %+v, want trunk and o/r", got)
	}
}
