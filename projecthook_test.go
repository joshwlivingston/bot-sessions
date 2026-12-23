package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestProjectHookBlocksUnreadableInput(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	e.stdin = strings.NewReader(`{"hook_event_name":"UserPromptSubmit"}`)
	var stdout, stderr bytes.Buffer
	code := e.run([]string{"project-hook", "--root", "/repos/app"}, &stdout, &stderr)
	want := `{"decision":"block","reason":"bot-sessions couldn't put this conversation in the Codex project of /repos/app: the hook input lacks a session_id. Send the prompt again to retry."}` + "\n"
	if code != 0 || stdout.String() != want || stderr.Len() != 0 {
		t.Errorf("exit code %d, stdout %q, stderr %q, want 0 and %q", code, stdout.String(), stderr.String(), want)
	}
}
