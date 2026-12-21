// Package agent names each job that differs between the programs that run
// a session: Claude Code and Codex CLI. An agent is one of those programs.
package agent

import (
	"os/exec"

	"github.com/joshwlivingston/bot-sessions/internal/version"
)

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

	// Version runs the agent's version command and reads its output.
	Version() (version.Info, error)
	// Requirement is what the agent's prerequisite check needs.
	Requirement() Requirement
}

// Requirement holds an agent's version command, the oldest version that
// bot-sessions works with, and how to install and update the agent.
type Requirement struct {
	// VersionArgs are the arguments of the version command, as messages
	// show them.
	VersionArgs []string
	MinVersion  string
	// Install and Update map an operating system to the command that
	// installs or updates the agent. A URL is a page to read instead.
	// Other systems use the linux entry.
	Install, Update map[string]string
}
