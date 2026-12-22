package claude

import (
	"encoding/json"
	"io"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
)

// BlockStatus is the exit status that blocks a skill's shell command.
const BlockStatus = 2

// ReadToolUse reads a tool hook's input. The command comes from the tool's
// input, or from the top-level command of a skill's shell command. On an
// error, the fields that decoded are kept.
func (Claude) ReadToolUse(r io.Reader) (agent.ToolUse, error) {
	var in struct {
		HookEventName string          `json:"hook_event_name"`
		ToolName      string          `json:"tool_name"`
		ToolInput     json.RawMessage `json:"tool_input"`
		Command       string          `json:"command"`
		Cwd           string          `json:"cwd"`
		Transcript    string          `json:"transcript_path"`
	}
	data, err := io.ReadAll(r)
	if err == nil {
		err = json.Unmarshal(data, &in)
	}
	u := agent.ToolUse{Event: in.HookEventName, Tool: in.ToolName, Cwd: in.Cwd, ToolInput: string(in.ToolInput), TranscriptPath: in.Transcript, Skill: in.HookEventName == "PreSkillShellCommand"}
	var ti struct {
		Command *string `json:"command"`
	}
	if len(in.ToolInput) > 0 && json.Unmarshal(in.ToolInput, &ti) == nil && ti.Command != nil {
		u.Command, u.HasCommand = *ti.Command, true
	} else if in.Command != "" {
		u.Command, u.HasCommand = in.Command, true
	}
	return u, err
}

// WriteDecision writes a tool hook's decision, ask or deny, with the reason
// that the permission prompt shows. A skill's shell command can't ask, so
// it gets BlockStatus and no output instead.
func (Claude) WriteDecision(w io.Writer, u agent.ToolUse, d agent.Decision) int {
	if u.FromSkill() {
		return BlockStatus
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"hookSpecificOutput": map[string]string{
			"hookEventName":            "PreToolUse",
			"permissionDecision":       d.Kind,
			"permissionDecisionReason": d.Text,
		},
	})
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
