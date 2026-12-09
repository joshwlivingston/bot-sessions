package main

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestStoredRules(t *testing.T) {
	old := rulesHistory
	t.Cleanup(func() { rulesHistory = old })
	rulesHistory = fstest.MapFS{"v1.0.0.md": {Data: []byte("rule one\n")}}

	if got, ok := storedRules("v1.0.0"); !ok || got != "rule one\n" {
		t.Errorf("storedRules(v1.0.0) = %q, %v; want %q, true", got, ok, "rule one\n")
	}
	if got, ok := storedRules("v2.0.0"); ok || got != "" {
		t.Errorf("storedRules(v2.0.0) = %q, %v; want \"\", false", got, ok)
	}
}

func TestRulesBlockSnapshot(t *testing.T) {
	assertGolden(t, "rules-block", rulesBlock("v1.2.3", testParams(defaultConfig.PlanFile)))
}

func TestRulesBlockIgnoresCRLF(t *testing.T) {
	lf := strings.ReplaceAll(embeddedRules, "\r\n", "\n")
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")
	if got, want := buildRulesBlock(crlf, "v1.2.3"), buildRulesBlock(lf, "v1.2.3"); got != want {
		t.Errorf("CRLF rules gave a different block:\n%q\nwant\n%q", got[:80], want[:80])
	}
}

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
	if got, want := rulesParamsFor(dir, cfg, "main"), (rulesParams{PlanFile: "plans/{n}.md", PushRemote: "origin", UpstreamRemote: "upstream", BaseBranch: "main", UpstreamRepo: "{owner}/{repo}"}); got != want {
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

func TestFindRulesBlock(t *testing.T) {
	text := "intro\n" + buildRulesBlock("rule one\n", "v0.1.0") + "outro\n"
	span, err := findRulesBlock(text)
	if err != nil {
		t.Fatal(err)
	}
	if span.Version != "v0.1.0" {
		t.Errorf("Version = %q, want v0.1.0", span.Version)
	}
	if span.Body != "rule one\n" {
		t.Errorf("Body = %q, want %q", span.Body, "rule one\n")
	}
	if got := text[:span.Start] + text[span.End:]; got != "intro\noutro\n" {
		t.Errorf("text outside span = %q, want %q", got, "intro\noutro\n")
	}
}

func TestFindRulesBlockCRLF(t *testing.T) {
	text := strings.ReplaceAll("intro\n"+buildRulesBlock("rule one\n", "v0.1.0")+"outro\n", "\n", "\r\n")
	span, err := findRulesBlock(text)
	if err != nil {
		t.Fatal(err)
	}
	if span.Body != "rule one\n" {
		t.Errorf("Body = %q, want %q", span.Body, "rule one\n")
	}
	if got := text[:span.Start] + text[span.End:]; got != "intro\r\noutro\r\n" {
		t.Errorf("text outside span = %q", got)
	}
}

func TestFindRulesBlockMissing(t *testing.T) {
	_, err := findRulesBlock("# Notes\n")
	if err != errNoRulesBlock {
		t.Errorf("err = %v, want %v", err, errNoRulesBlock)
	}
}

func TestFindRulesBlockMissingEnd(t *testing.T) {
	_, err := findRulesBlock("<!-- bot-sessions:begin version=v1 -->\nrules\n")
	if err == nil || err.Error() != "bot-sessions begin marker has no end marker" {
		t.Errorf("err = %v", err)
	}
}

// testParams is what rulesParamsFor reads in a repository without remotes.
func testParams(planFile string) rulesParams {
	return rulesParams{PlanFile: planFile, PushRemote: "origin", UpstreamRemote: "origin", BaseBranch: "main", UpstreamRepo: unknownRepo}
}
