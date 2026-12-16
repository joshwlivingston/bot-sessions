package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runApprovalCommand(t *testing.T, e *env, command string) (int, string) {
	t.Helper()
	return runApprovalCommandWith(t, e, command, "")
}

// runApprovalCommandWith runs bot-sessions approval with the transcript whose
// current turn shows chat.
func runApprovalCommandWith(t *testing.T, e *env, command, chat string) (int, string) {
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
	code := e.run([]string{"approval"}, &stdout, &stderr)
	return code, stdout.String()
}

// hookDecision returns the permission decision and its reason from the approval hook's
// stdout.
func hookDecision(t *testing.T, stdout string) (decision, reason string) {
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

func TestApprovalCommand(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	code, out := runApprovalCommand(t, e, "bot-sessions merge 3")
	if code != 0 || !strings.Contains(out, `"permissionDecision":"ask"`) || !strings.Contains(out, `"hookEventName":"PreToolUse"`) {
		t.Errorf("merge: code %d, stdout %q, want a PreToolUse ask", code, out)
	}
	// Tests run outside a draft session, where the approval hook denies filing an issue.
	code, out = runApprovalCommand(t, e, "bot-sessions issue create --repo o/r --title T --body-file b.md")
	if decision, reason := hookDecision(t, out); code != 0 || decision != "deny" || !strings.Contains(reason, "bot-sessions draft") {
		t.Errorf("issue create: code %d, stdout %q, want a deny that names bot-sessions draft", code, out)
	}
	for _, command := range []string{"gh issue list", "gh issue close 1 --repo o/r", "git push origin feat/x"} {
		code, out = runApprovalCommand(t, e, command)
		if code != 0 || out != "" {
			t.Errorf("%s: code %d, stdout %q, want exit 0 and nothing", command, code, out)
		}
	}
}
