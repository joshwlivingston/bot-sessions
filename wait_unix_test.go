//go:build unix

package main

import (
	"syscall"
	"testing"
	"time"
)

func TestWaitStopsOnInterrupt(t *testing.T) {
	waitRecords(t, sessionRecord{Issue: 75, Mode: "plan"})
	go func() {
		time.Sleep(100 * time.Millisecond)
		syscall.Kill(syscall.Getpid(), syscall.SIGINT)
	}()
	checkWait(t, []string{"75", "--timeout", "10s"}, 1, "", "bot-sessions wait: interrupted\n")
}
