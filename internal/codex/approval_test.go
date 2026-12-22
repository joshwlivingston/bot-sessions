package codex

import (
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
)

func TestApprovalHooks(t *testing.T) {
	t.Parallel()
	hooks := approvalHooks("server")
	want := `{type="mcp_tool",server="server",tool="check",input={input="${tool_input}",transcript="${transcript_path}"},onFailure="block"}`
	if len(hooks) != 1 || hooks[0].Event != "PreToolUse" || hooks[0].Matcher != `\Amcp__server__run\z` || hooks[0].Tool != "check" || hooks[0].Definition != want {
		t.Errorf("hooks = %+v, want one PreToolUse hook on the run tool with %s", hooks, want)
	}
}

func TestReadCheckCall(t *testing.T) {
	t.Parallel()
	u, err := Codex{}.ReadToolUse(strings.NewReader(`{"input":{"dir":"/x","command":"bot-sessions merge 4"},"transcript":"/t.jsonl"}`))
	if err != nil || u.ToolInput != `{"dir":"/x","command":"bot-sessions merge 4"}` || u.TranscriptPath != "/t.jsonl" {
		t.Errorf("tool use = %+v, %v", u, err)
	}
	var b strings.Builder
	Codex{}.WriteDecision(&b, u, agent.Decision{Kind: agent.Deny, Text: "no"})
	if got, want := b.String(), `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"no"}}`+"\n"; got != want {
		t.Errorf("decision = %s, want %s", got, want)
	}
}
