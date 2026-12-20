package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func runSessionsCode(t *testing.T, e *env) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := e.run([]string{"sessions"}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestSessionsCommand(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	fakeStart(t, e, "windows")
	running, _ := startHelper(t, "sleep")
	dead := helperCommand("exit")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	for _, r := range []session.Session{
		{Issue: 18, Mode: "build", WrapperPID: dead.Process.Pid, Started: time.Now().Add(-time.Hour)},
		{Provider: "codex", Issue: 14, Mode: "plan", WrapperPID: running, Started: time.Now()},
		{Issue: 12, Mode: "build", Started: time.Now().Add(-time.Hour)},
		{Issue: 16, Mode: "plan", Started: time.Now()},
		{Issue: 24, Mode: "build", Started: time.Now(), Error: "its tab opened, but the session didn't start within 30s"},
	} {
		r.Worktree = worktreeOf(t, e, r.Issue)
		addRecord(t, e, r)
	}
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	addRecord(t, e, session.Session{Issue: 20, Mode: "plan", WrapperPID: running, Started: time.Now(), Worktree: elsewhere})
	addRecord(t, e, session.Session{Issue: 22, Mode: "plan", WrapperPID: running, Started: time.Now(), Worktree: worktreeOf(t, e, 22), ClosingPID: os.Getpid(), ClosingStarted: time.Now()})
	addRecord(t, e, session.Session{Mode: "draft", WrapperPID: running, Started: time.Now(), Worktree: filepath.Join(filepath.Dir(worktreeOf(t, e, 12)), "draft-1")})
	addRecord(t, e, session.Session{WrapperPID: running, Started: time.Now(), Worktree: filepath.Join(filepath.Dir(worktreeOf(t, e, 12)), "plain")})
	addRecord(t, e, session.Session{Started: time.Now(), Error: "claude: not found", Worktree: filepath.Join(filepath.Dir(worktreeOf(t, e, 12)), "broken")})
	setIssueStates(t, e, map[int]string{12: "CLOSED", 14: "OPEN", 16: "OPEN", 20: "OPEN", 22: "CLOSED", 24: "OPEN"})
	code, stdout, stderr := runSessionsCode(t, e)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	assertGolden(t, "sessions-table", strings.ReplaceAll(stdout, filepath.ToSlash(elsewhere), "<elsewhere>"))
}

func TestSessionsCommandWithoutGitHub(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	fakeStart(t, e, "windows")
	addRecord(t, e, session.Session{Issue: 12, Mode: "plan", Started: time.Now().Add(-time.Hour), Worktree: worktreeOf(t, e, 12)})
	e.fetchIssueStates = func(*env, string, string, []int) (map[int]string, error) {
		return nil, errors.New("gh api graphql: offline")
	}
	code, stdout, stderr := runSessionsCode(t, e)
	if code != 0 || !strings.Contains(stdout, "#12    plan  claude    unknown") || stderr != "bot-sessions sessions: issue states are unknown: gh api graphql: offline\n" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

func TestSessionsCommandWithoutRecords(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	fakeStart(t, e, "windows")
	code, stdout, stderr := runSessionsCode(t, e)
	if code != 0 || stdout != "no recorded sessions\n" || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}
