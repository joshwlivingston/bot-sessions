package main

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
)

// fillSearchCopy fills the copy with issues #1 to #3 and pull requests #4
// and #5.
func fillSearchCopy(t *testing.T, e *env) {
	t.Helper()
	parent := ref(1, "OPEN")
	fillCopy(t, e, infoRepo,
		ghcopy.Item{Number: 1, State: "OPEN", Title: "Read the local copy", SubIssues: []gh.IssueRef{ref(2, "OPEN")},
			Comments: []gh.ItemComment{{Author: "ann", Body: "Mentions a widget."}}},
		ghcopy.Item{Number: 2, State: "OPEN", Title: "Other", Body: "Local text.", Labels: []string{"bot-sessions"}, Parent: &parent},
		ghcopy.Item{Number: 3, State: "CLOSED", Title: "Local copy cleanup", BlockedBy: []gh.IssueRef{ref(1, "OPEN"), refIn("o/lib", 4, "OPEN")}},
		ghcopy.Item{Number: 4, IsPR: true, State: "OPEN", Title: "feat: local copy", Closes: []gh.IssueRef{ref(1, "OPEN")}},
		ghcopy.Item{Number: 5, IsPR: true, State: "MERGED", Title: "fix: other"},
	)
}

func runSearch(t *testing.T, e *env, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"search"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestSearch(t *testing.T) {
	t.Parallel()
	e, _ := localStatusEnv(t, "https://github.com/o/r.git")
	fillSearchCopy(t, e)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"title", []string{"COPY"}, "#3 CLOSED Local copy cleanup\n  Blocked by: #1 OPEN, o/lib#4 OPEN\n#1 OPEN Read the local copy\n  Sub-issues: #2 OPEN\n"},
		{"comment only", []string{"widget"}, "#1 OPEN Read the local copy\n  Sub-issues: #2 OPEN\n"},
		{"two keywords", []string{"local", "widget"}, "#1 OPEN Read the local copy\n  Sub-issues: #2 OPEN\n"},
		{"open", []string{"--state", "open", "local"}, "#2 OPEN Other\n  Parent: #1 OPEN\n#1 OPEN Read the local copy\n  Sub-issues: #2 OPEN\n"},
		{"without a label", []string{"--state", "open", "--no-label", "bot-sessions"}, "#1 OPEN Read the local copy\n  Sub-issues: #2 OPEN\n"},
		{"pull requests", []string{"--prs"}, "#5 MERGED fix: other\n#4 OPEN feat: local copy\n  Closes: #1 OPEN\n"},
	} {
		code, stdout, stderr := runSearch(t, e, tc.args...)
		if code != 0 || stdout != tc.want || stderr != "" {
			t.Errorf("%s: search %v = %d, %q, %q, want 0 and %q", tc.name, tc.args, code, stdout, stderr, tc.want)
		}
	}
	if code, stdout, stderr := runSearch(t, e, "nothing"); code != 0 || stdout != "" || stderr != "bot-sessions search: found no issue\n" {
		t.Errorf("search nothing = %d, %q, %q", code, stdout, stderr)
	}
	want := "bot-sessions search: --state: \"shut\" is not open, closed or all\nusage: " + searchUsage + "\n"
	if code, stdout, stderr := runSearch(t, e, "--state", "shut"); code != 2 || stdout != "" || stderr != want {
		t.Errorf("search --state shut = %d, %q, %q, want 2 and %q", code, stdout, stderr, want)
	}
}

func TestSearchStartsNoProgram(t *testing.T) {
	t.Parallel()
	e, _ := localStatusEnv(t, "https://github.com/o/r.git")
	fillSearchCopy(t, e)
	var gitCalls [][]string
	e.git.Command = func(_ context.Context, _ string, args ...string) *exec.Cmd {
		gitCalls = append(gitCalls, args)
		return helperCommand("stderr", "tests run no git")
	}
	failGitHub(t, e)
	e.runGh = func(_ *env, args ...string) ([]byte, error) {
		t.Errorf("ran gh %v", args)
		return nil, errors.New("tests run no gh")
	}
	e.lookPath = func(file string) (string, error) {
		t.Errorf("looked up %s", file)
		return "", errors.New("tests look up no program")
	}
	if code, stdout, stderr := runSearch(t, e, "local"); code != 0 || stdout == "" {
		t.Errorf("search local = %d, %q, %q", code, stdout, stderr)
	}
	if len(gitCalls) > 0 {
		t.Errorf("ran git %q", gitCalls)
	}
	// The control: a command that reads git runs it through the same stub.
	e.localOnly = false
	if _, err := e.mainWorktree(e.dir); err == nil || len(gitCalls) == 0 {
		t.Errorf("mainWorktree without localOnly = %v after %d git calls, want a failure through the stub", err, len(gitCalls))
	}
}
