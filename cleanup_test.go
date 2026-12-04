package main

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func setCloser(t *testing.T, worktree string, pid int, claimed time.Time) {
	t.Helper()
	err := updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
		for i := range records {
			if samePath(records[i].Worktree, worktree) {
				records[i].ClosingPID, records[i].ClosingStarted = pid, claimed
			}
		}
		return records, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCloseSessionLeavesUnrecordedWorktree(t *testing.T) {
	wt := startedSession(t)
	if err := updateSessions(func([]sessionRecord) ([]sessionRecord, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	var stdout strings.Builder
	removed, err := closeSession(root, sessionRecord{Worktree: wt}, false, func(string) bool { return true }, &stdout)
	if err != nil || removed {
		t.Fatalf("closeSession = %v, %v, want false", removed, err)
	}
	if want := wt + " has no session record; to remove it, run: git worktree remove \"" + wt + "\"\n"; stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("the unrecorded worktree is gone: %v", err)
	}

	git(t, root, "worktree", "remove", wt)
	stdout.Reset()
	removed, err = closeSession(root, sessionRecord{Worktree: wt}, false, func(string) bool { return true }, &stdout)
	if err != nil || removed || stdout.String() != "" {
		t.Errorf("after the folder is gone: closeSession = %v, %v, stdout = %q, want false and no output", removed, err, stdout.String())
	}
}

func TestCloseSessionClaim(t *testing.T) {
	for _, tt := range []struct {
		name        string
		closerEnded bool
		wantRemoved bool
	}{
		{"closer runs", false, false},
		{"closer ended", true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			wt := startedSession(t)
			root, err := repoRoot()
			if err != nil {
				t.Fatal(err)
			}
			closer, claimed := os.Getpid(), time.Now()
			if tt.closerEnded {
				// The claim predates the closer, so on Windows a process that
				// reuses its PID is newer than the claim and doesn't count.
				dead := helperCommand("exit")
				if err := dead.Run(); err != nil {
					t.Fatal(err)
				}
				closer = dead.Process.Pid
			}
			setCloser(t, wt, closer, claimed)
			removed, err := closeSession(root, sessionRecord{Worktree: wt}, false, func(string) bool { return false }, io.Discard)
			if err != nil || removed != tt.wantRemoved {
				t.Fatalf("closeSession = %v, %v, want %v", removed, err, tt.wantRemoved)
			}
			if _, err := os.Stat(wt); (err == nil) == tt.wantRemoved {
				t.Errorf("worktree exists = %v, want %v", err == nil, !tt.wantRemoved)
			}
			if records, err := loadSessions(); err != nil || (len(records) == 0) != tt.wantRemoved {
				t.Errorf("records = %+v, %v", records, err)
			}
		})
	}
}
