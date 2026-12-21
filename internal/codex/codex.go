package codex

import (
	"encoding/json"
	"io"
	"os/exec"

	"github.com/joshwlivingston/bot-sessions/internal/version"
)

func Version() (version.Info, error) {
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

// Command builds the command that runs argv.
func (Codex) Command(argv []string) *exec.Cmd {
	return exec.Command(argv[0], argv[1:]...)
}
