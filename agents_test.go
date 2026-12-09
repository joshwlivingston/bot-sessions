package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const existingAgents = "# Agent notes\n\nUse tabs.\n"

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInitCreatesAgents(t *testing.T) {
	dir := newRepo(t)
	out := runInitOK(t)
	assertGolden(t, "agents-created.md", readFile(t, filepath.Join(dir, agentsFile)))
	if !strings.Contains(out, "created AGENTS.md\n") {
		t.Errorf("output = %q", out)
	}
}

func TestInitAddsRulesToExistingAgents(t *testing.T) {
	dir := newRepo(t)
	writeFile(t, filepath.Join(dir, agentsFile), existingAgents)
	out := runInitOK(t)
	got := readFile(t, filepath.Join(dir, agentsFile))
	assertGolden(t, "agents-existing-lf.md", got)
	if !strings.HasSuffix(got, "-->\n\n"+existingAgents) {
		t.Errorf("original text does not follow the block unchanged")
	}
	if !strings.Contains(out, "added shared rules to AGENTS.md\n") {
		t.Errorf("output = %q", out)
	}
}

func TestInitAddsRulesToExistingCRLFAgents(t *testing.T) {
	dir := newRepo(t)
	crlf := strings.ReplaceAll(existingAgents, "\n", "\r\n")
	writeFile(t, filepath.Join(dir, agentsFile), crlf)
	runInitOK(t)
	got := readFile(t, filepath.Join(dir, agentsFile))
	assertGolden(t, "agents-existing-crlf.md", got)
	if strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
		t.Errorf("file mixes LF into CRLF text")
	}
}

func TestInitKeepsBOMFirstInAgents(t *testing.T) {
	dir := newRepo(t)
	writeFile(t, filepath.Join(dir, agentsFile), "\xEF\xBB\xBF"+existingAgents)
	runInitOK(t)
	got := readFile(t, filepath.Join(dir, agentsFile))
	if want := "\xEF\xBB\xBF" + rulesBlock(version, testParams(defaultConfig.PlanFile)) + "\n" + existingAgents; got != want {
		t.Errorf("AGENTS.md = %q...", got[:20])
	}
}

func TestInitKeepsAgentsWithMarkers(t *testing.T) {
	dir := newRepo(t)
	adopted := "notes\n" + buildRulesBlock("old rules\n", "v0.0.1") + "more notes\n"
	writeFile(t, filepath.Join(dir, agentsFile), adopted)
	out := runInitOK(t)
	if got := readFile(t, filepath.Join(dir, agentsFile)); got != adopted {
		t.Errorf("AGENTS.md changed:\n%s", got)
	}
	if strings.Contains(out, "AGENTS.md") {
		t.Errorf("output mentions AGENTS.md: %q", out)
	}
}

func TestInitRejectsBrokenMarkersWithoutWriting(t *testing.T) {
	dir := newRepo(t)
	broken := "<!-- bot-sessions:begin version=v1 -->\nrules\n"
	writeFile(t, filepath.Join(dir, agentsFile), broken)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"init"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if got, want := stderr.String(), "bot-sessions init: AGENTS.md: bot-sessions begin marker has no end marker\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if got := readFile(t, filepath.Join(dir, agentsFile)); got != broken {
		t.Errorf("AGENTS.md changed")
	}
	if _, err := os.Stat(filepath.Join(dir, configFile)); err == nil {
		t.Errorf("config written despite the error")
	}
}

func TestInitWritesCustomPlanFile(t *testing.T) {
	dir := newRepo(t)
	writeFile(t, filepath.Join(dir, configFile), `{"planFile": "docs/plans/{n}.md"}`)
	runInitOK(t)
	got := readFile(t, filepath.Join(dir, agentsFile))
	if !strings.Contains(got, "save the plan as `docs/plans/N.md` in the main worktree") || !strings.Contains(got, "`docs/plans/` is gitignored") {
		t.Errorf("AGENTS.md lacks the custom plan path")
	}
	if strings.Contains(got, "`plans/N.md`") {
		t.Errorf("AGENTS.md still names the default plan path")
	}
}
