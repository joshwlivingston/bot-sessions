package codex

import (
	"encoding/json"
	"io"
	"os/exec"
	"runtime"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/version"
)

// Version runs codex --version and reads its output.
func (Codex) Version() (version.Info, error) {
	out, err := exec.Command(Program, "--version").Output()
	return version.Parse(string(out)), err
}

const Program = "codex"

func ReadTurnEvent(r io.Reader) (event, last string, err error) {
	var in struct {
		Event string `json:"hook_event_name"`
		Last  string `json:"last_assistant_message"`
	}
	err = json.NewDecoder(r).Decode(&in)
	return in.Event, in.Last, err
}

func BlockStop(w io.Writer, reason string) {
	_ = json.NewEncoder(w).Encode(map[string]string{"decision": "block", "reason": reason})
}

// InstallPage is the page that explains how to install and update Codex
// CLI.
const InstallPage = "https://developers.openai.com/codex/cli/"

// Requirement is Codex CLI's prerequisite check.
func (Codex) Requirement() agent.Requirement {
	return agent.Requirement{
		VersionArgs: []string{"--version"},
		MinVersion:  "0.173.0",
		Install:     map[string]string{"linux": InstallPage},
		Update:      map[string]string{"linux": InstallPage},
	}
}

// Codex runs Codex CLI.
type Codex struct{}

// Name is Codex CLI's --provider value and executable.
func (Codex) Name() string { return Program }

// Args is the command line that starts a Codex session with an optional
// first prompt. Codex sessions lack a title, so name stays unused.
func (Codex) Args(_, prompt string, extra []string) []string {
	argv := append([]string{Program}, extra...)
	if prompt != "" {
		argv = append(argv, prompt)
	}
	return argv
}

// HookProgram is self, quoted for the shell that runs a Codex hook's
// command.
func HookProgram(self string) string {
	if runtime.GOOS == "windows" {
		return `"` + self + `"`
	}
	return "'" + strings.ReplaceAll(self, "'", `'\''`) + "'"
}

// OptIn reports false, because Codex CLI ignores the hooks that opt-in
// writes to Claude Code's settings.
func (Codex) OptIn() bool { return false }

// HelperPrograms names the programs that may sit between Codex CLI and the
// approval helper.
func (Codex) HelperPrograms() []string { return []string{Program, "node"} }

// Command builds the command that runs argv.
func (Codex) Command(argv []string) *exec.Cmd {
	return exec.Command(argv[0], argv[1:]...)
}
