package main

import (
	"io"
	"os"
	"testing"
	"time"
)

func setCloser(t *testing.T, worktree string, pid int) {
	t.Helper()
	err := updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
		for i := range records {
			if samePath(records[i].Worktree, worktree) {
				records[i].ClosingPID, records[i].ClosingStarted = pid, time.Now()
			}
		}
		return records, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCloseSessionClaim(t *testing.T) {
	dead := helperCommand("exit")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name    string
		closer  int
		removed bool
	}{
		{"closer runs", os.Getpid(), false},
		{"closer ended", dead.Process.Pid, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			wt := startedSession(t)
			setCloser(t, wt, tt.closer)
			root, err := repoRoot()
			if err != nil {
				t.Fatal(err)
			}
			removed, err := closeSession(root, sessionRecord{Worktree: wt}, false, func(string) bool { return false }, io.Discard)
			if err != nil || removed != tt.removed {
				t.Fatalf("closeSession = %v, %v, want %v", removed, err, tt.removed)
			}
			if _, err := os.Stat(wt); (err == nil) == tt.removed {
				t.Errorf("worktree exists = %v, want %v", err == nil, !tt.removed)
			}
			if records, err := loadSessions(); err != nil || (len(records) == 0) != tt.removed {
				t.Errorf("records = %+v, %v", records, err)
			}
		})
	}
}
