//go:build !windows

package codex

import "github.com/joshwlivingston/bot-sessions/internal/agent"

// End ends Codex CLI through the session's runner.
func (Codex) End(p agent.Process) error {
	return p.End(p.PID, p.Started)
}
