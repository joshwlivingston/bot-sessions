//go:build !windows

package main

import "io"

// otherProcesses returns nil, because git removes a worktree that a
// process works in on Linux and macOS.
func otherProcesses(rec sessionRecord) []process { return nil }

// endLeftovers returns nil, because git removes a worktree that a process
// works in on Linux and macOS.
func endLeftovers(rec sessionRecord, stdout io.Writer) error { return nil }

// endIdleShells returns nil, because git removes a worktree that a process
// works in on Linux and macOS.
func endIdleShells(rec sessionRecord, stdout io.Writer) error { return nil }
