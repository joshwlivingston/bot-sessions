// Package runner starts, finds and ends the multiplexer sessions that hold
// bot-sessions sessions. It is the only package that runs tmux and
// taskkill.
package runner

import "time"

// Runner opens, finds and ends sessions. Tests replace it with a fake.
type Runner interface {
	// Start starts a session detached in its own multiplexer session.
	Start(spec Spec) error
	// List lists the multiplexer sessions of root, the main worktree.
	List(root string) ([]Info, error)
	// Set sets user options on the multiplexer session named name. An empty
	// value unsets its option.
	Set(name string, options map[string]string) error
	Capture(name string) (string, error)
	Send(name string, input []byte) error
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

func (Multiplexer) Running(pid int, started time.Time) bool {
	return Alive(pid, started)
}

func (m Multiplexer) End(pid int, started time.Time) error {
	wait := m.KillWait
	if wait == 0 {
		wait = DefaultKillWait
	}
	return killTree(pid, started, wait)
}
