package claude

import (
	"encoding/json"
	"io"
)

// ToolUse is the input of a hook that runs before a tool or a skill's shell
// command.
type ToolUse struct {
	Event string
	Tool  string
	// Command is the shell command, and HasCommand reports whether the input
	// holds one.
	Command    string
	HasCommand bool
	Cwd        string
	// ToolInput is the tool's input as raw JSON.
	ToolInput string
	// TranscriptPath is the session's transcript file.
	TranscriptPath string
}

// FromSkill reports whether a skill's shell command started the hook. A
// skill's shell command can only run or be blocked.
func (u ToolUse) FromSkill() bool {
	return u.Event == "PreSkillShellCommand"
}

// BlockStatus is the exit status that blocks a skill's shell command.
const BlockStatus = 2

// ReadToolUse reads a tool hook's input. The command comes from the tool's
// input, or from the top-level command of a skill's shell command. On an
// error, the fields that decoded are kept.
func ReadToolUse(r io.Reader) (ToolUse, error) {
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
	u := ToolUse{Event: in.HookEventName, Tool: in.ToolName, Cwd: in.Cwd, ToolInput: string(in.ToolInput), TranscriptPath: in.Transcript}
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
// that the permission prompt shows.
func WriteDecision(w io.Writer, decision, reason string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"hookSpecificOutput": map[string]string{
			"hookEventName":            "PreToolUse",
			"permissionDecision":       decision,
			"permissionDecisionReason": reason,
		},
	})
}

// ReadStop reads the Stop hook's input and returns its working directory.
// Empty input yields "".
func ReadStop(r io.Reader) (cwd string, err error) {
	var input struct {
		Cwd string `json:"cwd"`
	}
	data, err := io.ReadAll(r)
	if err == nil && len(data) > 0 {
		err = json.Unmarshal(data, &input)
	}
	return input.Cwd, err
}

// TurnEvent is the input of a Stop or UserPromptSubmit hook.
type TurnEvent struct {
	Event string
	Cwd   string
	// LastMessage is the text of Claude Code's last message in the turn. A
	// Stop hook gets it.
	LastMessage string
}

// Stop reports whether a Stop hook sent the event.
func (e TurnEvent) Stop() bool {
	return e.Event == "Stop"
}

// Prompt reports whether a UserPromptSubmit hook sent the event.
func (e TurnEvent) Prompt() bool {
	return e.Event == "UserPromptSubmit"
}

// ReadTurnEvent reads a Stop or UserPromptSubmit hook's input.
func ReadTurnEvent(r io.Reader) (TurnEvent, error) {
	var in struct {
		HookEventName        string `json:"hook_event_name"`
		Cwd                  string `json:"cwd"`
		LastAssistantMessage string `json:"last_assistant_message"`
	}
	data, err := io.ReadAll(r)
	if err == nil {
		err = json.Unmarshal(data, &in)
	}
	return TurnEvent{Event: in.HookEventName, Cwd: in.Cwd, LastMessage: in.LastAssistantMessage}, err
}

// BlockStop writes the Stop hook's output that keeps the turn going, with
// the reason Claude Code reads.
func BlockStop(w io.Writer, reason string) {
	_ = json.NewEncoder(w).Encode(map[string]string{"decision": "block", "reason": reason})
}
