package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/joshwlivingston/bot-sessions/internal/prdraft"
)

// hookOutputLimit is the size at which Claude Code shows a SessionStart
// hook's output only as a preview.
const hookOutputLimit = 10000

func TestRuleTopicsFitInHookOutput(t *testing.T) {
	t.Parallel()
	p := rulesParams{
		PushRemote:     strings.Repeat("p", 30),
		UpstreamRemote: strings.Repeat("u", 30),
		BaseBranch:     strings.Repeat("b", 30),
		UpstreamRepo:   strings.Repeat("o", 29) + "/" + strings.Repeat("r", 30),
	}
	for _, topic := range ruleTopics {
		text, _ := ruleTopic(topic)
		got := normalizeRules(renderRules(text, p)) + "\n"
		if n := utf8.RuneCountInString(got); n >= hookOutputLimit {
			t.Errorf("topic %s has %d characters, want fewer than %d", topic, n, hookOutputLimit)
		}
		if !strings.HasPrefix(text, "#") {
			t.Errorf("topic %s starts with %q, want a heading", topic, text[:min(len(text), 40)])
		}
	}
}

func TestSessionRulesInLinkedWorktree(t *testing.T) {
	t.Parallel()
	e, repo, _, _ := newRulesRepo(t)
	writeRule(t, repo, "override", "tests", "main checkout")
	mustGit(t, e.dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--allow-empty", "-qm", "init")
	wt := filepath.Join(t.TempDir(), "linked")
	mustGit(t, e.dir, "worktree", "add", "--detach", wt, "HEAD")
	dir := filepath.Join(wt, ".bot-sessions", "rules")
	writeRule(t, dir, "override", "shared-rules", "Prefer shared rules.")
	writeRule(t, dir, "override", "tests", "")
	large := strings.Repeat("long rule\n", 2000)
	writeRule(t, dir, "added", "a", large+"{upstreamRepo} {baseBranch} {upstreamRemote} {pushRemote}")
	for i := 1; i <= 10; i++ {
		writeRule(t, dir, "added", fmt.Sprintf("b%02d", i), fmt.Sprint(i))
	}
	got, err := e.sessionRules(wt)
	if err != nil {
		t.Fatal(err)
	}
	linked := *e
	linked.dir = wt
	var expected []string
	for _, call := range rulesCalls() {
		_, want, stderr := runRulesCmd(t, &linked, strings.Fields(call)[1:]...)
		if stderr != "" || got[call] != want {
			t.Fatalf("%s differs from the linked checkout: %s", call, stderr)
		}
		if want != "" {
			expected = append(expected, want)
		}
	}
	command := contextCommand("bot-sessions", got)
	if strings.Contains(command, "long rule") {
		t.Fatal("rule text appeared in the command")
	}
	args := strings.Fields(command)[1:]
	var stdout, stderr bytes.Buffer
	var context struct {
		HookSpecificOutput struct{ AdditionalContext string }
	}
	if linked.run(args, &stdout, &stderr) != 0 || json.Unmarshal(stdout.Bytes(), &context) != nil || context.HookSpecificOutput.AdditionalContext != strings.Join(expected, "\n") {
		t.Fatalf("incomplete SessionStart output: %s", stderr.String())
	}
	writeRule(t, dir, "override", "shared-rules", "changed during startup")
	stdout.Reset()
	if linked.run(args, &stdout, &stderr) == 0 || stdout.Len() != 0 {
		t.Fatal("startup accepted changed rules")
	}
	if !strings.Contains(got["rules shared-rules"], precedence) || got["rules tests"] != "" || !strings.HasPrefix(got["rules added 1"], large) || got["rules added 10"] != "9\n" {
		t.Fatal("wrong precedence, override or added slots")
	}
	if err := os.MkdirAll(filepath.Join(dir, "override", "checklists.md"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sessionRules(wt); err == nil || !strings.Contains(err.Error(), "checklists.md") {
		t.Fatalf("unreadable rules: %v", err)
	}
}

func TestRuleTopicsMatchFiles(t *testing.T) {
	t.Parallel()
	entries, err := ruleTopicFiles.ReadDir("rules")
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, e := range entries {
		files = append(files, strings.TrimSuffix(e.Name(), ".md"))
	}
	topics := slices.Sorted(slices.Values(ruleTopics))
	if !slices.Equal(files, topics) {
		t.Errorf("files under rules/ = %q, want the topics %q", files, topics)
	}
}

func TestRulePartsHoldKeptSections(t *testing.T) {
	t.Parallel()
	all := allRules()
	headings := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^#+ (.+)$`).FindAllStringSubmatch(all, -1) {
		headings[m[1]] = true
	}
	for _, h := range []string{"Writing style", "What a person reads", "Draft, plan, build, review", "Issues, plans, PRs and commits", "Incidental findings", "Checklists", "Tests"} {
		if !headings[h] {
			t.Errorf("the shared rules lack %q", h)
		}
	}
	for _, h := range []string{"Least weight", "Verify independently", "Comments", "Spending", "Proofreading", "This project"} {
		if headings[h] {
			t.Errorf("the shared rules hold %q", h)
		}
	}
	if !strings.Contains(all, "The repository's AGENTS.md wins where the two differ.") {
		t.Errorf("the shared rules leave out that AGENTS.md wins")
	}
}

func TestRulesSubmitThePullRequest(t *testing.T) {
	t.Parallel()
	all := allRules()
	if strings.Contains(all, "gh pr create --repo") {
		t.Errorf("the rules still tell the session to run gh pr create")
	}
	prDraft := "`" + prdraft.Dir + "/N.pr.md`"
	for _, want := range []string{prDraft, `bot-sessions -C C:\projects\app submit 60`} {
		if !strings.Contains(ruleSection(t, all, "### Branch, commit, review, merge"), want) {
			t.Errorf("the Branch, commit, review, merge section lacks %s", want)
		}
	}
	if !strings.Contains(ruleSection(t, all, "## Branch review"), prDraft) {
		t.Errorf("the Branch review section lacks %s", prDraft)
	}
	if strings.Contains(all, "The last step opens the PR") {
		t.Errorf("the rules still tell the plan to open the PR")
	}
	if !regexp.MustCompile(`(?m)^\| Excludes \|.*the PR's title and body`).MatchString(all) {
		t.Errorf("the table's Excludes row leaves out the PR's title and body")
	}
}

// ruleSection returns the text after heading, up to the next heading.
func ruleSection(t *testing.T, all, heading string) string {
	t.Helper()
	start := strings.Index(all, heading+"\n")
	if start < 0 {
		t.Fatalf("the rules lack the %s section", heading)
	}
	section := all[start+len(heading):]
	if end := regexp.MustCompile(`(?m)^#+ `).FindStringIndex(section); end != nil {
		section = section[:end[0]]
	}
	return section
}

func runRulesCmd(t *testing.T, e *env, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"rules"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestRulesFillsInRepository(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	mustGit(t, dir, "remote", "add", "origin", "https://github.com/o/r.git")
	placeholder := regexp.MustCompile(`\{(` + strings.Join(placeholders, "|") + `)\}`)
	for n, want := range map[string]string{"issue-plan-build": "`plans/N.md`", "who-does-what": "--repo o/r", "checklists": "`origin/main`"} {
		code, out, errOut := runRulesCmd(t, e, n)
		if code != 0 {
			t.Fatalf("rules %s: exit code = %d, stderr:\n%s", n, code, errOut)
		}
		if !strings.Contains(out, want) {
			t.Errorf("rules %s lacks %q", n, want)
		}
		if m := placeholder.FindString(out); m != "" {
			t.Errorf("rules %s holds placeholder %s", n, m)
		}
	}
}

func TestRulesWithoutConfigUsesDefaults(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	code, out, errOut := runRulesCmd(t, e, "issue-plan-build")
	if code != 0 || !strings.Contains(out, "`plans/N.md`") {
		t.Errorf("exit code = %d, stderr = %q; want 0 and the default plan file", code, errOut)
	}
}

func TestRulesRejectsUnknownTopic(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	for _, tt := range []struct {
		args    []string
		wantErr string
	}{
		{[]string{"1"}, `bot-sessions rules: topic "1" is unknown` + "\n"},
		{[]string{"x"}, `bot-sessions rules: topic "x" is unknown` + "\n"},
		{nil, "usage: bot-sessions rules TOPIC"},
	} {
		code, out, errOut := runRulesCmd(t, e, tt.args...)
		if code != 2 || out != "" || !strings.HasPrefix(errOut, tt.wantErr) {
			t.Errorf("rules %q: exit code = %d, stdout = %q, stderr = %q; want 2 and %q", tt.args, code, out, errOut, tt.wantErr)
		}
	}
}

// isolateRuleLevels points the user and machine levels at folders that
// don't exist yet, and returns them.
func isolateRuleLevels(t *testing.T, e *env) (user, machine string) {
	t.Helper()
	base := t.TempDir()
	user, machine = filepath.Join(base, "user"), filepath.Join(base, "machine")
	e.userRulesDir = func() (string, error) { return user, nil }
	e.machineRulesDir = func() string { return machine }
	return user, machine
}

// writeRule writes text to dir/kind/name.md, where kind is override or
// added.
func writeRule(t *testing.T, dir, kind, name, text string) string {
	t.Helper()
	path := filepath.Join(dir, kind, name+".md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, text)
	return path
}

// newRulesRepo creates a repository with origin o/r and returns its rules
// folder with the user and machine folders.
func newRulesRepo(t *testing.T) (e *env, repo, user, machine string) {
	t.Helper()
	dir := newRepo(t)
	e = testEnv(t, dir)
	mustGit(t, dir, "remote", "add", "origin", "https://github.com/o/r.git")
	user, machine = isolateRuleLevels(t, e)
	// git names the root with its own casing, which export prints.
	root := filepath.FromSlash(strings.TrimSpace(mustGit(t, dir, "rev-parse", "--show-toplevel")))
	return e, filepath.Join(root, ".bot-sessions", "rules"), user, machine
}

func TestRulesOverrideLevels(t *testing.T) {
	t.Parallel()
	e, repo, user, machine := newRulesRepo(t)
	builtIn, _ := ruleTopic("tests")
	for _, step := range []struct {
		dir, want string
	}{
		{"", normalizeRules(builtIn) + "\n"},
		{machine, "# Machine tests for {upstreamRepo}\n"},
		{user, "# User tests\n"},
		{repo, "# Repo tests\n"},
	} {
		if step.dir != "" {
			writeRule(t, step.dir, "override", "tests", step.want)
		}
		want := strings.NewReplacer("{upstreamRepo}", "o/r", "{baseBranch}", "main").Replace(step.want)
		code, out, errOut := runRulesCmd(t, e, "tests")
		if code != 0 || out != want {
			t.Errorf("after writing to %q: exit code = %d, stdout = %q, stderr = %q; want 0 and %q", step.dir, code, out, errOut, want)
		}
	}
}

func TestRulesEmptyOverrideTurnsTopicOff(t *testing.T) {
	t.Parallel()
	e, repo, _, machine := newRulesRepo(t)
	writeRule(t, repo, "override", "tests", "")
	writeRule(t, machine, "override", "checklists", " \r\n\n")
	for _, topic := range []string{"tests", "checklists"} {
		if code, out, errOut := runRulesCmd(t, e, topic); code != 0 || out != "" {
			t.Errorf("rules %s: exit code = %d, stdout = %q, stderr = %q; want 0 and nothing", topic, code, out, errOut)
		}
	}
	if code, out, _ := runRulesCmd(t, e, "branch-review"); code != 0 || !strings.HasPrefix(out, "## Branch review") {
		t.Errorf("rules branch-review: exit code = %d, stdout starts %q; want 0 and the built-in topic", code, out[:min(len(out), 40)])
	}
}

func TestRulesLeavesOutExportHeader(t *testing.T) {
	t.Parallel()
	e, repo, _, _ := newRulesRepo(t)
	header := "<!-- bot-sessions rules export: tests sha256:" + strings.Repeat("ab", 32) + " -->"
	for _, tt := range []struct{ text, want string }{
		{header + "\n# Tests\n", "# Tests\n"},
		{header + "\r\n# Tests\r\n", "# Tests\n"},
		{header, ""},
		{"<!-- a note -->\n# Tests\n", "<!-- a note -->\n# Tests\n"},
		{"# Tests\n" + header + "\n", "# Tests\n" + header + "\n"},
	} {
		writeRule(t, repo, "override", "tests", tt.text)
		if code, out, _ := runRulesCmd(t, e, "tests"); code != 0 || out != tt.want {
			t.Errorf("override %q: exit code = %d, stdout = %q; want 0 and %q", tt.text, code, out, tt.want)
		}
	}
}

func TestRulesCreatesNoLevelFolders(t *testing.T) {
	t.Parallel()
	e, repo, user, machine := newRulesRepo(t)
	if code, _, errOut := runRulesCmd(t, e, "tests"); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut)
	}
	for _, dir := range []string{filepath.Dir(repo), user, machine} {
		if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: err = %v, want it missing", dir, err)
		}
	}
}

func TestRulesAddedLoadsTopicsFromEveryLevel(t *testing.T) {
	t.Parallel()
	e, repo, user, machine := newRulesRepo(t)
	writeRule(t, machine, "added", "c-machine", "# C {upstreamRepo}\n")
	writeRule(t, user, "added", "a-user", "# A\n")
	writeRule(t, repo, "added", "b-repo", "# B\n")
	writeFile(t, filepath.Join(machine, "added", "notes.txt"), "# Skipped\n")
	for n, want := range []string{"# A\n", "# B\n", "# C o/r\n", "", ""} {
		code, out, errOut := runRulesCmd(t, e, "added", strconv.Itoa(n+1))
		if code != 0 || out != want {
			t.Errorf("rules added %d: exit code = %d, stdout = %q, stderr = %q; want 0 and %q", n+1, code, out, errOut, want)
		}
	}
	if code, out, errOut := runRulesCmd(t, e, "added", "10"); code != 0 || out != "" {
		t.Errorf("rules added 10: exit code = %d, stdout = %q, stderr = %q; want 0 and nothing", code, out, errOut)
	}
}

func TestRulesAddedHigherLevelReplacesName(t *testing.T) {
	t.Parallel()
	e, repo, user, _ := newRulesRepo(t)
	writeRule(t, user, "added", "a", "# User A\n")
	writeRule(t, user, "added", "b", "# User B\n")
	writeRule(t, repo, "added", "a", "# Repo A\n")
	for n, want := range []string{"# Repo A\n", "# User B\n", ""} {
		if _, out, _ := runRulesCmd(t, e, "added", strconv.Itoa(n+1)); out != want {
			t.Errorf("rules added %d = %q, want %q", n+1, out, want)
		}
	}
	writeRule(t, repo, "added", "a", "\n")
	for n, want := range []string{"# User B\n", ""} {
		if _, out, _ := runRulesCmd(t, e, "added", strconv.Itoa(n+1)); out != want {
			t.Errorf("with a hidden: rules added %d = %q, want %q", n+1, out, want)
		}
	}
}

func TestRulesAddedRejectsBadSlot(t *testing.T) {
	t.Parallel()
	e, _, _, _ := newRulesRepo(t)
	for _, args := range [][]string{nil, {"0"}, {"11"}, {"x"}, {"1", "2"}} {
		code, out, errOut := runRulesCmd(t, e, append([]string{"added"}, args...)...)
		if want := "usage: bot-sessions rules added N, where N is from 1 to 10\n"; code != 2 || out != "" || errOut != want {
			t.Errorf("rules added %q: exit code = %d, stdout = %q, stderr = %q; want 2 and %q", args, code, out, errOut, want)
		}
	}
}

func TestOptInHooksStayAsTheyAreWhenAddedTopicsChange(t *testing.T) {
	t.Parallel()
	e, repo, user, _ := newRulesRepo(t)
	if code, _, errOut := runOptInCode(t, e); code != 0 {
		t.Fatalf("opt-in: exit code = %d, stderr = %q", code, errOut)
	}
	settingsPath := filepath.Join(filepath.Dir(filepath.Dir(repo)), ".claude", "settings.json")
	before, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	added := writeRule(t, user, "added", "security", "# Security\n")
	if _, out, _ := runRulesCmd(t, e, "added", "1"); out != "# Security\n" {
		t.Errorf("after adding: rules added 1 = %q, want the new topic", out)
	}
	if err := os.Remove(added); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := runRulesCmd(t, e, "added", "1"); out != "" {
		t.Errorf("after removing: rules added 1 = %q, want nothing", out)
	}
	if after, err := os.ReadFile(settingsPath); err != nil || !bytes.Equal(after, before) {
		t.Errorf("settings changed: err = %v\n--- before\n%s\n--- after\n%s", err, before, after)
	}
}

func TestRulesIgnoresByteOrderMark(t *testing.T) {
	t.Parallel()
	e, repo, _, _ := newRulesRepo(t)
	bom := string(rune(0xFEFF))
	header := "<!-- bot-sessions rules export: tests sha256:" + strings.Repeat("ab", 32) + " -->"
	writeRule(t, repo, "override", "tests", bom+header+"\n# Tests\n")
	writeRule(t, repo, "override", "checklists", bom)
	writeRule(t, repo, "added", "a", bom+"\r\n")
	writeRule(t, repo, "added", "b", bom+"# B\n")
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"tests"}, "# Tests\n"},
		{[]string{"checklists"}, ""},
		{[]string{"added", "1"}, "# B\n"},
	} {
		if code, out, _ := runRulesCmd(t, e, tt.args...); code != 0 || out != tt.want {
			t.Errorf("rules %q: exit code = %d, stdout = %q; want 0 and %q", tt.args, code, out, tt.want)
		}
	}
}

func TestRulesExport(t *testing.T) {
	t.Parallel()
	e, repo, user, machine := newRulesRepo(t)
	builtIn, _ := ruleTopic("who-does-what")
	_, before, _ := runRulesCmd(t, e, "who-does-what")
	for level, dir := range map[string]string{"repo": repo, "user": user, "machine": machine} {
		path := filepath.Join(dir, "override", "who-does-what.md")
		code, out, errOut := runRulesCmd(t, e, "export", "who-does-what", "--level", level)
		if code != 0 || out != "wrote "+path+"\n" {
			t.Fatalf("export --level %s: exit code = %d, stdout = %q, stderr = %q", level, code, out, errOut)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		header, body, _ := strings.Cut(string(data), "\n")
		sum := sha256.Sum256([]byte(normalizeRules(builtIn)))
		if want := "<!-- bot-sessions rules export: who-does-what sha256:" + hex.EncodeToString(sum[:]) + " -->"; header != want {
			t.Errorf("%s: header = %q, want %q", level, header, want)
		}
		if body != normalizeRules(builtIn)+"\n" || !strings.Contains(body, "{upstreamRepo}") {
			t.Errorf("%s: body differs from the built-in topic with its placeholders", level)
		}
		if _, after, _ := runRulesCmd(t, e, "who-does-what"); after != before {
			t.Errorf("%s: rules who-does-what after export differs from the built-in output", level)
		}
	}
}

func TestRulesExportKeepsExistingFile(t *testing.T) {
	t.Parallel()
	e, repo, _, _ := newRulesRepo(t)
	path := writeRule(t, repo, "override", "tests", "# Mine\n")
	code, out, errOut := runRulesCmd(t, e, "export", "tests", "--level", "repo")
	if want := "bot-sessions rules export: " + path + " already exists\n"; code != 1 || out != "" || errOut != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q; want 1 and %q", code, out, errOut, want)
	}
	if data, _ := os.ReadFile(path); string(data) != "# Mine\n" {
		t.Errorf("file = %q, want it as it was", data)
	}
}

func TestRulesExportRejectsBadArguments(t *testing.T) {
	t.Parallel()
	e, _, user, _ := newRulesRepo(t)
	for _, tt := range []struct {
		args    []string
		wantErr string
	}{
		{[]string{"x", "--level", "user"}, `bot-sessions rules export: topic "x" is unknown`},
		{[]string{"tests", "--level", "team"}, `bot-sessions rules export: level "team" is unknown`},
		{[]string{"tests"}, "usage: bot-sessions rules export TOPIC --level repo|user|machine"},
		{[]string{"--level", "user"}, "usage: bot-sessions rules export TOPIC --level repo|user|machine"},
	} {
		code, out, errOut := runRulesCmd(t, e, append([]string{"export"}, tt.args...)...)
		if code != 2 || out != "" || !strings.HasPrefix(errOut, tt.wantErr) {
			t.Errorf("export %q: exit code = %d, stdout = %q, stderr = %q; want 2 and %q", tt.args, code, out, errOut, tt.wantErr)
		}
	}
	if _, err := os.Stat(user); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s: err = %v, want it missing", user, err)
	}
}

func TestRulesList(t *testing.T) {
	t.Parallel()
	e, repo, user, machine := newRulesRepo(t)
	writeRule(t, machine, "override", "tests", "# Machine tests\n")
	writeRule(t, user, "override", "checklists", "# User checklists\n")
	writeRule(t, repo, "override", "branch-review", "")
	writeRule(t, user, "added", "off", "# Hidden by the repo\n")
	writeRule(t, repo, "added", "off", "")
	for i := range 11 {
		dir := user
		if i%2 == 0 {
			dir = repo
		}
		writeRule(t, dir, "added", fmt.Sprintf("topic-%02d", i+1), "# Added\n")
	}
	code, out, errOut := runRulesCmd(t, e, "list")
	if code != 0 || errOut != "" {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut)
	}
	out = strings.NewReplacer(filepath.Dir(filepath.Dir(repo)), "<repo>", user, "<user>", machine, "<machine>").Replace(out)
	assertGolden(t, "rules-list", filepath.ToSlash(out))
}

func TestRulesListCreatesNoLevelFolders(t *testing.T) {
	t.Parallel()
	e, repo, user, machine := newRulesRepo(t)
	if code, _, errOut := runRulesCmd(t, e, "list"); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut)
	}
	for _, dir := range []string{filepath.Dir(repo), user, machine} {
		if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: err = %v, want it missing", dir, err)
		}
	}
}
