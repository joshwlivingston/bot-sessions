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

func Args(prompt string, extra ...string) []string {
	argv := append([]string{Program}, extra...)
	if prompt != "" {
		argv = append(argv, prompt)
	}
	return argv
}
