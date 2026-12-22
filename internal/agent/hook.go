package agent

import (
	"encoding/json"
	"errors"
	"io"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

// ToolUse is the input of a hook that runs before a tool.
type ToolUse struct {
	Event string
	Tool  string
	Cwd   string
	// ToolInput is the tool's input as raw JSON.
	ToolInput string
	// TranscriptPath is the session's transcript file.
	TranscriptPath string
}

// Decision kinds.
const (
	Allow = "allow"
	Ask   = "ask"
	Deny  = "deny"
)

// Decision is a tool hook's answer: allow, ask or deny, with its text. The
// permission prompt shows the text of ask and deny. Input, when it is set,
// replaces the tool's input. Message, when it is set, is text that the
// agent's UI shows to the maintainer in the chat.
type Decision struct {
	Kind, Text string
	Input      any
	Message    string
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
	// Summaries holds the text of each thinking part that has text. Claude
	// Code saves the agent's thinking with empty text, so a thinking part
	// with text is a summary that took the place of the agent's text.
	Summaries []string
}
