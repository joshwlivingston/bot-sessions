package codex

import (
	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

// End ends Codex CLI without Ctrl+C, which would reach every process on
// the console.
func (Codex) End(p agent.Process) error {
	return runner.Force(p.PID, p.Started)
}
