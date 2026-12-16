package main

import (
	"errors"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// endClaude ends rec's Claude Code and the processes it started, and leaves
// the wrapper running. Ctrl+C lets Claude Code end its Remote Control
// session. Claude Code shares the wrapper's console, so the runner's End
// would skip the Ctrl+C. The wrapper ignores it.
func (e *env) endClaude(rec session.Session) error {
	// Once Claude Code exits, its processes are missing from its tree, and
	// one can hold the worktree open.
	children := runner.Descendants(rec.ClaudePID)
	var errs []error
	if e.interrupt(e, rec.ClaudePID) != nil || runner.WaitDead(rec.ClaudePID, rec.Started, e.killWait) != nil {
		errs = append(errs, runner.Force(rec.ClaudePID, rec.Started))
	}
	for pid, created := range children {
		errs = append(errs, runner.Force(pid, created))
	}
	return errors.Join(errs...)
}
