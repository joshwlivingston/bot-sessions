package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func setIssueStates(t *testing.T, states map[int]string) {
	t.Helper()
	old := fetchIssueStates
	t.Cleanup(func() { fetchIssueStates = old })
	fetchIssueStates = func([]int) (map[int]string, error) { return states, nil }
}

func setStdin(t *testing.T, input string) {
	t.Helper()
	old := stdin
	t.Cleanup(func() { stdin = old })
	stdin = strings.NewReader(input)
}

func runPruneCode(t *testing.T) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run([]string{"prune"}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// setWrapper makes pid the recorded wrapper of the session in worktree.
func setWrapper(t *testing.T, worktree string, pid int, started time.Time) {
	t.Helper()
	err := updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
		for i := range records {
			if samePath(records[i].Worktree, worktree) {
				records[i].WrapperPID, records[i].Started = pid, started
			}
		}
		return records, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPrune(t *testing.T) {
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("12", "14", "16"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	closedWrapper, _ := startHelper(t, "sleep")
	openWrapper, _ := startHelper(t, "sleep")
	setWrapper(t, worktreeOf(t, 12), closedWrapper, time.Now())
	setWrapper(t, worktreeOf(t, 14), openWrapper, time.Now())
	setWrapper(t, worktreeOf(t, 16), 0, time.Now().Add(-time.Hour))
	unrecorded := worktreeOf(t, 20)
	git(t, dir, "worktree", "add", "-q", "--detach", unrecorded)
	setIssueStates(t, map[int]string{12: "CLOSED", 14: "OPEN", 16: "OPEN", 20: "CLOSED"})

	code, stdout, stderr := runPruneCode(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "closing the execute session for #12: the issue is closed\nremoved " + worktreeOf(t, 12) + "\n" +
		"closing the plan session for #16: its process ended\nremoved " + worktreeOf(t, 16) + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if processAlive(closedWrapper, time.Time{}) {
		t.Error("the closed issue's wrapper still runs")
	}
	if !processAlive(openWrapper, time.Time{}) {
		t.Error("the open issue's wrapper ended")
	}
	for n, exists := range map[int]bool{12: false, 14: true, 16: false, 20: true} {
		if _, err := os.Stat(worktreeOf(t, n)); (err == nil) != exists {
			t.Errorf("worktree for %d: exists = %v, want %v", n, err == nil, exists)
		}
	}
	if records, err := loadSessions(); err != nil || len(records) != 1 || records[0].Issue != 14 {
		t.Errorf("records = %+v, %v, want only issue 14", records, err)
	}
}

func TestPruneAsksBeforeRemovingWork(t *testing.T) {
	newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	commitAll(t, wt, "local work")
	writeFile(t, filepath.Join(wt, "notes.txt"), "draft\n")
	setIssueStates(t, map[int]string{14: "CLOSED"})
	question := "closing the plan session for #14: the issue is closed\n" + wt + " has uncommitted changes and 1 unpushed commit. Remove it anyway? [y/N] "

	setStdin(t, "\n")
	code, stdout, stderr := runPruneCode(t)
	if want := question + "kept " + wt + "\n"; code != 0 || stdout != want {
		t.Errorf("no: exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(filepath.Join(wt, "notes.txt")); err != nil {
		t.Errorf("no: the work is gone: %v", err)
	}
	if records, err := loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != 0 {
		t.Errorf("no: records = %+v, %v, want one record that isn't closing", records, err)
	}

	setStdin(t, "y\n")
	code, stdout, stderr = runPruneCode(t)
	if want := question + "removed " + wt + "\n"; code != 0 || stdout != want {
		t.Errorf("yes: exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("yes: worktree still exists: %v", err)
	}
	if records, err := loadSessions(); err != nil || len(records) != 0 {
		t.Errorf("yes: records = %+v, %v, want none", records, err)
	}
}

func TestPruneNothing(t *testing.T) {
	newStartRepo(t)
	fakeStart(t, "windows")
	setIssueStates(t, nil)
	code, stdout, stderr := runPruneCode(t)
	if code != 0 || stdout != "nothing to prune\n" || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

func TestNewConfirm(t *testing.T) {
	confirm := newConfirm(strings.NewReader("y\nYES\nn\nmaybe\n"), io.Discard)
	var got []bool
	for range 5 {
		got = append(got, confirm("go?"))
	}
	if want := []bool{true, true, false, false, false}; !slices.Equal(got, want) {
		t.Errorf("answers = %v, want %v", got, want)
	}
}
