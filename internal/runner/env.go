package runner

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
)

const (
	// AgentEnv keeps the name that earlier releases used, because a wrapper
	// and the bot-sessions build that runs inside its session can come from
	// different releases.
	AgentEnv   = "BOT_SESSIONS_PROVIDER_PID"
	ProgramEnv = "BOT_SESSIONS_PROGRAM"
	// SessionTokenEnv holds the token that a session's processes send to a
	// broker that trusts a shared agent server.
	SessionTokenEnv = "BOT_SESSIONS_SESSION_TOKEN"
	ModeEnv         = "BOT_SESSIONS_MODE"
	WorktreeEnv     = "BOT_SESSIONS_WORKTREE"
)

// A new terminal server or hand-off can outlive the agent that opened it.
func OutsideSession() []string {
	return slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")
		return strings.EqualFold(name, AgentEnv) || strings.EqualFold(name, ProgramEnv) || strings.EqualFold(name, ModeEnv) || strings.EqualFold(name, WorktreeEnv) || strings.EqualFold(name, SessionTokenEnv)
	})
}

// Tmux builds a tmux command, such as the one that doctor runs for tmux's
// version.
func Tmux(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "tmux", args...)
}
