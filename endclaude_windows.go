package main

import "github.com/joshwlivingston/bot-sessions/internal/runner"

// endClaude ends rec's Claude Code and the processes it started, and leaves
// the wrapper running. Ctrl+C lets Claude Code end its Remote Control
// session. Claude Code shares the wrapper's console, so the runner's End
// would skip the Ctrl+C. The wrapper ignores it.
func endClaude(rec sessionRecord) error {
	if interrupt(rec.ClaudePID) == nil && runner.WaitDead(rec.ClaudePID, rec.Started) == nil {
		return nil
	}
	return runner.Force(rec.ClaudePID, rec.Started)
}
