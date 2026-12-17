//go:build unix

package main

import (
	"syscall"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// TestWaitStopsOnInterrupt runs alone, because SIGINT reaches every test in
// the binary that waits for it.
func TestWaitStopsOnInterrupt(t *testing.T) {
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, session.Session{Issue: 75, Mode: "plan"})
	go func() {
		time.Sleep(100 * time.Millisecond)
		_ = syscall.Kill(syscall.Getpid(), syscall.SIGINT)
	}()
	checkWait(t, e, []string{"75", "--timeout", "10s"}, 1, "", "bot-sessions wait: interrupted\n")
}
