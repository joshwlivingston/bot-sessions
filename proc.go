package main

import (
	"fmt"
	"strings"
	"time"
)

type killError struct {
	pid    int
	err    error
	output string
}

func (e *killError) Error() string {
	msg := fmt.Sprintf("ending process %d: %v", e.pid, e.err)
	if out := strings.TrimSpace(e.output); out != "" {
		msg += ": " + out
	}
	return msg
}

// killWait is how long killTree waits for a process to end.
var killWait = 5 * time.Second

func waitDead(pid int, started time.Time) error {
	deadline := time.Now().Add(killWait)
	for processAlive(pid, started) {
		if time.Now().After(deadline) {
			return fmt.Errorf("process %d is still running %s after it was told to end", pid, killWait)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil
}

// process is a running program that another command may need to name.
type process struct {
	pid  int
	name string
}
