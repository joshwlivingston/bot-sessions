package chatcheck

import (
	"flag"
	"os"
	"path/filepath"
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

// transcript writes a transcript whose current turn shows text, and returns
// its path.
var drafts = []Draft{{
	Action: "bot-sessions issue",
	Repo:   "o/r",
	Titles: []Text{{Text: "Fix the approval hook", Known: true}},
	Bodies: []Text{{Text: "Body text.", Known: true}},
}}

var plans = []Draft{{
	Action: "bot-sessions build",
	Repo:   "o/r",
	Plans:  []Plan{{Path: "/repo/plans/14.draft.md", Text: "# Plan for #14\r\n\r\n## 1. Do it\r\n"}},
}}

func TestUnshown(t *testing.T) {
	t.Parallel()
	shownHash := func(d Draft) func(Draft) bool {
		return func(o Draft) bool { return DraftHash(o) == DraftHash(d) }
	}
	const next = "bot-sessions show issue --title T --body-file b.md"
	if got := Unshown(drafts, shownHash(drafts[0]), next); got != "" {
		t.Errorf("Unshown with the draft shown = %q, want none", got)
	}
	if got := Unshown(plans, shownHash(plans[0]), next); got != "" {
		t.Errorf("Unshown with the plan shown = %q, want none", got)
	}
	changed := drafts[0]
	changed.Bodies = []Text{{Text: "Other body.", Known: true}}
	want := DenyUnshown + "\n\nAction: bot-sessions issue\nRepository: o/r\nNext: " + next
	if got := Unshown(drafts, shownHash(changed), next); got != want {
		t.Errorf("Unshown with another body shown = %q, want %q", got, want)
	}
	changedPlan := plans[0]
	changedPlan.Plans = []Plan{{Path: "/repo/plans/14.draft.md", Text: "# Plan for #14\n\n## 1. Do it again\n"}}
	want = DenyUnshown + "\n\nAction: bot-sessions build\nRepository: o/r\nNext: bot-sessions show build 14"
	if got := Unshown([]Draft{changedPlan}, shownHash(plans[0]), "bot-sessions show build 14"); got != want {
		t.Errorf("Unshown with another plan shown = %q, want %q", got, want)
	}
	if got := Unshown([]Draft{{Action: "bot-sessions merge", Repo: "o/r"}}, shownHash(drafts[0]), next); got != "" {
		t.Errorf("Unshown with a draft that lacks text = %q, want none", got)
	}
}

func TestMarkdown(t *testing.T) {
	t.Parallel()
	issue := Draft{
		Action:  "bot-sessions issue",
		Repo:    "o/r",
		Details: []string{"Labels: feat", "Blocked by: #12", "Parent: #10"},
		Titles:  []Text{{Text: "Fix the approval hook", Known: true}},
		Bodies:  []Text{{Text: "Body text.\r\n", Known: true}},
	}
	assertGolden(t, "markdown-issue", Markdown(issue))
	submit := Draft{
		Action:  "bot-sessions submit",
		Repo:    "o/r (from the origin remote)",
		Details: []string{"Issue: #709", "Base: main"},
		Titles:  []Text{{Text: "feat: show a draft", Known: true}},
		Bodies:  []Text{{Text: "The draft shows in chat.\n\n```\nbot-sessions show submit 709\n```\n\nCloses #709\n", Known: true}},
	}
	assertGolden(t, "markdown-submit", Markdown(submit))
	assertGolden(t, "markdown-plan", Markdown(plans[0]))
}
