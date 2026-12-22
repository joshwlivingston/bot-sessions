package claude

import (
	"encoding/json"
	"io"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
)

// ReadToolUse reads a tool hook's input. On an error, the fields that
// decoded are kept.
func (Claude) ReadToolUse(r io.Reader) (agent.ToolUse, error) {
	var in struct {
		HookEventName string          `json:"hook_event_name"`
		ToolName      string          `json:"tool_name"`
		ToolInput     json.RawMessage `json:"tool_input"`
		Cwd           string          `json:"cwd"`
		Transcript    string          `json:"transcript_path"`
	}
	data, err := io.ReadAll(r)
	if err == nil {
		err = json.Unmarshal(data, &in)
	}
	return agent.ToolUse{Event: in.HookEventName, Tool: in.ToolName, Cwd: in.Cwd, ToolInput: string(in.ToolInput), TranscriptPath: in.Transcript}, err
}

// WriteDecision writes a tool hook's decision, with the reason that the
// permission prompt shows, and the input that replaces the tool's input.
func (Claude) WriteDecision(w io.Writer, _ agent.ToolUse, d agent.Decision) int {
	out := map[string]any{"hookEventName": "PreToolUse", "permissionDecision": d.Kind}
	if d.Text != "" {
		out["permissionDecisionReason"] = d.Text
	}
	if d.Input != nil {
		out["updatedInput"] = d.Input
	}
	output := map[string]any{"hookSpecificOutput": out}
	if d.Message != "" {
		output["systemMessage"] = d.Message
	}
	_ = json.NewEncoder(w).Encode(output)
	return 0
}

// ReadStop reads the Stop hook's input and returns its working directory.
// Empty input yields "".
func (Claude) ReadStop(r io.Reader) (cwd string, err error) {
	var input struct {
		Cwd string `json:"cwd"`
	}
	data, err := io.ReadAll(r)
	if err == nil && len(data) > 0 {
		err = json.Unmarshal(data, &input)
	}
	return input.Cwd, err
}

// ReadTurnEvent reads a Stop or UserPromptSubmit hook's input.
func (Claude) ReadTurnEvent(r io.Reader) (agent.TurnEvent, error) {
	var in struct {
		HookEventName        string `json:"hook_event_name"`
		Cwd                  string `json:"cwd"`
		LastAssistantMessage string `json:"last_assistant_message"`
	}
	data, err := io.ReadAll(r)
	if err == nil {
		err = json.Unmarshal(data, &in)
	}
	return agent.TurnEvent{
		Event:       in.HookEventName,
		Cwd:         in.Cwd,
		LastMessage: in.LastAssistantMessage,
		Ends:        in.HookEventName == "Stop",
		Prompted:    in.HookEventName == "UserPromptSubmit",
	}, err
}
