package main

import (
	"errors"

	"github.com/joshwlivingston/bot-sessions/internal/codex"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// endAgent ends rec's agent and the processes it started, and leaves
// the wrapper running. Ctrl+C lets Claude Code end its Remote Control
// session. Claude Code shares the wrapper's console, so the runner's End
// would skip the Ctrl+C. The wrapper ignores it.
func (e *env) endAgent(rec session.Session) error {
	if rec.Provider == codex.Program {
		return runner.Force(rec.AgentPID, rec.Started)
	}
	// Once Claude Code exits, its processes are missing from its tree, and
	// one can hold the worktree open.
	children := runner.Descendants(rec.AgentPID)
	var errs []error
	if e.interrupt(e, rec.AgentPID) != nil || runner.WaitDead(rec.AgentPID, rec.Started, e.killWait) != nil {
		errs = append(errs, runner.Force(rec.AgentPID, rec.Started))
	}
	for pid, created := range children {
		errs = append(errs, runner.Force(pid, created))
	}
	return errors.Join(errs...)
}
