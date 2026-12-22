//go:build !windows

package claude

import "github.com/joshwlivingston/bot-sessions/internal/agent"

// End ends Claude Code through the session's runner.
func (Claude) End(p agent.Process) error {
	return p.End(p.PID, p.Started)
}
