package main

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// hookOutputLimit is the size at which Claude Code shows a SessionStart
// hook's output only as a preview.
const hookOutputLimit = 10000

func TestRuleTopicsFitInHookOutput(t *testing.T) {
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

func TestRuleTopicsMatchFiles(t *testing.T) {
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
	all := allRules()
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
	all := allRules()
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
	for n, want := range map[string]string{"issue-plan-execute": "`plans/N.md`", "who-does-what": "--repo o/r", "checklists": "`origin/main`"} {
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
	code, out, errOut := runRulesCmd(t, "issue-plan-execute")
	if code != 0 || !strings.Contains(out, "`plans/N.md`") {
		t.Errorf("exit code = %d, stderr = %q; want 0 and the default plan file", code, errOut)
	}
}

func TestRulesRejectsUnknownTopic(t *testing.T) {
	newRepo(t)
	for _, tt := range []struct {
		args    []string
		wantErr string
	}{
		{[]string{"1"}, `bot-sessions rules: topic "1" is unknown` + "\n"},
		{[]string{"x"}, `bot-sessions rules: topic "x" is unknown` + "\n"},
		{nil, "usage: bot-sessions rules TOPIC"},
	} {
		code, out, errOut := runRulesCmd(t, tt.args...)
		if code != 2 || out != "" || !strings.HasPrefix(errOut, tt.wantErr) {
			t.Errorf("rules %q: exit code = %d, stdout = %q, stderr = %q; want 2 and %q", tt.args, code, out, errOut, tt.wantErr)
		}
	}
}
