//go:build !windows

package main

// otherProcesses returns nil, because git removes a worktree that a
// process works in on Linux and macOS.
func otherProcesses(rec sessionRecord) []process { return nil }

// endLeftovers returns nil, because git removes a worktree that a process
// works in on Linux and macOS.
func endLeftovers(rec sessionRecord) error { return nil }
