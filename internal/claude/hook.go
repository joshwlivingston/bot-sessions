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
}

// FromSkill reports whether a skill's shell command started the hook. Such a
// command can only run or be blocked.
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
	}
	data, err := io.ReadAll(r)
	if err == nil {
		err = json.Unmarshal(data, &in)
	}
	u := ToolUse{Event: in.HookEventName, Tool: in.ToolName, Cwd: in.Cwd, ToolInput: string(in.ToolInput)}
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
	json.NewEncoder(w).Encode(map[string]any{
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

// BlockStop writes the Stop hook's output that keeps the turn going, with
// the reason Claude Code reads.
func BlockStop(w io.Writer, reason string) {
	json.NewEncoder(w).Encode(map[string]string{"decision": "block", "reason": reason})
}
