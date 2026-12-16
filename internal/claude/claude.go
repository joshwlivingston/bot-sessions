// Package claude runs Claude Code, builds its command line and finds its
// transcripts.
package claude

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/version"
)

// Program is the name of Claude Code's executable.
const Program = "claude"

// Claude runs Claude Code. Its zero value runs the claude on PATH.
type Claude struct {
	// Command builds a Claude Code command that runs in the current
	// folder. A test sets it to stub Claude Code. When it is nil, the
	// command runs the claude on PATH.
	Command func(ctx context.Context, args ...string) *exec.Cmd
}

// Cmd builds the Claude Code command that runs args. The tool checks and
// bot-sessions session start Claude Code through it.
func (c Claude) Cmd(ctx context.Context, args ...string) *exec.Cmd {
	if c.Command != nil {
		return c.Command(ctx, args...)
	}
	return exec.CommandContext(ctx, Program, args...)
}

// Version runs claude --version and reads its output. The error is exec's.
func (c Claude) Version() (version.Info, error) {
	out, err := c.Cmd(context.Background(), "--version").Output()
	return version.Parse(string(out)), err
}

// Args is the command line that starts a named Claude Code session with an
// optional first prompt. extra comes right after the program, so that a
// flag in extra whose value is optional can't take the prompt. It uses
// --remote-control=name for the same reason.
func Args(name, prompt string, extra ...string) []string {
	argv := append([]string{Program}, extra...)
	argv = append(argv, "--remote-control="+name, "--name", name)
	if prompt != "" {
		argv = append(argv, prompt)
	}
	return argv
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
