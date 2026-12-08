package main

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata/*.golden")

func assertGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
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

func TestRenderSection(t *testing.T) {
	issues := []issue{
		{Number: 92, Title: "Start a session for every ready issue", Labels: []string{"feat"}},
		{Number: 81, Title: "Close the Remote Control session on Windows", Labels: []string{"bug"}},
		{Number: 77, Title: "Record dependencies as blockers", Labels: []string{"question", "feat"}},
		{Number: 92, Title: "Start a session for every ready issue", Labels: []string{"feat"}},
		{Number: 60, Title: "An unlabeled issue"},
		{Number: 61, Title: "A wontfix issue", Labels: []string{"wontfix"}},
	}
	assertGolden(t, "section", renderSection("v0.2.0", "https://github.com/o/r", issues))
}

const older = "# Changelog\n\n## v0.1.0\n\n### Features\n\n- [#1](https://github.com/o/r/issues/1) First\n"

func TestInsertSection(t *testing.T) {
	sec := renderSection("v0.2.0", "https://github.com/o/r", []issue{{Number: 2, Title: "Second", Labels: []string{"bug"}}})
	unreleased := "# Changelog\n\n## Unreleased\n\n### Fixes\n\n- [#2](https://github.com/o/r/issues/2) Old title\n\n## v0.1.0\n\n- [#1](https://github.com/o/r/issues/1) First\n"
	sameHeading := "# Changelog\n\n## v0.2.0\n\nstale\n\n## v0.1.0\n\n- [#1](https://github.com/o/r/issues/1) First\n"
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
	if want := "### Features\n\n- [#1](https://github.com/o/r/issues/1) First\n"; got != want {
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
