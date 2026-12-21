package agent

import (
	"encoding/json"
	"errors"
	"io"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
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
	// Skill reports whether a skill's shell command started the hook. A
	// skill's shell command can only run or be blocked.
	Skill bool
}

// FromSkill reports whether a skill's shell command started the hook.
func (u ToolUse) FromSkill() bool {
	return u.Skill
}

// Decision kinds.
const (
	Allow = "allow"
	Ask   = "ask"
	Deny  = "deny"
)

// Decision is a tool hook's answer: allow, ask or deny, with its text. The
// permission prompt shows the text of ask and deny. The text of allow is
// the command that runs.
type Decision struct {
	Kind, Text string
}

// TurnEvent is the input of a hook that runs when a turn ends or when the
// maintainer sends a message.
type TurnEvent struct {
	Event string
	Cwd   string
	// SessionID is the agent's id for the session, such as a Codex thread's
	// id.
	SessionID string
	// LastMessage is the text of the agent's last message in the turn. The
	// hook at the end of a turn gets it.
	LastMessage string
	// Ends reports whether the turn ended, and Prompted whether the
	// maintainer sent a message.
	Ends, Prompted bool
}

// Stop reports whether the event ends a turn.
func (e TurnEvent) Stop() bool {
	return e.Ends
}

// Prompt reports whether the maintainer sent a message.
func (e TurnEvent) Prompt() bool {
	return e.Prompted
}

// ErrNoWorktree is the error of a hook that runs outside a session's
// worktree, where the agent's hook input lacks the folder.
var ErrNoWorktree = errors.New("missing " + runner.WorktreeEnv)

// BlockStop writes the output of the hook at the end of a turn that keeps
// the turn going, with the reason that the agent reads.
func BlockStop(w io.Writer, reason string) {
	_ = json.NewEncoder(w).Encode(map[string]string{"decision": "block", "reason": reason})
}

// Prompt is a session's first prompt and the folder the session worked in.
type Prompt struct {
	Text string
	Cwd  string
}

// Turn is what a transcript records after the last prompt.
type Turn struct {
	// Texts holds the text of each of the agent's messages. Chat renders
	// each message on its own, so a code block can't span two of them.
	// Thinking parts and tool inputs are left out.
	Texts []string
	// Results holds the command of each tool use whose input has one, such
	// as Bash or PowerShell, and its result, in order. A tool use that lacks
	// a result yet stays out.
	Results []ToolResult
}

// ToolResult is the command in a tool use's input, and the text of its
// result.
type ToolResult struct {
	Command, Text string
}
