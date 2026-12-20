//go:build !windows

package main

import "github.com/joshwlivingston/bot-sessions/internal/session"

// The agent doesn't lead the wrapper's process group.
func (e *env) endAgent(rec session.Session) error {
	return e.newRunner(e).End(rec.AgentPID, rec.Started)
}
