package runner

import (
	"fmt"
	"strings"
	"time"
)

// KillError reports a process that failed to end, with the output from the
// command that tried to end it.
type KillError struct {
	PID    int
	Err    error
	Output string
}

func (e *KillError) Error() string {
	msg := fmt.Sprintf("ending process %d: %v", e.PID, e.Err)
	if out := strings.TrimSpace(e.Output); out != "" {
		msg += ": " + out
	}
	return msg
}

// DefaultKillWait is how long End waits for a process to end, unless the
// Multiplexer names another wait.
const DefaultKillWait = 5 * time.Second

// WaitDead waits up to wait for pid to end.
func WaitDead(pid int, started time.Time, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for Alive(pid, started) {
		if time.Now().After(deadline) {
			return fmt.Errorf("process %d is still running %s after it was told to end", pid, wait)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil
}
