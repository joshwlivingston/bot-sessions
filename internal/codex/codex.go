package codex

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/version"
)

// Version runs codex --version and reads its output.
func (Codex) Version() (version.Info, error) {
	out, err := exec.Command(Program, "--version").Output()
	return version.Parse(string(out)), err
}

const Program = "codex"

// ReadTurnEvent reads the input of a Stop or UserPromptSubmit hook. Codex
// runs the hook in the session's worktree, whose folder the session's
// variable holds.
func (Codex) ReadTurnEvent(r io.Reader) (agent.TurnEvent, error) {
	cwd := os.Getenv(runner.WorktreeEnv)
	if cwd == "" {
		return agent.TurnEvent{}, agent.ErrNoWorktree
	}
	var in struct {
		Event     string `json:"hook_event_name"`
		Last      string `json:"last_assistant_message"`
		SessionID string `json:"session_id"`
	}
	err := json.NewDecoder(r).Decode(&in)
	return agent.TurnEvent{Event: in.Event, Cwd: cwd, SessionID: in.SessionID, LastMessage: in.Last, Ends: in.Event == "Stop", Prompted: in.Event == "UserPromptSubmit"}, err
}

// ReadStop returns the session's worktree, because Codex runs the hook
// there.
func (c Codex) ReadStop(r io.Reader) (string, error) {
	ev, err := c.ReadTurnEvent(r)
	return ev.Cwd, err
}

// ReadToolUse reads the approval server's call, which Codex's hook before
// a shell command sends.
func (Codex) ReadToolUse(r io.Reader) (agent.ToolUse, error) {
	data, err := io.ReadAll(r)
	var c broker.Call
	if err == nil {
		err = json.Unmarshal(data, &c)
	}
	return agent.ToolUse{Event: c.Event, Command: c.Command, HasCommand: c.Command != "", Cwd: c.Cwd, ToolInput: string(data)}, err
}

// WriteDecision writes the approval server's reply. An allowed command
// runs as d's text in place of the original command.
func (Codex) WriteDecision(w io.Writer, _ agent.ToolUse, d agent.Decision) int {
	out := map[string]any{"hookEventName": "PreToolUse", "permissionDecision": d.Kind}
	if d.Kind == agent.Allow {
		out["updatedInput"] = map[string]string{"command": d.Text}
	} else {
		out["permissionDecisionReason"] = d.Text
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"hookSpecificOutput": out})
	return 0
}

// ReadTurn fails, because Codex keeps no transcript that bot-sessions
// reads.
func (Codex) ReadTurn(string) (agent.Turn, error) {
	return agent.Turn{}, errors.ErrUnsupported
}

// FirstPrompts reports false, because Codex keeps no transcript that
// bot-sessions reads.
func (Codex) FirstPrompts([]string) ([]agent.Prompt, bool, error) {
	return nil, false, nil
}

// InstallPage is the page that explains how to install and update Codex
// CLI.
const InstallPage = "https://developers.openai.com/codex/cli/"

// Requirement is Codex CLI's prerequisite check.
func (Codex) Requirement() agent.Requirement {
	return agent.Requirement{
		VersionArgs: []string{"--version"},
		MinVersion:  "0.176.0",
		Install:     map[string]string{"linux": InstallPage},
		Update:      map[string]string{"linux": InstallPage},
	}
}

// Codex runs Codex CLI.
type Codex struct{}

// Name is Codex CLI's --provider value and executable.
func (Codex) Name() string { return Program }

// Args is the command line that starts a Codex session with an optional
// first prompt. Codex can't name a thread at start, and the session hook
// renames the thread after each turn. A named session clears Codex's own
// terminal title, which would replace the tab's name. extra comes after,
// so a title in extra wins.
func (Codex) Args(name, prompt string, extra []string) []string {
	argv := []string{Program}
	if name != "" {
		argv = append(argv, "-c", "tui.terminal_title=[]")
	}
	argv = append(argv, extra...)
	if prompt != "" {
		argv = append(argv, prompt)
	}
	return argv
}

// HookProgram is self, quoted for the shell that runs a Codex hook's
// command: PowerShell on Windows and sh -lc elsewhere. PowerShell reads a
// quoted path as a string unless the call operator & comes first, and
// single quotes keep it from expanding $ in the path. PowerShell reads
// each typographic single quote as ' too.
func HookProgram(self string) string {
	if runtime.GOOS == "windows" {
		return "& '" + powershellQuotes.Replace(self) + "'"
	}
	return "'" + strings.ReplaceAll(self, "'", `'\''`) + "'"
}

var powershellQuotes = strings.NewReplacer("'", "''", "\u2018", "\u2018\u2018", "\u2019", "\u2019\u2019", "\u201a", "\u201a\u201a", "\u201b", "\u201b\u201b")

// Interruptible reports false, because Codex CLI and the commands it runs
// share the session's console.
func (Codex) Interruptible() bool { return false }

// OptIn reports false, because Codex CLI ignores the hooks that opt-in
// writes to Claude Code's settings.
func (Codex) OptIn() bool { return false }

// HelperPrograms names the programs that may sit between the approval helper
// and the process that the wrapper started, such as the node.exe that runs
// Codex CLI's npm package.
func (Codex) HelperPrograms() []string { return []string{Program, "node"} }
