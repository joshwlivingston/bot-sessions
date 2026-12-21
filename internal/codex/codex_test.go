package codex

import (
	"errors"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

func TestReadTurnEvent(t *testing.T) {
	t.Setenv(runner.WorktreeEnv, "")
	if _, err := (Codex{}).ReadTurnEvent(strings.NewReader(`{"hook_event_name":"Stop"}`)); !errors.Is(err, agent.ErrNoWorktree) || err.Error() != "missing BOT_SESSIONS_WORKTREE" {
		t.Errorf("ReadTurnEvent without the worktree variable returned error %v, want %q", err, "missing BOT_SESSIONS_WORKTREE")
	}
	t.Setenv(runner.WorktreeEnv, "/w")
	got, err := (Codex{}).ReadTurnEvent(strings.NewReader(`{"hook_event_name":"Stop","last_assistant_message":"Done."}`))
	if want := (agent.TurnEvent{Event: "Stop", Cwd: "/w", LastMessage: "Done.", Ends: true}); err != nil || got != want {
		t.Errorf("ReadTurnEvent = %+v, %v, want %+v", got, err, want)
	}
	if got, err := (Codex{}).ReadTurnEvent(strings.NewReader(`{"hook_event_name":"UserPromptSubmit"}`)); err != nil || !got.Prompt() || got.Stop() {
		t.Errorf("ReadTurnEvent for a prompt = %+v, %v, want a prompt event", got, err)
	}
}

func TestWriteDecision(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	(Codex{}).WriteDecision(&b, agent.ToolUse{}, agent.Decision{Kind: agent.Allow, Text: "run it"})
	if want := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow","updatedInput":{"command":"run it"}}}` + "\n"; b.String() != want {
		t.Errorf("WriteDecision for allow wrote %q, want %q", b.String(), want)
	}
	b.Reset()
	(Codex{}).WriteDecision(&b, agent.ToolUse{}, agent.Decision{Kind: agent.Deny, Text: "no"})
	if want := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"no"}}` + "\n"; b.String() != want {
		t.Errorf("WriteDecision for deny wrote %q, want %q", b.String(), want)
	}
}

func TestReadToolUse(t *testing.T) {
	t.Parallel()
	input := `{"session":"s","turn":"t","event":"PreToolUse","id":"1","command":"gh pr list","cwd":"/r"}`
	got, err := (Codex{}).ReadToolUse(strings.NewReader(input))
	if want := (agent.ToolUse{Event: "PreToolUse", Command: "gh pr list", HasCommand: true, Cwd: "/r", ToolInput: input}); err != nil || got != want {
		t.Errorf("ReadToolUse = %+v, %v, want %+v", got, err, want)
	}
	if got, err := (Codex{}).ReadToolUse(strings.NewReader(`{"event":"PreToolUse"`)); err == nil || got.HasCommand {
		t.Errorf("ReadToolUse with broken JSON = %+v, %v, want an error and no command", got, err)
	}
}
