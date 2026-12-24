// Package agent names each job that differs between the programs that run
// a session: Claude Code and Codex CLI. An agent is one of those programs.
package agent

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/joshwlivingston/bot-sessions/internal/version"
)

// Agent is one program that runs a session. internal/claude and
// internal/codex each implement it.
type Agent interface {
	// Name is the agent's --agent value and the name of its executable.
	Name() string

	// Args is the command line that starts the agent, with extra right
	// after the program and an optional first prompt. A named session gets
	// name as its title, where the agent shows one.
	Args(name, prompt string, extra []string) []string
	// ModelArgs returns the flags that choose model and effort. An empty
	// model or effort adds no flag.
	ModelArgs(model, effort string) []string
	// Efforts lists the effort levels that the agent accepts.
	Efforts() []string
	// ValidateArgs reports flags in extra that the agent's sessions refuse.
	ValidateArgs(extra []string) error
	// Command builds the command that runs argv, whose first word is the
	// program.
	Command(argv []string) *exec.Cmd

	// Version runs the agent's version command and reads its output.
	Version() (version.Info, error)
	// Requirement is what the agent's prerequisite check needs.
	Requirement() Requirement

	// Settings adds the session's hooks and rules to l.Argv.
	Settings(l Launch) (Start, error)
	// OptIn returns each file in the repository at root that opt-in writes,
	// with the agent's hooks for the rule calls in calls. It reads and checks
	// every file first, so a malformed file returns an error before any file
	// is written. identify lists the bot-sessions calls in a hook's command.
	OptIn(root string, calls []string, identify func(command string) []string) ([]File, error)
	// OptedIn reports whether the repository at root holds any of the
	// agent's opt-in hooks, current or outdated.
	OptedIn(root string, identify func(command string) []string) bool
	// TrustSteps lists what the maintainer does before the agent runs the
	// opt-in hooks, or is empty when the hooks run without a step.
	TrustSteps() string
	// HelperPrograms names the programs that may sit between the agent and
	// the approval helper. An empty list means that the agent asks through
	// its own hook, and the approval broker lets every command pass.
	HelperPrograms() []string

	// ReadToolUse reads the input of a hook that runs before a shell
	// command. On an error, the fields that decoded are kept.
	ReadToolUse(r io.Reader) (ToolUse, error)
	// WriteDecision writes d as the hook's output for u, and returns the
	// hook's exit status.
	WriteDecision(w io.Writer, u ToolUse, d Decision) int
	// ReadTurnEvent reads the input of a hook that runs when a turn ends or
	// when the maintainer sends a message.
	ReadTurnEvent(r io.Reader) (TurnEvent, error)

	// End ends the agent's process and the processes it started, and
	// leaves the session's wrapper running.
	End(p Process) error
	// Interruptible reports whether Ctrl+C may reach the session's console
	// on Windows, where it reaches every process on the console.
	Interruptible() bool
}

// ErrAccess marks a session that can't run shell commands or write to one
// of its draft folders. The session's start stops before the agent opens.
var ErrAccess = errors.New("the session can't save its drafts")

// AccessError is an ErrAccess that names its cause and the change that
// removes it.
type AccessError struct {
	// Cause names the reason in a few words.
	Cause string
	// File is the full path of the config file to change, or "" when the
	// cause sits on the agent's command line.
	File string
	// Fix is the change that removes the cause. It may span lines.
	Fix string
	// Output is the agent's own output about the cause, or "".
	Output string
}

// Error prints the error as labeled lines, one for each field that is set.
func (e *AccessError) Error() string {
	var b strings.Builder
	b.WriteString(ErrAccess.Error())
	for _, line := range append([]string{labeled("Cause:", e.Cause)}, e.Details()...) {
		if line != "" {
			b.WriteString("\n  " + strings.ReplaceAll(line, "\n", "\n  "))
		}
	}
	return b.String()
}

// Details returns the labeled File, Fix and Output lines, one for each
// field that is set. A value's later lines line up under its first line.
func (e *AccessError) Details() []string {
	var lines []string
	for _, f := range []struct{ label, value string }{{"File:", e.File}, {"Fix:", e.Fix}, {"Output:", e.Output}} {
		if f.value != "" {
			lines = append(lines, labeled(f.label, f.value))
		}
	}
	return lines
}

// labeled returns value after label, or "" when value is empty.
func labeled(label, value string) string {
	if value == "" {
		return ""
	}
	return fmt.Sprintf("%-7s %s", label, strings.ReplaceAll(value, "\n", "\n        "))
}

func (e *AccessError) Is(target error) bool { return target == ErrAccess }

// File is one file that opt-in writes.
type File struct {
	// Path is the file's path from the repository's root, with forward
	// slashes, such as .claude/settings.json.
	Path string
	// Data is the file's new text.
	Data []byte
	// Changed is false when the file already holds Data.
	Changed bool
}

// Process is a session's running agent.
type Process struct {
	PID     int
	Started time.Time
	// Interrupt sends Ctrl+C to a process's console on Windows. It may be
	// nil.
	Interrupt func(pid int) error
	// KillWait is how long ending waits for a process to end.
	KillWait time.Duration
	// End ends a process and every process it started, as the session's
	// runner does. Agents use it outside Windows, where the agent doesn't
	// lead the wrapper's process group.
	End func(pid int, started time.Time) error
}

// Launch is what an agent's session settings need.
type Launch struct {
	// Worktree is the folder that the session works in.
	Worktree string
	// Root is the repository's main worktree.
	Root string
	// Self is the bot-sessions program that the session's hooks run.
	Self string
	// Endpoint locates the approval broker.
	Endpoint string
	// Token is the token that the approval broker requires from a session
	// in a shared agent server.
	Token string
	// Mode is the session's mode, or "" for a session without one.
	Mode string
	// Argv is the agent's command line, with the first prompt last. A
	// resumed session lacks a first prompt.
	Argv []string
	// Resume is the agent's ID for the conversation that the session
	// continues, or "" for a new conversation.
	Resume string
	// Step is the session's step. A session without a mode lacks one.
	Step session.Step
	// InPlace reports whether the session runs in a folder that
	// bot-sessions didn't create, as a session without a mode does.
	InPlace bool
	// Rules maps each rule call, such as "rules writing", to its text.
	Rules map[string]string
	// RuleCalls lists the rule calls in the order the session loads them.
	RuleCalls []string
	// RepoRules returns the rule calls that the repository's own settings
	// already load.
	RepoRules func() map[string]bool
	// Identify lists the bot-sessions calls in a hook's command.
	Identify func(command string) []string
	// DraftFolders lists the folders that the session writes its drafts
	// to, such as issue bodies and plans.
	DraftFolders []string
	// Env lists the NAME=value entries, such as the gh shim's PATH, that
	// the wrapper adds to the agent's environment. A Codex thread in the
	// shared server gets them in its shell commands' variables, because
	// the server lacks the wrapper's environment.
	Env []string
}

// Start holds how the wrapper runs a session.
type Start struct {
	// Argv is the command line that the wrapper runs in the session's tab,
	// when Open is nil.
	Argv []string
	// ServerPID is the process of a shared agent server that runs the
	// session, or 0. The session's approvals trust it.
	ServerPID int
	// Open starts the session's thread in the shared server, and returns
	// the command line that the wrapper runs in the session's tab, the
	// thread's ID, and leave, which the wrapper calls after that command
	// exits.
	Open func() (argv []string, conversation string, leave func(), err error)
	// Conversation is the agent's ID for the session's conversation, or ""
	// when Open returns it or the session lacks an issue.
	Conversation string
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
