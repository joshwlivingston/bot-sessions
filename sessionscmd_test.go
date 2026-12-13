package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runSessionsCode(t *testing.T) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run([]string{"sessions"}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestSessionsCommand(t *testing.T) {
	newRepo(t)
	fakeStart(t, "windows")
	running, _ := startHelper(t, "sleep")
	dead := helperCommand("exit")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	for _, r := range []sessionRecord{
		{Issue: 18, Mode: "execute", WrapperPID: dead.Process.Pid, Started: time.Now().Add(-time.Hour)},
		{Issue: 14, Mode: "plan", WrapperPID: running, Started: time.Now()},
		{Issue: 12, Mode: "execute", Started: time.Now().Add(-time.Hour)},
		{Issue: 16, Mode: "plan", Started: time.Now()},
	} {
		r.Worktree = worktreeOf(t, r.Issue)
		addRecord(t, r)
	}
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	addRecord(t, sessionRecord{Issue: 20, Mode: "plan", WrapperPID: running, Started: time.Now(), Worktree: elsewhere})
	addRecord(t, sessionRecord{Issue: 22, Mode: "plan", WrapperPID: running, Started: time.Now(), Worktree: worktreeOf(t, 22), ClosingPID: os.Getpid(), ClosingStarted: time.Now()})
	addRecord(t, sessionRecord{Mode: "draft", WrapperPID: running, Started: time.Now(), Worktree: filepath.Join(filepath.Dir(worktreeOf(t, 12)), "draft-1")})
	setIssueStates(t, map[int]string{12: "CLOSED", 14: "OPEN", 16: "OPEN", 20: "OPEN", 22: "CLOSED"})
	code, stdout, stderr := runSessionsCode(t)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	assertGolden(t, "sessions-table", strings.ReplaceAll(stdout, filepath.ToSlash(elsewhere), "<elsewhere>"))
}

func TestSessionsCommandWithoutGitHub(t *testing.T) {
	newRepo(t)
	fakeStart(t, "windows")
	addRecord(t, sessionRecord{Issue: 12, Mode: "plan", Started: time.Now().Add(-time.Hour), Worktree: worktreeOf(t, 12)})
	old := fetchIssueStates
	t.Cleanup(func() { fetchIssueStates = old })
	fetchIssueStates = func(string, string, []int) (map[int]string, error) { return nil, errors.New("gh api graphql: offline") }
	code, stdout, stderr := runSessionsCode(t)
	if code != 0 || !strings.Contains(stdout, "#12    plan  unknown") || stderr != "bot-sessions sessions: issue states are unknown: gh api graphql: offline\n" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

func TestSessionsCommandWithoutRecords(t *testing.T) {
	newRepo(t)
	fakeStart(t, "windows")
	code, stdout, stderr := runSessionsCode(t)
	if code != 0 || stdout != "no recorded sessions\n" || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}
