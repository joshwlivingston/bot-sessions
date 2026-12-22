package chatcheck

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
)

var readTurn = claude.Claude{}.ReadTurn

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
			if got, deny := Check(tt.path, tt.drafts, false, readTurn); got != tt.want || deny != tt.deny {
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
			if got, deny := Check(tt.path, drafts, tt.deny, readTurn); got != tt.want || deny != tt.denied {
				t.Errorf("Check = %q, %v, want %q, %v", got, deny, tt.want, tt.denied)
			}
		})
	}
}

func TestCheckDeniesUnshownPlanAndBody(t *testing.T) {
	setWait(t, 0)
	both := []Draft{drafts[0], plans[0]}
	want := DenyUnshownPlan + " " + DenyUnshown + "\n\n" + missingBoth + "\n\n" + missingPlan
	if got, deny := Check(transcript(t, "Filing it."), both, true, readTurn); got != want || !deny {
		t.Errorf("Check = %q, %v, want %q, true", got, deny, want)
	}
	summary := DenyUnshownPlan + " " + DenySummary + "\n\n" + missingBoth + "\n\n" + missingPlan
	if got, deny := Check(summarized(t, "Filing it."), both, true, readTurn); got != summary || !deny {
		t.Errorf("Check with a summary = %q, %v, want %q, true", got, deny, summary)
	}
	shown := "Title: Fix the approval hook\n\n```\nBody text.\n```\n\n# Plan for #14\n\n## 1. Do it"
	if got, deny := Check(transcript(t, shown), both, true, readTurn); got != "" || deny {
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
		got, deny := Check(path, drafts, false, readTurn)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if got != "" || deny {
			t.Errorf("Check = %q, %v, want none", got, deny)
		}
	})
	t.Run("never shown", func(t *testing.T) {
		setWait(t, 300*time.Millisecond)
		if got, _ := Check(transcript(t, "Filing it."), drafts, false, readTurn); got != UnshownWarning+"\n\n"+missingBoth {
			t.Errorf("Check = %q, want %q", got, UnshownWarning+"\n\n"+missingBoth)
		}
	})
}
