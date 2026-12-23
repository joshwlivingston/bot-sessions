// Package claude runs Claude Code, builds its command line and finds its
// transcripts.
package claude

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/version"
)

// Program is the name of Claude Code's executable.
const Program = "claude"

// Claude runs Claude Code. Its zero value runs the claude on PATH.
type Claude struct {
	// NewCmd builds a Claude Code command that runs in the current
	// folder. A test sets it to stub Claude Code. When it is nil, the
	// command runs the claude on PATH.
	NewCmd func(ctx context.Context, args ...string) *exec.Cmd
	// ProjectsDir returns the folder that holds Claude Code's transcripts.
	// A test sets it. When it is nil, the folder is the package's
	// ProjectsDir.
	ProjectsDir func() string
}

// Cmd builds the Claude Code command that runs args. The tool checks and
// bot-sessions session start Claude Code through it.
func (c Claude) Cmd(ctx context.Context, args ...string) *exec.Cmd {
	if c.NewCmd != nil {
		return c.NewCmd(ctx, args...)
	}
	return exec.CommandContext(ctx, Program, args...)
}

// Version runs claude --version and reads its output. The error is exec's.
func (c Claude) Version() (version.Info, error) {
	out, err := c.Cmd(context.Background(), "--version").Output()
	return version.Parse(string(out)), err
}

const install = `curl -fsSL https://claude.ai/install.sh | bash`

// Requirement is Claude Code's prerequisite check.
func (Claude) Requirement() agent.Requirement {
	return agent.Requirement{
		VersionArgs: []string{"--version"},
		MinVersion:  "2.1.332",
		Install: map[string]string{
			"windows": `powershell -ExecutionPolicy ByPass -c "irm https://claude.ai/install.ps1 | iex"`,
			"darwin":  install,
			"linux":   install,
		},
		Update: map[string]string{"linux": "claude update"},
	}
}

// Name is Claude Code's --agent value and executable.
func (Claude) Name() string { return Program }

// Args is the command line that starts a Claude Code session with an
// optional first prompt. A name adds Remote Control and the session's
// title. extra comes right after the program, so that a flag in extra whose
// value is optional can't take the prompt. It uses --remote-control=name
// for the same reason.
//
// A named session starts in auto permission mode, before extra so that
// extra can override it. The maintainer answers a named session from the
// Claude app, which never shows the safety-check prompt that manual mode
// raises in the terminal. Auto mode's classifier approves routine commands,
// and the agent receives the reason for each command that it blocks.
func (Claude) Args(name, prompt string, extra []string) []string {
	argv := []string{Program}
	if name != "" {
		argv = append(argv, "--permission-mode", "auto")
	}
	argv = append(argv, extra...)
	if name != "" {
		argv = append(argv, "--remote-control="+name, "--name", name)
	}
	if prompt != "" {
		argv = append(argv, prompt)
	}
	return argv
}

// Interruptible reports true, because Ctrl+C lets Claude Code end its
// Remote Control session.
func (Claude) Interruptible() bool { return true }

// ModelArgs returns --model and --effort for each value that is set.
func (Claude) ModelArgs(model, effort string) []string {
	var argv []string
	if model != "" {
		argv = append(argv, "--model", model)
	}
	if effort != "" {
		argv = append(argv, "--effort", effort)
	}
	return argv
}

// Efforts lists the levels that claude --help gives for --effort.
func (Claude) Efforts() []string { return []string{"low", "medium", "high", "xhigh", "max"} }

// ValidateArgs accepts every flag, because Claude Code checks its own.
func (Claude) ValidateArgs([]string) error { return nil }

// Command builds the command that runs argv. Claude Code starts through
// Cmd. Any other program, such as a test's fake Claude Code, runs as it is.
func (c Claude) Command(argv []string) *exec.Cmd {
	if argv[0] == Program {
		return c.Cmd(context.Background(), argv[1:]...)
	}
	return exec.Command(argv[0], argv[1:]...)
}

// ProjectsDir returns the folder where Claude Code keeps one folder of
// session transcripts per working directory, or "" when the home folder is
// unknown.
func ProjectsDir() string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "projects")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "projects")
}

// ProjectSlug is the name that Claude Code uses for a working directory's
// transcript folder. Every character except an ASCII letter or digit
// becomes a dash.
func ProjectSlug(dir string) string {
	return strings.Map(func(r rune) rune {
		if 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' {
			return r
		}
		return '-'
	}, dir)
}
