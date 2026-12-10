package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func runGuardCommand(t *testing.T, command string) (int, string) {
	t.Helper()
	input, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]string{"command": command},
		"cwd":             t.TempDir(),
	})
	old := stdin
	t.Cleanup(func() { stdin = old })
	stdin = bytes.NewReader(input)
	var stdout, stderr bytes.Buffer
	code := run([]string{"guard"}, &stdout, &stderr)
	return code, stdout.String()
}

func TestGuardCommand(t *testing.T) {
	code, out := runGuardCommand(t, "gh issue close 1 --repo o/r")
	if code != 0 || !strings.Contains(out, `"permissionDecision":"ask"`) || !strings.Contains(out, `"hookEventName":"PreToolUse"`) {
		t.Errorf("close: code %d, stdout %q, want a PreToolUse ask", code, out)
	}
	code, out = runGuardCommand(t, "gh issue list")
	if code != 0 || out != "" {
		t.Errorf("list: code %d, stdout %q, want exit 0 and nothing", code, out)
	}
}
