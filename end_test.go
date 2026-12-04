package main

import (
	"bytes"
	"os"
	"testing"
	"time"
)

func runEndCode(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"end"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestEnd(t *testing.T) {
	newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("12", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	ended, _ := startHelper(t, "sleep")
	kept, _ := startHelper(t, "sleep")
	setWrapper(t, worktreeOf(t, 14), ended, time.Now())
	setWrapper(t, worktreeOf(t, 12), kept, time.Now())

	code, stdout, stderr := runEndCode(t, "14", "16", "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "closing the plan session for #14\nremoved " + worktreeOf(t, 14) + "\n#16 has no recorded session\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if processAlive(ended, time.Time{}) {
		t.Error("the session for 14 still runs")
	}
	if !processAlive(kept, time.Time{}) {
		t.Error("the session for 12 ended")
	}
	if _, err := os.Stat(worktreeOf(t, 12)); err != nil {
		t.Errorf("the worktree for 12 is gone: %v", err)
	}
	if records, err := loadSessions(); err != nil || len(records) != 1 || records[0].Issue != 12 {
		t.Errorf("records = %+v, %v, want only issue 12", records, err)
	}
}

func TestEndRejectsArguments(t *testing.T) {
	for args, want := range map[string]string{
		"":    "bot-sessions end: name at least one issue number\nusage: bot-sessions end N...\n",
		"abc": "bot-sessions end: \"abc\" is not an issue number\n",
	} {
		var argv []string
		if args != "" {
			argv = []string{args}
		}
		if code, _, stderr := runEndCode(t, argv...); code != 2 || stderr != want {
			t.Errorf("end %q: exit code = %d, stderr = %q, want 2 and %q", args, code, stderr, want)
		}
	}
}
