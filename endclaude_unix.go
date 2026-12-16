//go:build !windows

package main

import "github.com/joshwlivingston/bot-sessions/internal/session"

// endClaude ends rec's Claude Code and leaves the wrapper running. Claude
// Code doesn't lead a process group, so the runner ends only its process.
func (e *env) endClaude(rec session.Session) error {
	return e.newRunner(e).End(rec.ClaudePID, rec.Started)
}
