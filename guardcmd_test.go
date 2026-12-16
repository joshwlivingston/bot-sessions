package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runGuardCommand(t *testing.T, e *env, command string) (int, string) {
	t.Helper()
	return runGuardCommandWith(t, e, command, "")
}

// runGuardCommandWith runs bot-sessions guard with the transcript whose
// current turn shows chat.
func runGuardCommandWith(t *testing.T, e *env, command, chat string) (int, string) {
	t.Helper()
	transcript := filepath.Join(t.TempDir(), "session.jsonl")
	text, _ := json.Marshal(chat)
	lines := `{"type":"user","message":{"content":"go"}}` + "\n" +
		`{"type":"assistant","message":{"content":[{"type":"text","text":` + string(text) + `}]}}` + "\n"
	if err := os.WriteFile(transcript, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	input, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]string{"command": command},
		"cwd":             t.TempDir(),
		"transcript_path": transcript,
	})
	e.stdin = bytes.NewReader(input)
	var stdout, stderr bytes.Buffer
	code := e.run([]string{"guard"}, &stdout, &stderr)
	return code, stdout.String()
}

// guardDecision returns the permission decision and its reason from guard's
// stdout.
func guardDecision(t *testing.T, stdout string) (decision, reason string) {
	t.Helper()
	var out struct {
		HookSpecificOutput struct {
			PermissionDecision       string `json:"permissionDecision"`
			PermissionDecisionReason string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("stdout %q: %v", stdout, err)
	}
	return out.HookSpecificOutput.PermissionDecision, out.HookSpecificOutput.PermissionDecisionReason
}

func TestGuardCommand(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	code, out := runGuardCommand(t, e, "gh issue close 1 --repo o/r")
	if code != 0 || !strings.Contains(out, `"permissionDecision":"ask"`) || !strings.Contains(out, `"hookEventName":"PreToolUse"`) {
		t.Errorf("close: code %d, stdout %q, want a PreToolUse ask", code, out)
	}
	// guard.unshownWarning is unexported, so the root package repeats it.
	const warning = "Warning: the chat in this turn lacks this write's exact title or body."
	const comment = "gh issue comment 1 --repo o/r --body hi"
	code, out = runGuardCommandWith(t, e, comment, "I'll comment now.")
	if decision, reason := guardDecision(t, out); code != 0 || decision != "ask" || !strings.HasPrefix(reason, warning) {
		t.Errorf("comment without a draft: code %d, stdout %q, want an ask that starts with the unshown-draft warning", code, out)
	}
	code, out = runGuardCommandWith(t, e, comment, "Repository: o/r\n\n```\nhi\n```")
	if decision, reason := guardDecision(t, out); code != 0 || decision != "ask" || strings.Contains(reason, warning) {
		t.Errorf("comment with a draft: code %d, stdout %q, want an ask without the unshown-draft warning", code, out)
	}
	code, out = runGuardCommand(t, e, "gh issue list")
	if code != 0 || out != "" {
		t.Errorf("list: code %d, stdout %q, want exit 0 and nothing", code, out)
	}
}
