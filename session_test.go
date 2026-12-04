package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeClaude stands in for Claude Code in a session's tab. It waits until
// the wrapper records it. claude-copy then writes the records to args[0];
// claude-closing marks the session as closing, as prune does.
func fakeClaude(mode string, args []string) int {
	wd, _ := os.Getwd()
	deadline := time.Now().Add(10 * time.Second)
	for {
		records, err := loadSessions()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		for _, r := range records {
			if samePath(r.Worktree, wd) && r.ClaudePID == os.Getpid() {
				if mode == "claude-closing" {
					// The test process stays alive, like a prune that is
					// still cleaning up.
					err := updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
						for i := range records {
							if samePath(records[i].Worktree, wd) {
								records[i].ClosingPID, records[i].ClosingStarted = os.Getppid(), time.Now()
							}
						}
						return records, nil
					})
					if err != nil {
						fmt.Fprintln(os.Stderr, err)
						return 1
					}
					return 0
				}
				data, _ := json.Marshal(records)
				if err := os.WriteFile(args[0], data, 0o644); err != nil {
					fmt.Fprintln(os.Stderr, err)
					return 1
				}
				return 0
			}
		}
		if time.Now().After(deadline) {
			fmt.Fprintln(os.Stderr, "the wrapper never recorded this process")
			return 1
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// startedSession runs start for issue 14 and returns its worktree, the
// working directory that the tab would get.
func startedSession(t *testing.T) string {
	t.Helper()
	newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	return worktreeOf(t, 14)
}

func runSessionCode(t *testing.T, wt, mode string, args ...string) (int, string, string) {
	t.Helper()
	t.Chdir(wt)
	t.Setenv("BOT_SESSIONS_HELPER", mode)
	var stdout, stderr strings.Builder
	argv := append([]string{"session", "-issue", "14", "-mode", "plan", "--", os.Args[0]}, args...)
	code := run(argv, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestSessionRecordsAndCleansUp(t *testing.T) {
	wt := startedSession(t)
	copied := filepath.Join(t.TempDir(), "records.json")
	code, stdout, stderr := runSessionCode(t, wt, "claude-copy", copied)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	var during []sessionRecord
	if err := json.Unmarshal([]byte(readFile(t, copied)), &during); err != nil {
		t.Fatal(err)
	}
	if len(during) != 1 || during[0].Issue != 14 || during[0].Mode != "plan" || during[0].WrapperPID != os.Getpid() || during[0].ClaudePID == 0 || !samePath(during[0].Worktree, wt) {
		t.Errorf("records while Claude Code ran = %+v, want issue 14 with both PIDs", during)
	}
	if want := "removed " + wt + "\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("worktree still exists: %v", err)
	}
	if after, err := loadSessions(); err != nil || len(after) != 0 {
		t.Errorf("records after = %+v, %v, want none", after, err)
	}
}

func TestSessionSkipsCleanupWhenClosing(t *testing.T) {
	wt := startedSession(t)
	code, stdout, stderr := runSessionCode(t, wt, "claude-closing")
	if code != 0 || stdout != "left "+wt+" to the process that is closing it\n" || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("worktree removed while another process closes the session: %v", err)
	}
	if records, err := loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != os.Getpid() {
		t.Errorf("records = %+v, %v, want one closing record", records, err)
	}
}
