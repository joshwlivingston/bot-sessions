package codex

import (
	"os/exec"

	"github.com/joshwlivingston/bot-sessions/internal/version"
)

func Version() (version.Info, error) {
	out, err := exec.Command(Program, "--version").Output()
	return version.Parse(string(out)), err
}

const Program = "codex"

func Args(prompt string, extra ...string) []string {
	argv := append([]string{Program}, extra...)
	if prompt != "" {
		argv = append(argv, prompt)
	}
	return argv
}
