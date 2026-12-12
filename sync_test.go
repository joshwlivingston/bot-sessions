package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	syncBefore = "notes\n"
	syncAfter  = "more notes\n"
)

func runSyncCmd(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"sync"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// oldBlock is a rules block as older versions wrote it into AGENTS.md.
func oldBlock(body, version string) string {
	return beginMarkerPrefix + version + beginMarkerSuffix + "\n" + body + endMarker + "\n"
}

// oldRules has the headings of the shared rules that older versions wrote,
// with a local edit in Least weight.
const oldRules = "# Shared rules\n\nintro\n\n## Writing style\n\n- concise\n\n## Least weight\n\n- local edit\n\n## Verify independently\n\n- verify\n\n## Issue, plan, execute\n\n### Branch, commit, review, merge\n\n- branch\n\n## Tests\n\n- test\n\n## Comments\n\n- why\n\n## Spending\n\n- ask\n\n## Proofreading\n\nWhen asked:\n\n- fix\n"

const keptRules = "## Least weight\n\n- local edit\n\n## Verify independently\n\n- verify\n\n## Comments\n\n- why\n\n## Spending\n\n- ask\n\n## Proofreading\n\nWhen asked:\n\n- fix\n"

func TestSyncRemovesRulesBlock(t *testing.T) {
	dir := newRepo(t)
	path := filepath.Join(dir, agentsFile)
	project := "\n## This project\n\nmine\n"
	writeFile(t, path, syncBefore+oldBlock(oldRules, "v0.3.0-alpha")+project)
	code, out, errOut := runSyncCmd(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
	}
	if want := "removed the shared rules from AGENTS.md; kept Least weight, Verify independently, Comments, Spending, Proofreading as the repository's own rules\n"; !strings.HasPrefix(out, want) {
		t.Errorf("output = %q, want it to start with %q", out, want)
	}
	if got, want := readFile(t, path), syncBefore+keptRules+project; got != want {
		t.Errorf("AGENTS.md = %q, want %q", got, want)
	}
}

func TestSyncKeepsCRLFAndBOM(t *testing.T) {
	dir := newRepo(t)
	path := filepath.Join(dir, agentsFile)
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	const bom = "\xEF\xBB\xBF"
	writeFile(t, path, bom+crlf(syncBefore+oldBlock(oldRules, "v0.3.0-alpha")+syncAfter))
	if code, _, errOut := runSyncCmd(t); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
	}
	if got, want := readFile(t, path), bom+crlf(syncBefore+keptRules+syncAfter); got != want {
		t.Errorf("AGENTS.md = %q, want %q", got, want)
	}
}

func TestSyncRemovesBlockWithoutLocalSections(t *testing.T) {
	block := oldBlock("# Shared rules\n\n## Writing style\n\n- concise\n", "v0.1.0")
	for name, tt := range map[string]struct {
		before, want string
		crlf         bool
	}{
		"at the start":            {"", "## This project\n", false},
		"after a bom":             {"\xEF\xBB\xBF", "\xEF\xBB\xBF## This project\n", false},
		"after notes":             {"notes\n", "notes\n\n## This project\n", false},
		"after a blank line":      {"notes\n\n", "notes\n\n## This project\n", false},
		"crlf after a blank line": {"notes\n\n", "notes\n\n## This project\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := newRepo(t)
			path := filepath.Join(dir, agentsFile)
			text, want := tt.before+block+"\n## This project\n", tt.want
			if tt.crlf {
				text, want = strings.ReplaceAll(text, "\n", "\r\n"), strings.ReplaceAll(want, "\n", "\r\n")
			}
			writeFile(t, path, text)
			code, out, errOut := runSyncCmd(t)
			if code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
			}
			if !strings.HasPrefix(out, "removed the shared rules from AGENTS.md\n") {
				t.Errorf("output = %q", out)
			}
			if got := readFile(t, path); got != want {
				t.Errorf("AGENTS.md = %q, want %q", got, want)
			}
		})
	}
}

func TestSyncTwiceChangesNothing(t *testing.T) {
	dir := newRepo(t)
	runInitOK(t)
	path := filepath.Join(dir, agentsFile)
	writeFile(t, path, syncBefore+oldBlock(oldRules, "v0.3.0-alpha")+syncAfter)
	if code, _, errOut := runSyncCmd(t); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
	}
	data := readFile(t, path)
	code, out, errOut := runSyncCmd(t)
	if code != 0 || out != "already in sync; nothing changed\n" {
		t.Errorf("second sync: exit code = %d, stdout = %q, stderr = %q", code, out, errOut)
	}
	if readFile(t, path) != data {
		t.Errorf("AGENTS.md changed on the second run")
	}
}

func TestSyncLeavesAgentsWithoutBlock(t *testing.T) {
	for name, agents := range map[string]*string{"missing": nil, "no block": ptr(existingAgents)} {
		t.Run(name, func(t *testing.T) {
			dir := newRepo(t)
			runInitOK(t)
			path := filepath.Join(dir, agentsFile)
			if agents != nil {
				writeFile(t, path, *agents)
			}
			code, out, errOut := runSyncCmd(t)
			if code != 0 || out != "already in sync; nothing changed\n" {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q", code, out, errOut)
			}
			if agents == nil {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("stat AGENTS.md: err = %v, want it missing", err)
				}
			} else if got := readFile(t, path); got != *agents {
				t.Errorf("AGENTS.md = %q, want %q", got, *agents)
			}
		})
	}
}

func TestSyncRefusesBadBlock(t *testing.T) {
	conflict := strings.Replace(oldRules, "- local edit\n", "<<<<<<< AGENTS.md\n- local edit\n=======\n- shared\n>>>>>>> v0.3.0\n", 1)
	tests := []struct {
		name, agents, wantErr string
	}{
		{"conflict", syncBefore + oldBlock(conflict, "v0.3.0"), "bot-sessions sync: the rules block has an unresolved conflict at AGENTS.md:13; resolve it and remove the conflict markers\n"},
		{"no end marker", beginMarkerPrefix + "v1" + beginMarkerSuffix + "\nrules\n", "bot-sessions sync: AGENTS.md: bot-sessions begin marker has no end marker; fix the rules block by hand\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := newRepo(t)
			path := filepath.Join(dir, agentsFile)
			writeFile(t, path, tt.agents)
			code, out, errOut := runSyncCmd(t)
			if code != 1 || out != "" || errOut != tt.wantErr {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q; want 1, empty and %q", code, out, errOut, tt.wantErr)
			}
			if got := readFile(t, path); got != tt.agents {
				t.Errorf("AGENTS.md = %q, want it unchanged", got)
			}
		})
	}
}

func TestSyncRejectsArguments(t *testing.T) {
	newRepo(t)
	code, _, errOut := runSyncCmd(t, "extra")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if want := "bot-sessions sync: unexpected argument \"extra\"\n"; errOut != want {
		t.Errorf("stderr = %q, want %q", errOut, want)
	}
}

func ptr(s string) *string { return &s }

func TestFindRulesBlock(t *testing.T) {
	for name, nl := range map[string]string{"lf": "\n", "crlf": "\r\n"} {
		t.Run(name, func(t *testing.T) {
			text := strings.ReplaceAll("intro\n"+oldBlock("rule one\n", "v0.1.0")+"outro\n", "\n", nl)
			span, err := findRulesBlock(text)
			if err != nil {
				t.Fatal(err)
			}
			if span.Version != "v0.1.0" || span.Body != "rule one\n" {
				t.Errorf("span = %+v, want version v0.1.0 and body %q", span, "rule one\n")
			}
			if got, want := text[:span.Start]+text[span.End:], "intro"+nl+"outro"+nl; got != want {
				t.Errorf("text outside span = %q, want %q", got, want)
			}
		})
	}
	if _, err := findRulesBlock("# Notes\n"); err != errNoRulesBlock {
		t.Errorf("without a block: err = %v, want %v", err, errNoRulesBlock)
	}
}

const oldHook = "#!/bin/sh\n# bot-sessions:begin\nif command -v bot-sessions >/dev/null 2>&1; then bot-sessions check || exit 1; fi\n# bot-sessions:end\necho mine\n"

func TestSyncRemovesOldChecks(t *testing.T) {
	dir := newRepo(t)
	runInitOK(t)
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	workflow := filepath.Join(dir, ".github", "workflows", "bot-sessions.yml")
	writeFile(t, hook, oldHook)
	if err := os.MkdirAll(filepath.Dir(workflow), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, workflow, "jobs:\n  check:\n    steps:\n      - run: bot-sessions check\n")

	code, out, errOut := runSyncCmd(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
	}
	want := "removed bot-sessions check from .git/hooks/pre-commit\ndeleted .github/workflows/bot-sessions.yml, which ran bot-sessions check\n"
	if !strings.HasSuffix(out, want) {
		t.Errorf("output = %q, want it to end with %q", out, want)
	}
	if got := readFile(t, hook); got != "#!/bin/sh\necho mine\n" {
		t.Errorf("hook = %q, want the other lines kept", got)
	}
	if _, err := os.Stat(workflow); !os.IsNotExist(err) {
		t.Errorf("workflow stat err = %v, want it deleted", err)
	}
}

func TestSyncKeepsOtherWorkflow(t *testing.T) {
	dir := newRepo(t)
	runInitOK(t)
	workflow := filepath.Join(dir, ".github", "workflows", "bot-sessions.yml")
	if err := os.MkdirAll(filepath.Dir(workflow), 0o755); err != nil {
		t.Fatal(err)
	}
	const text = "jobs:\n  test:\n    steps:\n      - run: go test ./...\n"
	writeFile(t, workflow, text)
	code, out, errOut := runSyncCmd(t)
	if code != 0 || strings.Contains(out, "bot-sessions.yml") {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q; want 0 and the workflow left alone", code, out, errOut)
	}
	if got := readFile(t, workflow); got != text {
		t.Errorf("workflow = %q, want %q", got, text)
	}
}

func TestSyncWithoutOldChecks(t *testing.T) {
	newRepo(t)
	runInitOK(t)
	code, out, errOut := runSyncCmd(t)
	if code != 0 || strings.Contains(out, "bot-sessions check") {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q; want 0 and nothing removed", code, out, errOut)
	}
}
