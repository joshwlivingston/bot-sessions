package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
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

func TestSyncWritesCustomPlanFile(t *testing.T) {
	dir := newRepo(t)
	runInitOK(t)
	writeFile(t, filepath.Join(dir, configFile), `{"planFile": "docs/plans/{n}.md"}`)
	if code, _, errOut := runSyncCmd(t); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
	}
	if got := readFile(t, filepath.Join(dir, agentsFile)); !strings.Contains(got, "save the plan as `docs/plans/N.md` in the main worktree") {
		t.Errorf("AGENTS.md lacks the custom plan path")
	}
	if code, _, errOut := runCheckCode(t); code != 0 {
		t.Errorf("check after sync: exit code = %d, stderr:\n%s", code, errOut)
	}
}

func TestSyncReplacesRulesBlock(t *testing.T) {
	dir := newRepo(t)
	path := filepath.Join(dir, agentsFile)
	writeFile(t, path, syncBefore+buildRulesBlock("old rules\n", "v0.0.1")+syncAfter)

	code, out, errOut := runSyncCmd(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
	}
	want := "updated shared rules in AGENTS.md from v0.0.1 to " + version + "\n" +
		"bot-sessions " + version + " stores no rules for v0.0.1 to merge with; any local edits in the block were replaced\n" + settingsCreated
	if out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
	got := readFile(t, path)
	assertGolden(t, "sync-replaced.md", got)
	before, rest, ok := strings.Cut(got, rulesBlock(version, testParams(defaultConfig.PlanFile)))
	if !ok {
		t.Fatalf("AGENTS.md lacks the embedded rules block:\n%s", got)
	}
	if before != syncBefore || rest != syncAfter {
		t.Errorf("text outside the block = %q, %q; want %q, %q", before, rest, syncBefore, syncAfter)
	}
}

func TestSyncReplacesUnchangedBlockQuietly(t *testing.T) {
	dir := newRepo(t)
	path := filepath.Join(dir, agentsFile)
	writeFile(t, path, syncBefore+buildRulesBlock(renderRules(embeddedRules, testParams(defaultConfig.PlanFile)), "v0.0.1")+syncAfter)

	code, out, errOut := runSyncCmd(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
	}
	if want := "updated shared rules in AGENTS.md from v0.0.1 to " + version + "\n" + settingsCreated; out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
	if got, want := readFile(t, path), syncBefore+rulesBlock(version, testParams(defaultConfig.PlanFile))+syncAfter; got != want {
		t.Errorf("AGENTS.md = %q, want %q", got, want)
	}
}

func TestSyncKeepsCRLFAndBOM(t *testing.T) {
	dir := newRepo(t)
	path := filepath.Join(dir, agentsFile)
	bom := "\xEF\xBB\xBF"
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	writeFile(t, path, bom+crlf(syncBefore+buildRulesBlock("old rules\n", "v0.0.1")+syncAfter))

	if code, _, errOut := runSyncCmd(t); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
	}
	got := readFile(t, path)
	if want := bom + crlf(syncBefore+rulesBlock(version, testParams(defaultConfig.PlanFile))+syncAfter); got != want {
		t.Errorf("AGENTS.md = %q, want %q", got, want)
	}
	if strings.Count(got, "\n") != strings.Count(got, "\r\n") {
		t.Errorf("AGENTS.md has a bare LF")
	}
}

func TestSyncTwiceChangesNothing(t *testing.T) {
	dir := newRepo(t)
	path := filepath.Join(dir, agentsFile)
	writeFile(t, path, syncBefore+buildRulesBlock("old rules\n", "v0.0.1")+syncAfter)
	if code, _, errOut := runSyncCmd(t); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
	}
	data := readFile(t, path)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	code, out, _ := runSyncCmd(t)
	if code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	if want := "shared rules already at " + version + "; nothing changed\n"; out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if readFile(t, path) != data || !after.ModTime().Equal(info.ModTime()) {
		t.Errorf("AGENTS.md changed on the second run")
	}
}

func TestSyncFailures(t *testing.T) {
	tests := []struct {
		name    string
		agents  *string
		wantErr string
	}{
		{"missing", nil, "bot-sessions sync: AGENTS.md not found; run bot-sessions init first\n"},
		{"no markers", ptr("# Rules\n"), "bot-sessions sync: AGENTS.md has no bot-sessions rules block; run bot-sessions init first\n"},
		{"no end marker", ptr(beginMarkerPrefix + "v1" + beginMarkerSuffix + "\nrules\n"), "bot-sessions sync: AGENTS.md: bot-sessions begin marker has no end marker\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := newRepo(t)
			path := filepath.Join(dir, agentsFile)
			if tt.agents != nil {
				writeFile(t, path, *tt.agents)
			}
			code, out, errOut := runSyncCmd(t)
			if code != 1 {
				t.Errorf("exit code = %d, want 1", code)
			}
			if out != "" {
				t.Errorf("stdout = %q, want empty", out)
			}
			if errOut != tt.wantErr {
				t.Errorf("stderr = %q, want %q", errOut, tt.wantErr)
			}
			if tt.agents == nil {
				if _, err := os.Stat(path); err == nil {
					t.Errorf("AGENTS.md created")
				}
			} else if got := readFile(t, path); got != *tt.agents {
				t.Errorf("AGENTS.md = %q, want %q", got, *tt.agents)
			}
		})
	}
}

// withStoredRules makes rules the stored rules of version.
func withStoredRules(t *testing.T, version, rules string) {
	t.Helper()
	old := rulesHistory
	t.Cleanup(func() { rulesHistory = old })
	rulesHistory = fstest.MapFS{version + ".md": {Data: []byte(rules)}}
}

const (
	sharedLine   = "- Use US English."
	oldShared    = "- Use British English."
	editedLine   = "- Be concise. Put the point first. Cut filler, hedging and preamble."
	localEdit    = "- Be brief."
	storedVer    = "v0.1.0"
	conflictEdit = "- Use Canadian English."
)

// storedBase is the shared rules as storedVer shipped them: one line differs
// from the embedded rules.
func storedBase(t *testing.T) string {
	t.Helper()
	if strings.Count(embeddedRules, sharedLine+"\n") != 1 {
		t.Fatalf("rules.md lacks %q", sharedLine)
	}
	return strings.Replace(embeddedRules, sharedLine+"\n", oldShared+"\n", 1)
}

func TestSyncKeepsLocalEdits(t *testing.T) {
	for _, eol := range []string{"\n", "\r\n"} {
		t.Run(fmt.Sprintf("%q", eol), func(t *testing.T) {
			dir := newRepo(t)
			path := filepath.Join(dir, agentsFile)
			base := storedBase(t)
			withStoredRules(t, storedVer, base)
			ours := strings.Replace(renderRules(base, testParams(defaultConfig.PlanFile)), editedLine, localEdit, 1)
			lines := func(s string) string { return strings.ReplaceAll(s, "\n", eol) }
			writeFile(t, path, lines(syncBefore+buildRulesBlock(ours, storedVer)+syncAfter))

			code, out, errOut := runSyncCmd(t)
			if code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
			}
			if want := "updated shared rules in AGENTS.md from " + storedVer + " to " + version + "\n" + settingsCreated; out != want {
				t.Errorf("output = %q, want %q", out, want)
			}
			want := strings.Replace(rulesBlock(version, testParams(defaultConfig.PlanFile)), editedLine, localEdit, 1)
			if got := readFile(t, path); got != lines(syncBefore+want+syncAfter) {
				t.Errorf("AGENTS.md = %q, want %q", got, lines(syncBefore+want+syncAfter))
			}
		})
	}
}

func TestSyncConflict(t *testing.T) {
	dir := newRepo(t)
	runInitOK(t)
	withStoredRules(t, storedVer, storedBase(t))
	editAgents(t, dir, "version="+version, "version="+storedVer)
	editAgents(t, dir, sharedLine+"\n", conflictEdit+"\n")

	code, out, errOut := runSyncCmd(t)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if want := "updated shared rules in AGENTS.md from " + storedVer + " to " + version + "\n"; out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
	assertGolden(t, "sync-conflict", errOut)
	assertGolden(t, "sync-conflict.md", readFile(t, filepath.Join(dir, agentsFile)))

	code, _, checkErr := runCheckCode(t)
	if code != 1 {
		t.Fatalf("check exit code = %d, want 1", code)
	}
	syncLine, _, _ := strings.Cut(errOut, ": a local edit")
	checkLine, _, _ := strings.Cut(checkErr, ": the rules block")
	if syncLine != checkLine {
		t.Errorf("check names %q, sync names %q", checkLine, syncLine)
	}
}

func TestSyncRefusesUnresolvedConflict(t *testing.T) {
	dir := newRepo(t)
	runInitOK(t)
	editAgents(t, dir, sharedLine+"\n", "<<<<<<< AGENTS.md\n"+conflictEdit+"\n=======\n"+sharedLine+"\n>>>>>>> v0.2.0\n")
	path := filepath.Join(dir, agentsFile)
	before := readFile(t, path)
	line := strings.Count(before[:strings.Index(before, "<<<<<<<")], "\n") + 1

	code, out, errOut := runSyncCmd(t)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if out != "" {
		t.Errorf("stdout = %q, want empty", out)
	}
	if want := fmt.Sprintf("AGENTS.md:%d: the rules block has an unresolved conflict; resolve it and remove the conflict markers\n", line); errOut != want {
		t.Errorf("stderr = %q, want %q", errOut, want)
	}
	if readFile(t, path) != before {
		t.Errorf("AGENTS.md changed")
	}
}

func TestSyncStoredVersionWithoutEdits(t *testing.T) {
	dir := newRepo(t)
	path := filepath.Join(dir, agentsFile)
	base := storedBase(t)
	withStoredRules(t, storedVer, base)
	writeFile(t, path, syncBefore+buildRulesBlock(renderRules(base, testParams(defaultConfig.PlanFile)), storedVer)+syncAfter)

	code, out, errOut := runSyncCmd(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
	}
	if want := "updated shared rules in AGENTS.md from " + storedVer + " to " + version + "\n" + settingsCreated; out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
	if got, want := readFile(t, path), syncBefore+rulesBlock(version, testParams(defaultConfig.PlanFile))+syncAfter; got != want {
		t.Errorf("AGENTS.md = %q, want %q", got, want)
	}
}

func TestSyncPlanFileChangeKeepsEdits(t *testing.T) {
	tests := []struct{ oldPlanFile, newPlanFile, oldPath, newPath string }{
		{"plans/{n}.md", "docs/plans/{n}.md", "plans/N.md", "docs/plans/N.md"},
		{"plans/{n}/plan.md", "docs/{n}-plan.md", "plans/N/plan.md", "docs/N-plan.md"},
	}
	for _, tt := range tests {
		t.Run(tt.oldPlanFile, func(t *testing.T) {
			dir := newRepo(t)
			runInitOK(t)
			withStoredRules(t, storedVer, embeddedRules)
			ours := strings.Replace(renderRules(embeddedRules, testParams(tt.oldPlanFile)), editedLine, localEdit, 1)
			writeFile(t, filepath.Join(dir, agentsFile), syncBefore+buildRulesBlock(ours, storedVer)+syncAfter)
			writeFile(t, filepath.Join(dir, configFile), `{"planFile": "`+tt.newPlanFile+`"}`)

			if code, _, errOut := runSyncCmd(t); code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
			}
			got := readFile(t, filepath.Join(dir, agentsFile))
			want := strings.Replace(rulesBlock(version, testParams(tt.newPlanFile)), editedLine, localEdit, 1)
			if got != syncBefore+want+syncAfter {
				t.Errorf("AGENTS.md = %q, want %q", got, syncBefore+want+syncAfter)
			}
			if strings.Contains(got, "`"+tt.oldPath+"`") || !strings.Contains(got, "`"+tt.newPath+"`") {
				t.Errorf("AGENTS.md keeps %q or lacks %q", tt.oldPath, tt.newPath)
			}
			if code, _, errOut := runCheckCode(t); code != 0 {
				t.Errorf("check after sync: exit code = %d, stderr:\n%s", code, errOut)
			}
		})
	}
}

func TestSyncRemoteChangeKeepsEdits(t *testing.T) {
	dir := newRepo(t)
	runInitOK(t)
	withStoredRules(t, storedVer, embeddedRules)
	ours := strings.Replace(renderRules(embeddedRules, testParams(defaultConfig.PlanFile)), editedLine, localEdit, 1)
	writeFile(t, filepath.Join(dir, agentsFile), syncBefore+buildRulesBlock(ours, storedVer)+syncAfter)
	writeFile(t, filepath.Join(dir, configFile), `{"pushRemote": "fork", "upstreamRemote": "upstream"}`)
	git(t, dir, "remote", "add", "upstream", "https://github.com/o/r.git")

	if code, _, errOut := runSyncCmd(t); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
	}
	got := readFile(t, filepath.Join(dir, agentsFile))
	p := rulesParams{PlanFile: defaultConfig.PlanFile, PushRemote: "fork", UpstreamRemote: "upstream", BaseBranch: "main", UpstreamRepo: "o/r"}
	want := strings.Replace(rulesBlock(version, p), editedLine, localEdit, 1)
	if got != syncBefore+want+syncAfter {
		t.Errorf("AGENTS.md = %q, want %q", got, syncBefore+want+syncAfter)
	}
	for _, s := range []string{"push -u fork feat/csv-export", "`upstream/main`", "--repo o/r"} {
		if !strings.Contains(got, s) {
			t.Errorf("AGENTS.md lacks %q", s)
		}
	}
}

func TestSyncKeepsBaseBranchWithoutRemoteHead(t *testing.T) {
	for _, stored := range []bool{true, false} {
		t.Run(fmt.Sprint("stored=", stored), func(t *testing.T) {
			dir := newRepo(t)
			runInitOK(t)
			blockVer := "v0.0.0-unstored"
			if stored {
				blockVer = storedVer
				withStoredRules(t, storedVer, embeddedRules)
			}
			p := testParams(defaultConfig.PlanFile)
			p.BaseBranch = "trunk"
			writeFile(t, filepath.Join(dir, agentsFile), syncBefore+buildRulesBlock(renderRules(embeddedRules, p), blockVer)+syncAfter)

			if code, _, errOut := runSyncCmd(t); code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
			}
			if got, want := readFile(t, filepath.Join(dir, agentsFile)), syncBefore+rulesBlock(version, p)+syncAfter; got != want {
				t.Errorf("AGENTS.md = %q, want %q", got, want)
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
