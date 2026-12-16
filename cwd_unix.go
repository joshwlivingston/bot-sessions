//go:build !windows

package main

import (
	"io"

	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// otherProcesses returns nil, because git removes a worktree that a
// process works in on Linux and macOS.
func (e *env) otherProcesses(rec session.Session) []process { return nil }

// adoptSessions returns nil, because only Windows lists the processes that
// work in a folder.
func (e *env) adoptSessions(root string, n int, stdout io.Writer) error { return nil }

// endLeftovers returns nil, because git removes a worktree that a process
// works in on Linux and macOS.
func (e *env) endLeftovers(rec session.Session, stdout io.Writer) error { return nil }

// endIdleShells returns nil, because git removes a worktree that a process
// works in on Linux and macOS.
func (e *env) endIdleShells(rec session.Session, stdout io.Writer) error { return nil }
