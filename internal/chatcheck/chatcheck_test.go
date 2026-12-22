package chatcheck

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
)

var readTurn = claude.Claude{}.ReadTurn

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
func transcript(t *testing.T, text string) string {
	t.Helper()
	return write(t, say(text))
}

// summarized writes a transcript whose current turn holds a summary in place
// of the agent's text, then shows text, and returns its path.
func summarized(t *testing.T, text string) string {
	t.Helper()
	summary := map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "thinking", "thinking": "I'm drafting a GitHub issue.", "signature": "s"}}}}
	return write(t, summary, say(text))
}

// write writes a transcript whose current turn holds messages, and returns
// its path.
func write(t *testing.T, messages ...map[string]any) string {
	t.Helper()
	var lines []string
	for _, m := range append([]map[string]any{{"type": "user", "message": map[string]any{"role": "user", "content": "go"}}}, messages...) {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func say(text string) map[string]any {
	return map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}}
}

func setWait(t *testing.T, d time.Duration) {
	old := Wait
	Wait = d
	t.Cleanup(func() { Wait = old })
}

var drafts = []Draft{{
	Action: "bot-sessions issue",
	Repo:   "o/r",
	Titles: []Text{{Text: "Fix the approval hook", Known: true}},
	Bodies: []Text{{Text: "Body text.", Known: true}},
}}

const missingBoth = "Action: bot-sessions issue\nRepository: o/r\nMissing: title; body"

var plans = []Draft{{
	Action: "bot-sessions build",
	Repo:   "o/r",
	Plans:  []Plan{{Path: "/repo/plans/14.draft.md", Text: "# Plan for #14\r\n\r\n## 1. Do it\r\n"}},
}}

const missingPlan = "Action: bot-sessions build\nRepository: o/r\nMissing: plan in /repo/plans/14.draft.md"

func TestCheck(t *testing.T) {
	setWait(t, 0)
	tests := []struct {
		name, path string
		drafts     []Draft
		want       string
		deny       bool
	}{
		{"shown", transcript(t, "Title: Fix the approval hook\n\n```\nBody text.\n```"), drafts, "", false},
		{"body as prose", transcript(t, "Title: Fix the approval hook\n\nBody text."), drafts, UnshownWarning + "\n\nAction: bot-sessions issue\nRepository: o/r\nMissing: body", false},
		{"never shown", transcript(t, "Filing it."), drafts, UnshownWarning + "\n\n" + missingBoth, false},
		{"no drafts", "", nil, "", false},
		{"no transcript", "", drafts, NoChatWarning, false},
		{"missing transcript", filepath.Join(t.TempDir(), "missing.jsonl"), drafts, NoChatWarning, false},
		{"unread body", transcript(t, "Fix the approval hook"), []Draft{{Action: "a", Repo: "o/r", Titles: drafts[0].Titles, Bodies: []Text{{}}}}, DenyUnknown + " " + DenyUnread + "\n\nAction: a\nRepository: o/r\nMissing: body, which bot-sessions can't read", true},
		{"unknown source", transcript(t, "Submitting."), []Draft{{Action: "a", Repo: "o/r", Titles: []Text{{Source: "comes from x"}}}}, DenyUnknown + "\n\nAction: a\nRepository: o/r\nMissing: title, which comes from x", true},
		{"plan never shown", transcript(t, "Approving it."), plans, DenyUnshownPlan + "\n\n" + missingPlan, true},
		{"plan shown", transcript(t, "# Plan for #14\n\n## 1. Do it\n\nDone."), plans, "", false},
		{"plan shown with CRLF", transcript(t, "Plan:\r\n\r\n# Plan for #14\r\n\r\n## 1. Do it\r\n"), plans, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, deny := Check(tt.path, tt.drafts, false, nil, "", readTurn); got != tt.want || deny != tt.deny {
				t.Errorf("Check = %q, %v, want %q, %v", got, deny, tt.want, tt.deny)
			}
		})
	}
}

func TestCheckDeniesUnshown(t *testing.T) {
	setWait(t, 0)
	const command = "bot-sessions issue -t T -F b.md"
	denied := func(command string) string {
		path := transcript(t, "Filing it.")
		var lines []string
		for _, m := range []map[string]any{
			{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": "t1", "name": "Bash", "input": map[string]string{"command": command}}}}},
			{"type": "user", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "t1", "is_error": true, "content": "PreToolUse:Bash hook error: " + DenyUnshown + "\n\n" + missingBoth}}}},
		} {
			b, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			lines = append(lines, string(b))
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
			t.Fatal(err)
		}
		return path
	}
	tests := []struct {
		name, path string
		deny       bool
		want       string
		denied     bool
	}{
		{"first run", transcript(t, "Filing it."), true, DenyUnshown + "\n\n" + missingBoth, true},
		{"rerun after the denial", denied(command), true, DenyUnshown + "\n\n" + missingBoth, true},
		{"warn", transcript(t, "Filing it."), false, UnshownWarning + "\n\n" + missingBoth, false},
		{"shown", transcript(t, "Title: Fix the approval hook\n\n```\nBody text.\n```"), true, "", false},
		{"summary", summarized(t, "Filing it."), true, DenySummary + "\n\n" + missingBoth, true},
		{"summary and shown", summarized(t, "Title: Fix the approval hook\n\n```\nBody text.\n```"), true, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, deny := Check(tt.path, drafts, tt.deny, nil, "", readTurn); got != tt.want || deny != tt.denied {
				t.Errorf("Check = %q, %v, want %q, %v", got, deny, tt.want, tt.denied)
			}
		})
	}
}

func TestCheckDeniesUnshownPlanAndBody(t *testing.T) {
	setWait(t, 0)
	both := []Draft{drafts[0], plans[0]}
	want := DenyUnshownPlan + " " + DenyUnshown + "\n\n" + missingBoth + "\n\n" + missingPlan
	if got, deny := Check(transcript(t, "Filing it."), both, true, nil, "", readTurn); got != want || !deny {
		t.Errorf("Check = %q, %v, want %q, true", got, deny, want)
	}
	summary := DenyUnshownPlan + " " + DenySummary + "\n\n" + missingBoth + "\n\n" + missingPlan
	if got, deny := Check(summarized(t, "Filing it."), both, true, nil, "", readTurn); got != summary || !deny {
		t.Errorf("Check with a summary = %q, %v, want %q, true", got, deny, summary)
	}
	shown := "Title: Fix the approval hook\n\n```\nBody text.\n```\n\n# Plan for #14\n\n## 1. Do it"
	if got, deny := Check(transcript(t, shown), both, true, nil, "", readTurn); got != "" || deny {
		t.Errorf("Check = %q, %v, want none", got, deny)
	}
}

func TestCheckWaitsForLateText(t *testing.T) {
	t.Run("late text", func(t *testing.T) {
		setWait(t, 5*time.Second)
		path := transcript(t, "Filing it.")
		late, err := json.Marshal(say("Title: Fix the approval hook\n\n```\nBody text.\n```"))
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			time.Sleep(200 * time.Millisecond)
			f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err == nil {
				_, err = f.Write(append(late, '\n'))
				f.Close()
			}
			done <- err
		}()
		got, deny := Check(path, drafts, false, nil, "", readTurn)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if got != "" || deny {
			t.Errorf("Check = %q, %v, want none", got, deny)
		}
	})
	t.Run("never shown", func(t *testing.T) {
		setWait(t, 300*time.Millisecond)
		if got, _ := Check(transcript(t, "Filing it."), drafts, false, nil, "", readTurn); got != UnshownWarning+"\n\n"+missingBoth {
			t.Errorf("Check = %q, want %q", got, UnshownWarning+"\n\n"+missingBoth)
		}
	})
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

func TestCheckShown(t *testing.T) {
	setWait(t, 0)
	hash := DraftHash(drafts[0])
	shownHash := func(h string) func(Draft) bool {
		return func(d Draft) bool { return DraftHash(d) == h }
	}
	if got, deny := Check(transcript(t, "Filing it."), drafts, true, shownHash(hash), "", readTurn); got != "" || deny {
		t.Errorf("Check with the draft shown = %q, %v, want none", got, deny)
	}
	changed := drafts[0]
	changed.Bodies = []Text{{Text: "Other body.", Known: true}}
	const next = "bot-sessions show issue --title T --body-file b.md"
	want := DenyUnshown + "\n\n" + missingBoth + "\nNext: " + next
	if got, deny := Check(transcript(t, "Filing it."), drafts, true, shownHash(DraftHash(changed)), next, readTurn); got != want || !deny {
		t.Errorf("Check with another draft shown = %q, %v, want %q, true", got, deny, want)
	}
	if got, _ := Check(transcript(t, "Filing it."), drafts, false, nil, next, readTurn); got != UnshownWarning+"\n\n"+missingBoth {
		t.Errorf("Check that warns = %q, want the warning without a Next line", got)
	}
	unread := Draft{Action: "a", Repo: "o/r", Titles: drafts[0].Titles, Bodies: []Text{{}}}
	want = DenyUnknown + " " + DenyUnread + "\n\nAction: a\nRepository: o/r\nMissing: body, which bot-sessions can't read"
	if got, deny := Check(transcript(t, "Fix the approval hook"), []Draft{unread}, true, shownHash(DraftHash(unread)), next, readTurn); got != want || !deny {
		t.Errorf("Check with an unread body shown = %q, %v, want %q, true", got, deny, want)
	}
	if got, _ := Check(transcript(t, "Filing it."), []Draft{drafts[0], unread}, true, nil, next, readTurn); strings.Contains(got, "Next:") {
		t.Errorf("Check with an unread draft = %q, want it without a Next line", got)
	}
	both := []Draft{drafts[0], plans[0]}
	if got, deny := Check(transcript(t, "Filing it."), both, true, shownHash(hash), "", readTurn); got != DenyUnshownPlan+"\n\n"+missingPlan || !deny {
		t.Errorf("Check with a plan = %q, %v, want %q, true", got, deny, DenyUnshownPlan+"\n\n"+missingPlan)
	}
	if got, deny := Check(transcript(t, "Approving it."), plans, false, shownHash(DraftHash(plans[0])), "", readTurn); got != "" || deny {
		t.Errorf("Check with the plan shown = %q, %v, want none", got, deny)
	}
	const planNext = "bot-sessions show build 14"
	if got, deny := Check(transcript(t, "Approving it."), plans, false, nil, planNext, readTurn); got != DenyUnshownPlan+"\n\n"+missingPlan+"\nNext: "+planNext || !deny {
		t.Errorf("Check with an unshown plan = %q, %v, want the denial with a Next line", got, deny)
	}
	changedPlan := plans[0]
	changedPlan.Plans = []Plan{{Path: "/repo/plans/14.draft.md", Text: "# Plan for #14\n\n## 1. Do it again\n"}}
	if got, deny := Check(transcript(t, "Approving it."), []Draft{changedPlan}, false, shownHash(DraftHash(plans[0])), "", readTurn); !strings.HasPrefix(got, DenyUnshownPlan) || !deny {
		t.Errorf("Check with a changed plan = %q, %v, want the unshown plan denial", got, deny)
	}
}
