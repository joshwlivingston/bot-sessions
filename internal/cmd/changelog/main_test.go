package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata/*.golden")

// testdataDir is absolute because tests change the working directory.
var testdataDir = func() string {
	wd, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	return filepath.Join(wd, "testdata")
}()

func assertGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join(testdataDir, name+".golden")
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s mismatch\n--- got\n%s\n--- want\n%s", path, got, want)
	}
}

func TestPRNumbers(t *testing.T) {
	got := prNumbers([]string{
		"feat: add start -all (#88)",
		"docs: fix a typo",
		"fix: mention (#3) in the middle",
		"chore: bump (#12)  ",
		"",
	})
	if want := []int{88, 12}; !reflect.DeepEqual(got, want) {
		t.Errorf("prNumbers = %v, want %v", got, want)
	}
}

func TestParseClosingIssues(t *testing.T) {
	out := []byte(`{"data":{"repository":{"url":"https://github.com/o/r",
		"p90":{"closingIssuesReferences":{"nodes":[{"number":81,"title":"Close the session","labels":{"nodes":[{"name":"bug"}]}}]}},
		"p88":{"closingIssuesReferences":{"nodes":[]}},
		"p95":null}}}`)
	url, issues, err := parseClosingIssues(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []issue{{Number: 81, Title: "Close the session", Labels: []string{"bug"}}}
	if url != "https://github.com/o/r" || !reflect.DeepEqual(issues, want) {
		t.Errorf("parseClosingIssues = %q, %+v", url, issues)
	}
	if _, _, err := parseClosingIssues([]byte(`{"data":{"repository":null}}`)); err == nil || err.Error() != "the gh api graphql output names no repository" {
		t.Errorf("missing repository: err = %v", err)
	}
}

func TestCodeSpans(t *testing.T) {
	tests := map[string]string{
		"Adopt a repository with bot-sessions init":              "Adopt a repository with `bot-sessions init`",
		"bot-sessions status lists an issue as ready":            "`bot-sessions status` lists an issue as ready",
		"Track the sessions that bot-sessions starts":            "Track the sessions that `bot-sessions` starts",
		"Warn when several bot-sessions binaries are on PATH":    "Warn when several `bot-sessions` binaries are on PATH",
		"Already `bot-sessions sync` in backticks":               "Already `bot-sessions sync` in backticks",
		"Run `bot-sessions start -all` after bot-sessions init":  "Run `bot-sessions start -all` after `bot-sessions init`",
		"Install bot-sessions.exe and the bot-sessions-hook":     "Install bot-sessions.exe and the bot-sessions-hook",
		"Fork owner/bot-sessions":                                "Fork owner/bot-sessions",
		"Start a session for every ready issue with one command": "Start a session for every ready issue with one command",
	}
	for in, want := range tests {
		if got := codeSpans(in); got != want {
			t.Errorf("codeSpans(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRenderSection(t *testing.T) {
	issues := []issue{
		{Number: 92, Title: "Start a session for every ready issue", Labels: []string{"feat"}},
		{Number: 81, Title: "Close the Remote Control session on Windows", Labels: []string{"bug"}},
		{Number: 77, Title: "Record dependencies as blockers", Labels: []string{"question", "feat"}},
		{Number: 92, Title: "Start a session for every ready issue", Labels: []string{"feat"}},
		{Number: 60, Title: "An unlabeled issue"},
		{Number: 61, Title: "A wontfix issue", Labels: []string{"wontfix"}},
		{Number: 233, Title: "Run bot-sessions commands on Cobra", Labels: []string{"feat", "breaking"}},
	}
	assertGolden(t, "section", renderSection("v0.2.0", "https://github.com/o/r", issues))
}

func TestFeaturesOnly(t *testing.T) {
	issues := []issue{
		{Number: 1, Labels: []string{"feat"}},
		{Number: 2, Labels: []string{"bug"}},
		{Number: 3, Labels: []string{"feat", "breaking"}},
		{Number: 4, Labels: []string{"bug", "breaking"}},
	}
	var got []string
	for _, is := range featuresOnly(issues) {
		got = append(got, fmt.Sprintf("#%d %s", is.Number, groupOf(is)))
	}
	if want := []string{"#1 Features", "#3 Features"}; !reflect.DeepEqual(got, want) {
		t.Errorf("featuresOnly kept %q, want %q", got, want)
	}
}

const older = "# Changelog\n\n## v0.1.0\n\n### Features\n\n- First ([#1](https://github.com/o/r/issues/1)).\n"

func TestInsertSection(t *testing.T) {
	sec := renderSection("v0.2.0", "https://github.com/o/r", []issue{{Number: 2, Title: "Second", Labels: []string{"bug"}}})
	unreleased := "# Changelog\n\n## Unreleased\n\n### Fixes\n\n- Old title ([#2](https://github.com/o/r/issues/2)).\n\n## v0.1.0\n\n- First ([#1](https://github.com/o/r/issues/1)).\n"
	sameHeading := "# Changelog\n\n## v0.2.0\n\nstale\n\n## v0.1.0\n\n- First ([#1](https://github.com/o/r/issues/1)).\n"
	tests := []struct{ name, changelog string }{
		{"insert-missing", ""},
		{"insert-unreleased", unreleased},
		{"insert-same-heading", sameHeading},
		{"insert-above-older", older},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := insertSection(tt.changelog, sec)
			assertGolden(t, tt.name, got)
			if again := insertSection(got, sec); again != got {
				t.Errorf("a second insert changed the file:\n%s", again)
			}
		})
	}
}

func TestExtractNotes(t *testing.T) {
	got, err := extractNotes(older, "v0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	if want := "### Features\n\n- First ([#1](https://github.com/o/r/issues/1)).\n"; got != want {
		t.Errorf("extractNotes = %q, want %q", got, want)
	}
	if _, err := extractNotes(older, "v9.9.9"); err == nil || err.Error() != "CHANGELOG.md lacks a section for v9.9.9" {
		t.Errorf("missing tag: err = %v", err)
	}
}

func TestRunNotesMissingFile(t *testing.T) {
	t.Chdir(t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := run([]string{"notes", "v1.0.0"}, &stdout, &stderr); code != 1 || stderr.String() != "CHANGELOG.md lacks a section for v1.0.0\n" {
		t.Errorf("run = %d, stderr %q", code, stderr.String())
	}
	os.WriteFile("CHANGELOG.md", []byte(older), 0o644)
	stderr.Reset()
	if code := run([]string{"notes", "v0.1.0"}, &stdout, &stderr); code != 0 || stdout.String() == "" {
		t.Errorf("run = %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
}

func TestNextVersion(t *testing.T) {
	tests := []struct{ prev, tag, err string }{
		{"v0.1.0-alpha", "v0.2.0-alpha", ""},
		{"v0.2.0-alpha", "v0.2.0-beta", ""},
		{"v0.2.0-beta", "v0.2.0", ""},
		{"v0.2.0", "v0.2.1", ""},
		{"v0.9.3", "v1.0.0", ""},
		{"v0.2.0", "v0.3.0-alpha", ""},
		{"v0.2.0-beta", "v0.2.0-alpha", "v0.2.0-alpha comes before v0.2.0-beta"},
		{"v0.2.0-rc", "v0.2.0-beta", "v0.2.0-beta comes before v0.2.0-rc"},
		{"v0.2.0-alpha", "v0.4.0-alpha", "v0.4.0-alpha skips a version after v0.2.0-alpha"},
		{"v0.2.0", "v0.2.0", "v0.2.0 repeats the previous tag"},
		{"v0.2.0", "v0.2.0-alpha", "v0.2.0-alpha comes before v0.2.0"},
		{"v0.2.0", "v0.1.0", "v0.1.0 comes before v0.2.0"},
		{"v0.2.0", "v0.3.1", "v0.3.1 skips a version after v0.2.0"},
		{"v0.2.0", "release-1", "release-1 lacks the form v<major>.<minor>.<patch>[-alpha|-beta|-rc]"},
		{"v0.2.0", "v0.3.0-gamma", "v0.3.0-gamma lacks the form v<major>.<minor>.<patch>[-alpha|-beta|-rc]"},
		{"nightly", "v0.3.0", "nightly lacks the form v<major>.<minor>.<patch>[-alpha|-beta|-rc]"},
	}
	for _, tt := range tests {
		err := nextVersion(tt.prev, tt.tag)
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != tt.err {
			t.Errorf("nextVersion(%q, %q) = %q, want %q", tt.prev, tt.tag, got, tt.err)
		}
	}
}

func gitRepo(t *testing.T) func(args ...string) {
	t.Chdir(t.TempDir())
	gitRun := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitRun("init", "-q")
	return gitRun
}

func TestRunCutStops(t *testing.T) {
	gitRun := gitRepo(t)
	gitRun("commit", "-q", "--allow-empty", "-m", "feat: first (#1)")
	gitRun("tag", "v0.1.0")
	gitRun("commit", "-q", "--allow-empty", "-m", "chore: no pull request")

	old := fetchClosingIssues
	t.Cleanup(func() { fetchClosingIssues = old })
	fetchClosingIssues = func(prs []int) (string, []issue, error) {
		return "https://github.com/o/r", []issue{{Number: 9, Title: "Issue 9", Labels: []string{"feat"}}}, nil
	}
	cutRun := func(tag string) (int, string) {
		var stdout, stderr bytes.Buffer
		code := run([]string{"cut", tag}, &stdout, &stderr)
		return code, stderr.String()
	}
	for _, tt := range []struct{ tag, stderr string }{
		{"v0.2.0", "no pull requests merged since v0.1.0\n"},
		{"v0.3.0", "v0.3.0 skips a version after v0.1.0\n"},
	} {
		if code, stderr := cutRun(tt.tag); code != 1 || stderr != tt.stderr {
			t.Errorf("cut %s = %d, stderr %q, want 1, %q", tt.tag, code, stderr, tt.stderr)
		}
		if _, err := os.Stat("CHANGELOG.md"); !os.IsNotExist(err) {
			t.Fatalf("cut %s wrote CHANGELOG.md", tt.tag)
		}
	}
	gitRun("commit", "-q", "--allow-empty", "-m", "feat: second (#2)")
	if code, stderr := cutRun("v0.2.0"); code != 0 {
		t.Errorf("cut v0.2.0 = %d, stderr %q", code, stderr)
	}
}

func TestRunCut(t *testing.T) {
	gitRun := gitRepo(t)
	for _, s := range []string{"feat: first (#1)", "chore: no pull request", "fix: second (#2)"} {
		gitRun("commit", "-q", "--allow-empty", "-m", s)
	}
	gitRun("tag", "v0.1.0")
	gitRun("commit", "-q", "--allow-empty", "-m", "feat: third (#3)")
	gitRun("commit", "-q", "--allow-empty", "-m", "fix: fourth (#4)")

	var got [][]int
	old := fetchClosingIssues
	t.Cleanup(func() { fetchClosingIssues = old })
	fetchClosingIssues = func(prs []int) (string, []issue, error) {
		got = append(got, prs)
		var issues []issue
		for _, n := range prs {
			label := "feat"
			if n%2 == 0 {
				label = "bug"
			}
			issues = append(issues, issue{Number: n + 10, Title: fmt.Sprintf("Issue %d", n+10), Labels: []string{label}})
		}
		return "https://github.com/o/r", issues, nil
	}
	for _, args := range [][]string{{"cut", "v0.1.0", "v0.1.0"}, {"cut", "Unreleased"}} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 0 {
			t.Fatalf("run %v = %d, stderr %q", args, code, stderr.String())
		}
	}
	if want := [][]int{{2, 1}, {4, 3}}; !reflect.DeepEqual(got, want) {
		t.Errorf("pull requests = %v, want %v", got, want)
	}
	b, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	assertGolden(t, "cut", string(b))
}
