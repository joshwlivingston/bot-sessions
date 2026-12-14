package main

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// hookOutputLimit is the size at which Claude Code shows a SessionStart
// hook's output only as a preview.
const hookOutputLimit = 10000

func TestRulePartsFitInHookOutput(t *testing.T) {
	p := rulesParams{
		PushRemote:     strings.Repeat("p", 30),
		UpstreamRemote: strings.Repeat("u", 30),
		BaseBranch:     strings.Repeat("b", 30),
		UpstreamRepo:   strings.Repeat("o", 29) + "/" + strings.Repeat("r", 30),
	}
	parts := ruleParts()
	if len(parts) != 3 {
		t.Fatalf("got %d parts, want 3", len(parts))
	}
	for i, part := range parts {
		got := normalizeRules(renderRules(part, p)) + "\n"
		if n := utf8.RuneCountInString(got); n >= hookOutputLimit {
			t.Errorf("part %d has %d characters, want fewer than %d", i+1, n, hookOutputLimit)
		}
		if !strings.HasPrefix(part, "#") {
			t.Errorf("part %d starts with %q, want a heading", i+1, part[:min(len(part), 40)])
		}
	}
}

func TestRulePartsHoldKeptSections(t *testing.T) {
	all := strings.Join(ruleParts(), "\n")
	headings := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^#+ (.+)$`).FindAllStringSubmatch(all, -1) {
		headings[m[1]] = true
	}
	for _, h := range []string{"Writing style", "What a person reads", "Issue, plan, execute", "Issues, plans, PRs and commits", "Incidental findings", "Checklists", "Tests"} {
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

func TestRulesOpenThePullRequestOnce(t *testing.T) {
	all := strings.Join(ruleParts(), "\n")
	if n := strings.Count(all, "gh pr create --repo"); n != 1 {
		t.Errorf("the rules name the gh pr create command %d times, want 1", n)
	}
	start := strings.Index(all, "### Branch, commit, review, merge")
	if start < 0 {
		t.Fatal("the rules lack the Branch, commit, review, merge section")
	}
	section := all[start+len("### Branch, commit, review, merge"):]
	if end := regexp.MustCompile(`(?m)^#+ `).FindStringIndex(section); end != nil {
		section = section[:end[0]]
	}
	if !strings.Contains(section, "gh pr create --repo") {
		t.Errorf("the Branch, commit, review, merge section lacks the gh pr create command")
	}
	if strings.Contains(all, "The last step opens the PR") {
		t.Errorf("the rules still tell the plan to open the PR")
	}
	if !regexp.MustCompile(`(?m)^\| Excludes \|.*the PR's title and body`).MatchString(all) {
		t.Errorf("the table's Excludes row leaves out the PR's title and body")
	}
}

func runRulesCmd(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"rules"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestRulesFillsInRepository(t *testing.T) {
	dir := newRepo(t)
	git(t, dir, "remote", "add", "origin", "https://github.com/o/r.git")
	placeholder := regexp.MustCompile(`\{(` + strings.Join(placeholders, "|") + `)\}`)
	for n, want := range map[string]string{"1": "`plans/N.md`", "2": "--repo o/r", "3": "`origin/main`"} {
		code, out, errOut := runRulesCmd(t, n)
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
	newRepo(t)
	code, out, errOut := runRulesCmd(t, "1")
	if code != 0 || !strings.Contains(out, "`plans/N.md`") {
		t.Errorf("exit code = %d, stderr = %q; want 0 and the default plan file", code, errOut)
	}
}

func TestRulesRejectsBadPart(t *testing.T) {
	newRepo(t)
	for _, tt := range []struct {
		args    []string
		wantErr string
	}{
		{[]string{"4"}, `bot-sessions rules: part "4" is not a number from 1 to 3` + "\n"},
		{[]string{"x"}, `bot-sessions rules: part "x" is not a number from 1 to 3` + "\n"},
		{nil, "usage: bot-sessions rules N"},
	} {
		code, out, errOut := runRulesCmd(t, tt.args...)
		if code != 2 || out != "" || !strings.HasPrefix(errOut, tt.wantErr) {
			t.Errorf("rules %q: exit code = %d, stdout = %q, stderr = %q; want 2 and %q", tt.args, code, out, errOut, tt.wantErr)
		}
	}
}
