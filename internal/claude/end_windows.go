package claude

import (
	"errors"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

// End sends Ctrl+C first, which lets Claude Code end its Remote Control
// session. Claude Code shares the wrapper's console, so the runner's End
// would skip the Ctrl+C. The wrapper ignores it.
func (Claude) End(p agent.Process) error {
	// Once Claude Code exits, its processes are missing from its tree, and
	// one can hold the worktree open.
	children := runner.Descendants(p.PID)
	var errs []error
	if p.Interrupt == nil || p.Interrupt(p.PID) != nil || runner.WaitDead(p.PID, p.Started, p.KillWait) != nil {
		errs = append(errs, runner.Force(p.PID, p.Started))
	}
	for pid, created := range children {
		errs = append(errs, runner.Force(pid, created))
	}
	return errors.Join(errs...)
}
