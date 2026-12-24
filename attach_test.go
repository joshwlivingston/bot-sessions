package main

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func TestAttach(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := setSessionsDir(t, e)
	addRecord(t, e, session.Session{Name: "app#12", Issue: 12, Mode: "plan", Worktree: dir + "/issue-12"})
	addRecord(t, e, session.Session{Name: "app#draft-1", Mode: "draft", Worktree: dir + "/draft-1"})
	addRecord(t, e, session.Session{Name: "app#14", Issue: 14, Mode: "build", Worktree: dir + "/issue-14", Error: "boom"})
	for _, tc := range []struct {
		label, stderr, call string
		code                int
	}{
		{"12", "", "attach app#12", 0},
		{"draft-1", "", "attach app#draft-1", 0},
		{"14", "", "attach app#14", 0},
		{"16", "#16 has no running session\n", "", 1},
		{"draft-2", "draft-2 has no running session\n", "", 1},
	} {
		f := fakeRunnerOf(t, e)
		f.calls = nil
		var stdout, stderr bytes.Buffer
		code := e.run([]string{"attach", tc.label}, &stdout, &stderr)
		var want []string
		if tc.call != "" {
			want = []string{tc.call}
		}
		if code != tc.code || stderr.String() != tc.stderr || !slices.Equal(f.calls, want) {
			t.Errorf("attach %s: exit code = %d, stderr = %q, calls %q, want %d, %q and %q", tc.label, code, stderr.String(), f.calls, tc.code, tc.stderr, want)
		}
	}
	for _, args := range [][]string{{}, {"12", "14"}, {"foo"}, {"12:14"}} {
		var stderr bytes.Buffer
		if code := e.run(append([]string{"attach"}, args...), &bytes.Buffer{}, &stderr); code != 2 || !strings.HasSuffix(stderr.String(), "usage: "+attachSynopsis+"\n") {
			t.Errorf("attach %q: exit code = %d, stderr = %q, want 2 and the usage", args, code, stderr.String())
		}
	}
	fakeRunnerOf(t, e).attachErr = errors.New("tmux attach-session: open terminal failed")
	var stderr bytes.Buffer
	if code := e.run([]string{"attach", "012"}, &bytes.Buffer{}, &stderr); code != 1 || stderr.String() != "bot-sessions attach: tmux attach-session: open terminal failed\n" {
		t.Errorf("attach with a failing runner: exit code = %d, stderr = %q, want 1 and the runner's error", code, stderr.String())
	}
}
