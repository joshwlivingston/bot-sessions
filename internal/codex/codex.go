package codex

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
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

// ReadToolUse reads the approval server's check call, which Codex's hook
// sends before each call of the run tool with the tool's input.
func (Codex) ReadToolUse(r io.Reader) (agent.ToolUse, error) {
	data, err := io.ReadAll(r)
	var in struct {
		Input json.RawMessage
	}
	if err == nil {
		err = json.Unmarshal(data, &in)
	}
	return agent.ToolUse{Event: "PreToolUse", ToolInput: string(in.Input)}, err
}

// WriteDecision writes the approval server's reply to the check call.
func (Codex) WriteDecision(w io.Writer, _ agent.ToolUse, d agent.Decision) int {
	out := map[string]any{"hookEventName": "PreToolUse", "permissionDecision": d.Kind}
	if d.Kind != agent.Allow {
		out["permissionDecisionReason"] = d.Text
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"hookSpecificOutput": out})
	return 0
}

// installers are the standalone installers that
// https://developers.openai.com/codex/cli/ names. Each one installs Codex
// CLI and updates an installed copy.
var installers = map[string]string{
	"windows": `powershell -ExecutionPolicy ByPass -c "irm https://chatgpt.com/codex/install.ps1 | iex"`,
	"darwin":  "curl -fsSL https://chatgpt.com/codex/install.sh | sh",
	"linux":   "curl -fsSL https://chatgpt.com/codex/install.sh | sh",
}

// Requirement is Codex CLI's prerequisite check.
func (Codex) Requirement() agent.Requirement {
	return agent.Requirement{
		VersionArgs: []string{"--version"},
		MinVersion:  "0.176.0",
		Install:     installers,
		Update:      installers,
	}
}

// Codex runs Codex CLI.
type Codex struct{}

// Name is Codex CLI's --agent value and executable.
func (Codex) Name() string { return Program }

// Args is the command line that starts a Codex session with an optional
// first prompt. Every session starts with --approve-for-me: Codex's
// automatic reviewer answers Codex's own approval requests in a
// workspace-write sandbox, because the maintainer can answer them only in
// the terminal tab. The run tool's form still asks the maintainer. Codex
// can't name a thread at start, and the session hook renames the thread
// after each turn. A named session clears Codex's own terminal title,
// which would replace the tab's name. extra comes after, so a title in
// extra wins.
func (Codex) Args(name, prompt string, extra []string) []string {
	argv := []string{Program, "--approve-for-me"}
	if name != "" {
		argv = append(argv, "-c", "tui.terminal_title=[]")
	}
	argv = append(argv, extra...)
	if prompt != "" {
		argv = append(argv, prompt)
	}
	return argv
}

// ModelArgs returns -m for the model, and sets model_reasoning_effort with
// -c for the effort, because Codex CLI lacks an effort flag.
func (Codex) ModelArgs(model, effort string) []string {
	var argv []string
	if model != "" {
		argv = append(argv, "-m", model)
	}
	if effort != "" {
		argv = append(argv, "-c", "model_reasoning_effort="+effort)
	}
	return argv
}

// Efforts lists the levels of model_reasoning_effort that Codex CLI's config
// reference names. Each model accepts some of them.
func (Codex) Efforts() []string {
	return []string{"low", "medium", "high", "xhigh", "max", "ultra"}
}

// HookProgram is self, quoted for the shell that runs a Codex hook's
// command: PowerShell on Windows and sh -lc elsewhere. PowerShell reads a
// quoted path as a string unless the call operator & comes first, and
// single quotes keep it from expanding $ in the path. PowerShell reads
// each typographic single quote as ' too.
func HookProgram(self string) string { return hookProgram(runtime.GOOS, self) }

func hookProgram(goos, self string) string {
	if goos == "windows" {
		return "& " + hookWord(goos, self)
	}
	return hookWord(goos, self)
}

// hookWord is word, quoted as one literal word for the shell that runs a
// Codex hook's command on goos.
func hookWord(goos, word string) string {
	if goos == "windows" {
		return "'" + powershellQuotes.Replace(word) + "'"
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// turnHook is the command of the hook that records a session's turns in
// worktree, on goos.
func turnHook(goos, self, worktree string) string {
	return hookProgram(goos, self) + " session-hook --codex --worktree " + hookWord(goos, worktree)
}

// projectHook is the command of the hook that puts an embedded session's
// conversation in the Codex project of root, on goos.
func projectHook(goos, self, root string) string {
	return hookProgram(goos, self) + " project-hook --root " + hookWord(goos, root)
}

var powershellQuotes = strings.NewReplacer("'", "''", "\u2018", "\u2018\u2018", "\u2019", "\u2019\u2019", "\u201a", "\u201a\u201a", "\u201b", "\u201b\u201b")

// Interruptible reports false, because Codex CLI and the commands it runs
// share the session's console.
func (Codex) Interruptible() bool { return false }

// HelperPrograms names the programs that may sit between the approval helper
// and the process that the wrapper started, such as the node.exe that runs
// Codex CLI's npm package.
func (Codex) HelperPrograms() []string { return []string{Program, "node"} }
