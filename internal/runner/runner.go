// Package runner starts, finds and ends the multiplexer sessions that hold
// bot-sessions sessions. It is the only package that runs tmux, wt and
// taskkill.
package runner

import "time"

// Runner opens, finds and ends sessions. Tests replace it with a fake.
type Runner interface {
	// Open opens one tab or window for each item in windows, in order, and
	// calls opened after each one opens. attach is the command that shows
	// windows that opened detached, or "" when none did. An error names the
	// program that failed, as in "wt: exit status 1".
	Open(windows []Window, opened func(i int)) (attach string, err error)
	// Start starts a session detached in its own multiplexer session.
	Start(spec Spec) error
	// List lists the multiplexer sessions of root, the main worktree.
	List(root string) ([]Info, error)
	// Set sets user options on the multiplexer session named name. An empty
	// value unsets its option.
	Set(name string, options map[string]string) error
	// Interrupt sends Ctrl+C to the multiplexer session named name, and a
	// second one while pid still runs.
	Interrupt(name string, pid int, started time.Time) error
	// Kill ends the multiplexer session named name.
	Kill(name string) error
	// Attach shows the multiplexer session named name in this terminal.
	Attach(name string) error
	// Running reports whether a session's process runs.
	Running(pid int, started time.Time) bool
	// End ends a session's process and every process it started.
	End(pid int, started time.Time) error
}

// Terminal runs sessions in Windows Terminal tabs on Windows and in tmux
// windows elsewhere. Running and End act as the system that bot-sessions was
// built for, whatever GOOS says.
type Terminal struct {
	// GOOS picks the program that opens windows.
	GOOS string
	// Interrupt sends Ctrl+C to a process's console on Windows. End sends
	// it before it forces the process to end.
	Interrupt func(pid int) error
	// KillWait is how long End waits for a process to end. Zero means
	// DefaultKillWait.
	KillWait time.Duration
}

func (Terminal) Running(pid int, started time.Time) bool {
	return Alive(pid, started)
}

func (t Terminal) End(pid int, started time.Time) error {
	wait := t.KillWait
	if wait == 0 {
		wait = DefaultKillWait
	}
	return killTree(pid, started, t.Interrupt, wait)
}
