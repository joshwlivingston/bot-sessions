package main

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"
)

// waitRecords records one running session per rec, with a fresh start
// time and a short poll interval.
func waitRecords(t *testing.T, e *env, recs ...sessionRecord) string {
	t.Helper()
	setSessionsDir(t, e)
	e.waitInterval = 10 * time.Millisecond
	root := t.TempDir()
	for _, r := range recs {
		if r.Worktree == "" {
			r.Worktree = filepath.Join(root, r.label())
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
func changeLater(t *testing.T, e *env, n int, after time.Duration, change func(*sessionRecord)) {
	t.Helper()
	later(t, after, func() {
		err := e.updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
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
	changeLater(t, e, n, after, func(r *sessionRecord) { r.Ready = true })
}

// endLater makes the session of issue n stop running after a short delay.
func endLater(t *testing.T, e *env, n int, after time.Duration) {
	t.Helper()
	changeLater(t, e, n, after, func(r *sessionRecord) { r.Started = time.Now().Add(-time.Hour) })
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
	waitRecords(t, e, sessionRecord{Issue: 75, Mode: "plan", Ready: true}, sessionRecord{Issue: 76, Mode: "build"})
	checkWait(t, e, []string{"75", "76", "--timeout", "1s"}, 0, "#75 plan session is ready\n", "")
}

func TestWaitReturnsForFirstReadySession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, sessionRecord{Issue: 75, Mode: "plan"}, sessionRecord{Issue: 76, Mode: "build"})
	readyLater(t, e, 76, 250*time.Millisecond)
	checkWait(t, e, []string{"75", "76", "--timeout", "10s"}, 0, "#76 build session is ready\n", "")
}

func TestWaitAllWaitsForEverySession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, sessionRecord{Issue: 75, Mode: "plan"}, sessionRecord{Issue: 76, Mode: "build"})
	readyLater(t, e, 76, 250*time.Millisecond)
	readyLater(t, e, 75, 1500*time.Millisecond)
	checkWait(t, e, []string{"--all", "75", "76", "--timeout", "10s"}, 0, "#76 build session is ready\n#75 plan session is ready\n", "")
}

func TestWaitWithoutArgumentsWatchesEverySession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, sessionRecord{Issue: 75, Mode: "plan", Ready: true}, sessionRecord{Mode: "draft", Ready: true, Worktree: filepath.Join(t.TempDir(), "draft-1")})
	checkWait(t, e, []string{"-a"}, 0, "#75 plan session is ready\ndraft-1 draft session is ready\n", "")
}

func TestWaitAcceptsDraftLabel(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	root := t.TempDir()
	waitRecords(t, e,
		sessionRecord{Mode: "draft", Worktree: filepath.Join(root, "draft-1")},
		sessionRecord{Mode: "draft", Ready: true, Worktree: filepath.Join(root, "draft-2")})
	checkWait(t, e, []string{"draft-2"}, 0, "draft-2 draft session is ready\n", "")
}

func TestWaitAcceptsRange(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, sessionRecord{Issue: 3, Mode: "plan", Ready: true}, sessionRecord{Issue: 4, Mode: "build", Ready: true}, sessionRecord{Issue: 7, Mode: "plan"})
	code, stdout, stderr := runWaitArgs(e, "3", "4", "--timeout", "1s")
	if code != 0 || stderr != "" {
		t.Fatalf("wait 3 4: exit code = %d, stderr = %q", code, stderr)
	}
	checkWait(t, e, []string{"2:5", "--timeout", "1s"}, 0, stdout, "")
}

func TestWaitFailures(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	ended := time.Now().Add(-time.Hour)
	for _, tc := range []struct {
		name    string
		records []sessionRecord
		args    []string
		stderr  string
	}{
		{"bad argument", []sessionRecord{{Issue: 75, Mode: "plan"}}, []string{"x"},
			"bot-sessions wait: \"x\" is neither an issue number nor a draft label such as draft-1\nusage: " + waitSynopsis + "\n"},
		{"reversed range", []sessionRecord{{Issue: 75, Mode: "plan"}}, []string{"400:395"},
			"bot-sessions wait: \"400:395\" is a range whose FIRST is greater than its LAST\nusage: " + waitSynopsis + "\n"},
		{"range without sessions", []sessionRecord{{Issue: 75, Mode: "plan"}}, []string{"2:5"},
			"bot-sessions wait: \"2:5\" names no recorded session\n"},
		{"negative timeout", []sessionRecord{{Issue: 75, Mode: "plan"}}, []string{"--timeout", "-1s"},
			"bot-sessions wait: --timeout is -1s; give a positive duration\n"},
		{"unknown issue", []sessionRecord{{Issue: 75, Mode: "plan"}}, []string{"75", "9"},
			"bot-sessions wait: #9 has no recorded session\n"},
		{"unknown draft", []sessionRecord{{Issue: 75, Mode: "plan"}}, []string{"draft-3"},
			"bot-sessions wait: draft-3 has no recorded session\n"},
		{"no records", nil, nil,
			"bot-sessions wait: no sessions are recorded\n"},
		{"stopped issue", []sessionRecord{{Issue: 75, Mode: "plan"}, {Issue: 76, Mode: "build", Started: ended}}, []string{"75", "76"},
			"bot-sessions wait: #76 has no running session\n"},
		{"stopped draft", []sessionRecord{{Mode: "draft", Started: ended, Worktree: filepath.Join(t.TempDir(), "draft-1")}}, []string{"draft-1"},
			"bot-sessions wait: draft-1 has no running session\n"},
		{"timeout", []sessionRecord{{Issue: 75, Mode: "plan"}}, []string{"--timeout", "50ms", "75"},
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
	waitRecords(t, e, sessionRecord{Issue: 75, Mode: "plan", Ready: true, Started: time.Now().Add(-time.Hour)})
	checkWait(t, e, []string{"75"}, 0, "#75 plan session is ready\n", "")
}

func TestWaitFailsWhenEverySessionEnds(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, sessionRecord{Issue: 75, Mode: "plan"}, sessionRecord{Issue: 76, Mode: "plan"})
	endLater(t, e, 75, 100*time.Millisecond)
	endLater(t, e, 76, 250*time.Millisecond)
	checkWait(t, e, []string{"75", "76", "--timeout", "10s"}, 1, "", "bot-sessions wait: every session ended before it became ready\n")
}

func TestWaitAllFailsWhenOneSessionEnds(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, sessionRecord{Issue: 75, Mode: "plan"}, sessionRecord{Issue: 76, Mode: "build"})
	endLater(t, e, 76, 250*time.Millisecond)
	checkWait(t, e, []string{"--all", "75", "76", "--timeout", "10s"}, 1, "", "bot-sessions wait: #76 build session ended before it became ready\n")
}

func TestWaitKeepsWaitingWhileOneSessionRuns(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, sessionRecord{Issue: 75, Mode: "plan"}, sessionRecord{Issue: 76, Mode: "build"})
	endLater(t, e, 76, 100*time.Millisecond)
	readyLater(t, e, 75, 750*time.Millisecond)
	checkWait(t, e, []string{"75", "76", "--timeout", "10s"}, 0, "#75 plan session is ready\n", "")
}

func TestWaitFailsWhenRecordIsRemoved(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, sessionRecord{Issue: 75, Mode: "plan"})
	later(t, 250*time.Millisecond, func() {
		e.updateSessions(func([]sessionRecord) ([]sessionRecord, error) { return nil, nil })
	})
	checkWait(t, e, []string{"75", "--timeout", "10s"}, 1, "", "bot-sessions wait: every session ended before it became ready\n")
}

func TestWaitFlagErrorExits1(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, sessionRecord{Issue: 75, Mode: "plan", Ready: true})
	for _, args := range [][]string{{"--timeout", "soon"}, {"-timeout", "5s"}} {
		if code, stdout, _ := runWaitArgs(e, args...); code != 1 || stdout != "" {
			t.Errorf("wait %q: exit code = %d, stdout = %q, want 1 and nothing", args, code, stdout)
		}
	}
}

func TestWaitWatchesARepeatedSessionOnce(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, sessionRecord{Issue: 75, Mode: "plan", Ready: true})
	checkWait(t, e, []string{"--all", "75", "75"}, 0, "#75 plan session is ready\n", "")
}

func TestWaitNamesTheCurrentMode(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	waitRecords(t, e, sessionRecord{Issue: 75, Mode: "plan"})
	later(t, 250*time.Millisecond, func() {
		e.updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
			records[0].Mode, records[0].Ready = "build", true
			return records, nil
		})
	})
	checkWait(t, e, []string{"75", "--timeout", "10s"}, 0, "#75 build session is ready\n", "")
}
