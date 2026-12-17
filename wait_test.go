package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// waitRecords records one running session per rec, with a fresh start
// time and a short poll interval.
func waitRecords(t *testing.T, e *env, recs ...session.Session) string {
	t.Helper()
	setSessionsDir(t, e)
	e.waitInterval = 10 * time.Millisecond
	root := t.TempDir()
	for _, r := range recs {
		if r.Worktree == "" {
			r.Worktree = filepath.Join(root, r.Label())
		}
		if r.Started.IsZero() {
			r.Started = time.Now()
		}
		addRecord(t, e, r)
	}
	return root
}

func runWaitArgs(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"wait"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// later runs f after a short delay. The delays leave room for a wait that
// starts late under a parallel run with the race detector. The test ends
// after f, which writes to the test's temporary folder.
func later(t *testing.T, after time.Duration, f func()) {
	t.Helper()
	done := make(chan struct{})
	t.Cleanup(func() { <-done })
	go func() {
		defer close(done)
		time.Sleep(after)
		f()
	}()
}

// changeLater applies change to the session of issue n after a short delay.
func changeLater(t *testing.T, e *env, n int, after time.Duration, change func(*session.Session)) {
	t.Helper()
	later(t, after, func() {
		err := e.updateSessions(func(records []session.Session) ([]session.Session, error) {
			for i := range records {
				if records[i].Issue == n {
					change(&records[i])
				}
			}
			return records, nil
		})
		if err != nil {
			t.Error(err)
		}
	})
}

func readyLater(t *testing.T, e *env, n int, after time.Duration) {
	t.Helper()
	changeLater(t, e, n, after, func(r *session.Session) { r.EndTurn(true) })
}

// endLater makes the session of issue n stop running after a short delay.
func endLater(t *testing.T, e *env, n int, after time.Duration) {
	t.Helper()
	changeLater(t, e, n, after, func(r *session.Session) { r.Started = time.Now().Add(-time.Hour) })
}

func checkWait(t *testing.T, e *env, args []string, wantCode int, wantStdout, wantStderr string) {
	t.Helper()
	code, stdout, stderr := runWaitArgs(e, args...)
	if code != wantCode || stdout != wantStdout || stderr != wantStderr {
		t.Errorf("wait %q: exit code = %d, stdout = %q, stderr = %q, want %d, %q, %q", args, code, stdout, stderr, wantCode, wantStdout, wantStderr)
	}
}

func TestWaitReturnsAtOnceForReadySession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, withState(session.Session{Issue: 75, Mode: "plan"}, recordState{ready: true}), session.Session{Issue: 76, Mode: "build"})
	checkWait(t, e, []string{"--any", "75", "76", "--timeout", "1s"}, 0, "#75 plan session is ready\n", "")
}

func TestWaitAnyReturnsForFirstReadySession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, session.Session{Issue: 75, Mode: "plan"}, session.Session{Issue: 76, Mode: "build"})
	readyLater(t, e, 76, 250*time.Millisecond)
	checkWait(t, e, []string{"--any", "75", "76", "--timeout", "10s"}, 0, "#76 build session is ready\n", "")
}

func TestWaitWaitsForEveryNamedSession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, session.Session{Issue: 75, Mode: "plan"}, session.Session{Issue: 76, Mode: "build"}, session.Session{Issue: 77, Mode: "plan"})
	readyLater(t, e, 76, 250*time.Millisecond)
	readyLater(t, e, 75, 1500*time.Millisecond)
	checkWait(t, e, []string{"75", "76", "--timeout", "10s"}, 0, "#76 build session is ready\n#75 plan session is ready\n", "")
}

func TestWaitAllWatchesEverySession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, withState(session.Session{Issue: 75, Mode: "plan"}, recordState{ready: true}), withState(session.Session{Mode: "draft", Worktree: filepath.Join(t.TempDir(), "draft-1")}, recordState{ready: true}))
	checkWait(t, e, []string{"-a"}, 0, "#75 plan session is ready\ndraft-1 draft session is ready\n", "")
}

func TestWaitAllSkipsStoppedSessions(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, session.Session{Issue: 75, Mode: "plan", Started: time.Now().Add(-time.Hour)}, withState(session.Session{Issue: 76, Mode: "build"}, recordState{ready: true}))
	checkWait(t, e, []string{"--all", "--any"}, 0, "#76 build session is ready\n", "")
}

func TestWaitPicker(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, session.Session{Issue: 75, Mode: "plan"}, withState(session.Session{Issue: 76, Mode: "build"}, recordState{ready: true}))
	// Down, then Space checks #76, and Enter confirms.
	setPicker(e, "\x1b[B \r")
	code, stdout, stderr := runWaitArgs(e, "--timeout", "1s")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if want := "  [ ] #75  plan session\n> [x] #76  build session"; !strings.Contains(stdout, want) {
		t.Errorf("stdout = %q, want the list %q", stdout, want)
	}
	if want := leaveAltScreen + "#76 build session is ready\n"; !strings.HasSuffix(stdout, want) {
		t.Errorf("stdout = %q, want it to end with %q", stdout, want)
	}
}

func TestWaitByPullRequest(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	waitRecords(t, e, withState(session.Session{Issue: 75, Mode: "plan"}, recordState{ready: true}), session.Session{Issue: 76, Mode: "build"})
	setPRs(t, e, map[int][]int{80: {75}}, nil)
	checkWait(t, e, []string{"80", "--timeout", "1s"}, 0, "PR #80 closes #75\n#75 plan session is ready\n", "")
}

func TestWaitAcceptsDraftLabel(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	root := t.TempDir()
	waitRecords(t, e,
		session.Session{Mode: "draft", Worktree: filepath.Join(root, "draft-1")},
		withState(session.Session{Mode: "draft", Worktree: filepath.Join(root, "draft-2")}, recordState{ready: true}))
	checkWait(t, e, []string{"draft-2"}, 0, "draft-2 draft session is ready\n", "")
}

func TestWaitAcceptsRange(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, withState(session.Session{Issue: 3, Mode: "plan"}, recordState{ready: true}), withState(session.Session{Issue: 4, Mode: "build"}, recordState{ready: true}), session.Session{Issue: 7, Mode: "plan"})
	code, stdout, stderr := runWaitArgs(e, "3", "4", "--timeout", "1s")
	if code != 0 || stderr != "" {
		t.Fatalf("wait 3 4: exit code = %d, stderr = %q", code, stderr)
	}
	checkWait(t, e, []string{"2:5", "--timeout", "1s"}, 0, stdout, "")
}

func TestWaitFailures(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	ended := time.Now().Add(-time.Hour)
	for _, tc := range []struct {
		name    string
		records []session.Session
		args    []string
		stderr  string
	}{
		{"range without sessions", []session.Session{{Issue: 75, Mode: "plan"}}, []string{"2:5"},
			"bot-sessions wait: \"2:5\" names no recorded session or pull request\n"},
		{"unknown issue", []session.Session{{Issue: 75, Mode: "plan"}}, []string{"75", "9"},
			"bot-sessions wait: #9 has no recorded session\n"},
		{"unknown draft", []session.Session{{Issue: 75, Mode: "plan"}}, []string{"draft-3"},
			"bot-sessions wait: draft-3 has no recorded session\n"},
		{"stopped issue", []session.Session{{Issue: 75, Mode: "plan"}, {Issue: 76, Mode: "build", Started: ended}}, []string{"75", "76"},
			"bot-sessions wait: #76 has no running session\n"},
		{"stopped draft", []session.Session{{Mode: "draft", Started: ended, Worktree: filepath.Join(t.TempDir(), "draft-1")}}, []string{"draft-1"},
			"bot-sessions wait: draft-1 has no running session\n"},
		{"timeout", []session.Session{{Issue: 75, Mode: "plan"}}, []string{"--timeout", "50ms", "75"},
			"bot-sessions wait: timed out after 50ms\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			waitRecords(t, e, tc.records...)
			checkWait(t, e, tc.args, 1, "", tc.stderr)
		})
	}
}

func TestWaitReturnsForStoppedReadySession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, withState(session.Session{Issue: 75, Mode: "plan", Started: time.Now().Add(-time.Hour)}, recordState{ready: true}))
	checkWait(t, e, []string{"75"}, 0, "#75 plan session is ready\n", "")
}

func TestWaitAnyFailsWhenEverySessionEnds(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, session.Session{Issue: 75, Mode: "plan"}, session.Session{Issue: 76, Mode: "plan"})
	endLater(t, e, 75, 100*time.Millisecond)
	endLater(t, e, 76, 250*time.Millisecond)
	checkWait(t, e, []string{"--any", "75", "76", "--timeout", "10s"}, 1, "", "bot-sessions wait: every session ended before it became ready\n")
}

func TestWaitFailsWhenOneSessionEnds(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, session.Session{Issue: 75, Mode: "plan"}, session.Session{Issue: 76, Mode: "build"})
	endLater(t, e, 76, 250*time.Millisecond)
	checkWait(t, e, []string{"75", "76", "--timeout", "10s"}, 1, "", "bot-sessions wait: #76 build session ended before it became ready\n")
}

func TestWaitAnyKeepsWaitingWhileOneSessionRuns(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, session.Session{Issue: 75, Mode: "plan"}, session.Session{Issue: 76, Mode: "build"})
	endLater(t, e, 76, 100*time.Millisecond)
	readyLater(t, e, 75, 750*time.Millisecond)
	checkWait(t, e, []string{"--any", "75", "76", "--timeout", "10s"}, 0, "#75 plan session is ready\n", "")
}

func TestWaitFailsWhenRecordIsRemoved(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, session.Session{Issue: 75, Mode: "plan"})
	later(t, 250*time.Millisecond, func() {
		_ = e.updateSessions(func([]session.Session) ([]session.Session, error) { return nil, nil })
	})
	checkWait(t, e, []string{"75", "--timeout", "10s"}, 1, "", "bot-sessions wait: #75 plan session ended before it became ready\n")
}

func TestWaitUsageErrorsExit2(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, withState(session.Session{Issue: 75, Mode: "plan"}, recordState{ready: true}))
	for _, args := range [][]string{{"--timeout", "soon", "75"}, {"-timeout", "5s", "75"}} {
		if code, stdout, _ := runWaitArgs(e, args...); code != 2 || stdout != "" {
			t.Errorf("wait %q: exit code = %d, stdout = %q, want 2 and nothing", args, code, stdout)
		}
	}
	checkWait(t, e, []string{"--timeout", "-1s", "75"}, 2, "", "bot-sessions wait: --timeout is -1s; give a positive duration\n"+waitUsage+"\n")
}

func TestWaitAllWithoutRecords(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e)
	checkWait(t, e, []string{"--all"}, 1, "found no issue for bot-sessions wait\n", "")
}

func TestWaitWatchesARepeatedSessionOnce(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, withState(session.Session{Issue: 75, Mode: "plan"}, recordState{ready: true}))
	checkWait(t, e, []string{"75", "75"}, 0, "#75 plan session is ready\n", "")
}

func TestWaitNamesTheCurrentMode(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, session.Session{Issue: 75, Mode: "plan"})
	later(t, 250*time.Millisecond, func() {
		_ = e.updateSessions(func(records []session.Session) ([]session.Session, error) {
			records[0].Mode = "build"
			records[0].EndTurn(true)
			return records, nil
		})
	})
	checkWait(t, e, []string{"75", "--timeout", "10s"}, 0, "#75 build session is ready\n", "")
}
