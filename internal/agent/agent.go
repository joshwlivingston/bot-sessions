// Package agent names each job that differs between the programs that run
// a session: Claude Code and Codex CLI. An agent is one of those programs.
package agent

import "os/exec"

// Agent is one program that runs a session. internal/claude and
// internal/codex each implement it.
type Agent interface {
	// Name is the agent's --provider value and the name of its executable.
	Name() string

	// Args is the command line that starts the agent, with extra right
	// after the program and an optional first prompt. A named session gets
	// name as its title, where the agent shows one.
	Args(name, prompt string, extra []string) []string
	// ValidateArgs reports flags in extra that the agent's sessions refuse.
	ValidateArgs(extra []string) error
	// Command builds the command that runs argv, whose first word is the
	// program.
	Command(argv []string) *exec.Cmd
}
