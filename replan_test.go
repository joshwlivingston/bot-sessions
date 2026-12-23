package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func runReplanCode(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"replan"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestReplan(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	runningSession(t, e, dir, 14, "build", "feat/x")
	e.fetchChanges = func(*env, string, string, int, time.Time) ([]gh.Change, error) {
		t.Error("fetchChanges ran for a plan session that writes a new plan")
		return []gh.Change{{Kind: "body edited", At: time.Now()}}, nil
	}
	base := strings.TrimSpace(mustGit(t, dir, "rev-parse", "origin/main"))
	if code, _, stderr := runReplanCode(e, "--reason", "The issue changed.", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	argv := (*argvs)[0]
	i := slices.Index(argv, "--prompt-file")
	if i < 0 {
		t.Fatalf("tab command = %q, want --prompt-file", argv)
	}
	if got, want := readFile(t, argv[i+1]), "plan 14\n\nReason for going back: The issue changed."; got != want {
		t.Errorf("prompt = %q, want %q", got, want)
	}
	if got, want := strings.Join(argv, " "), "--issue 14 --mode plan --prompt-file "+argv[i+1]+" --replace --fresh "+base+" -- "; !strings.Contains(got, want) {
		t.Errorf("tab command = %q, want it to hold %q", got, want)
	}
}

func TestReplanNeedsNumbers(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeReview(t, e, nil, nil, nil)
	runningSession(t, e, dir, 14, "build", "feat/x")
	for _, args := range [][]string{nil, {"--all"}} {
		code, stdout, stderr := runReplanCode(e, args...)
		if code != 2 || stdout != "" || stderr == "" {
			t.Errorf("%q: exit code = %d, stdout = %q, stderr = %q, want 2 and an error", args, code, stdout, stderr)
		}
	}
	if len(*argvs) != 0 {
		t.Errorf("replan opened tabs: %q", *argvs)
	}
}

func TestReplanAgent(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	tabs := fakeReview(t, e, nil, nil, nil)
	runningSession(t, e, e.dir, 14, "build", "feat/x")
	if _, err := e.updateRecord(worktreeOf(t, e, 14), func(r *session.Session) { r.Agent = "codex" }); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		flags []string
		want  string
	}{{nil, "claude"}, {[]string{"--keep-agent"}, "codex"}, {[]string{"--agent", "claude"}, "claude"}} {
		*tabs = nil
		if code, _, stderr := runReplanCode(e, append([]string{"14"}, tc.flags...)...); code != 0 || len(*tabs) != 1 || !slices.Contains((*tabs)[0], tc.want) {
			t.Fatalf("tabs %q, stderr %q", *tabs, stderr)
		}
	}
}
