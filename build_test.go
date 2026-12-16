package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

func runBuildCode(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"build"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestBuild(t *testing.T) {
	t.Parallel()
	e, dir, _, argvs := continuePlans(t, []int{14, 16}, nil)
	drafts := map[string]string{"14": "# Plan\r\n\r\n- Step one\r\n", "16": "# Plan\n"}
	for n, body := range drafts {
		writeFile(t, filepath.Join(dir, "plans", n+".draft.md"), body)
	}
	setRangeIssues(t, e, 14, 16)
	code, stdout, stderr := runBuildCode(e, "14", "15:16")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "approved #14\napproved #16\n"; !strings.HasPrefix(stdout, want) || strings.Contains(stdout, "next:") {
		t.Errorf("stdout = %q, want it to start with %q and leave out next:", stdout, want)
	}
	if got, want := prompts(*argvs), "build 14, build 16"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	for n, body := range drafts {
		if got, err := os.ReadFile(filepath.Join(dir, "plans", n+".md")); err != nil || string(got) != body {
			t.Errorf("plans/%s.md = %q, %v, want %q", n, got, err, body)
		}
	}
	if got, want := planFiles(t, dir), "14.md, 16.md"; got != want {
		t.Errorf("plan files = %q, want %q", got, want)
	}
}

func TestBuildAll(t *testing.T) {
	t.Parallel()
	e, dir, _, argvs := continuePlans(t, []int{14, 16}, nil)
	writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan\n")
	code, stdout, stderr := runBuildCode(e, "--all")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q, stdout:\n%s", got, want, stdout)
	}
	if got, want := recordedModes(t, e), "16 plan, 14 build"; got != want {
		t.Errorf("records = %q, want %q", got, want)
	}
}

func TestBuildHandsOffInsidePlanSession(t *testing.T) {
	e, dir, pids, argvs := continuePlans(t, []int{14}, nil)
	writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan\n")
	wt := worktreeOf(t, e, 14)
	t.Setenv(worktreeEnv, wt)
	code, stdout, stderr := runBuildCode(e, "14")
	if want := "approved #14\nthe plan session for #14 closes after this turn when it is ready, and then bot-sessions continue 14 runs in its tab\n"; code != 0 || stdout != want || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and none", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
	if !runner.Alive(pids[14], time.Time{}) {
		t.Error("the plan session was ended")
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("the plan worktree is gone: %v", err)
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || !slices.Equal(records[0].Next, []string{"continue", "14"}) || records[0].HandOff {
		t.Fatalf("records = %+v, want the plan session with continue 14 as its next command", records)
	}

	// The wrapper runs the next command after the turn ends, outside the
	// session.
	os.Unsetenv(worktreeEnv)
	if _, err := e.updateRecord(wt, func(r *sessionRecord) { r.HandOff = true }); err != nil {
		t.Fatal(err)
	}
	next, err := e.takeNext(wt)
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := e.run(next, &out, &errOut); code != 0 {
		t.Fatalf("%q: exit code = %d, stderr:\n%s", next, code, errOut.String())
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

func TestBuildLeavesFiles(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no recorded plan session", []string{"18"}, "#18 has no recorded plan session\n"},
		{"no draft", []string{"14"}, "#14's plan session has shown no plan yet: plans/14.draft.md is missing\n#14 is still planning: plans/14.md is missing\nno plan session is ready to continue\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, dir, _, argvs := continuePlans(t, []int{14}, nil)
			code, stdout, stderr := runBuildCode(e, tt.args...)
			if code != 0 || stdout != tt.want {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, tt.want)
			}
			if got := prompts(*argvs); got != "" {
				t.Errorf("prompts = %q, want none", got)
			}
			if _, err := os.Stat(filepath.Join(dir, "plans")); err == nil {
				if got := planFiles(t, dir); got != "" {
					t.Errorf("plan files = %q, want none", got)
				}
			}
		})
	}
}

func TestBuildSavedPlan(t *testing.T) {
	t.Parallel()
	e, dir, _, argvs := continuePlans(t, []int{14}, []int{14})
	code, stdout, stderr := runBuildCode(e, "14")
	want := "#14's plan is already saved in plans/14.md\nclosing the plan session for #14\nremoved " + worktreeOf(t, e, 14) + "\n" +
		"started " + filepath.Base(dir) + "/14 (build): build 14\n"
	if code != 0 || stdout != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

func TestBuildRejectsArguments(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for args, want := range map[string]string{
		"395:": "bot-sessions build: \"395:\" is not a range FIRST:LAST of two positive issue numbers\nusage: bot-sessions build (--all | N...)\n",
	} {
		code, _, stderr := runBuildCode(e, strings.Fields(args)...)
		if code != 2 || !strings.HasPrefix(stderr, want) {
			t.Errorf("build %s: exit code = %d, stderr = %q, want 2 and %q", args, code, stderr, want)
		}
	}
}

func TestBuildRecordedPlanWithoutGitHub(t *testing.T) {
	t.Parallel()
	e, dir, _, argvs := continuePlans(t, []int{14}, nil)
	writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan\n")
	setPRs(t, e, nil, errors.New("gh is offline"))
	code, stdout, stderr := runBuildCode(e, "14", "20")
	if code != 1 || !strings.HasPrefix(stdout, "approved #14\n") || stderr != "bot-sessions build: gh is offline\n" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q; want 1, #14 approved and the lookup error", code, stdout, stderr)
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

func TestBuildInsideWorktreeKeepsSessionAfterLookupError(t *testing.T) {
	t.Parallel()
	e, dir, _, argvs := continuePlans(t, []int{14}, nil)
	writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan\n")
	wt := worktreeOf(t, e, 14)
	mustGit(t, wt, "checkout", "-q", "-b", "feat/x")
	setPRs(t, e, nil, errors.New("gh is offline"))
	e.moveTo(wt)
	code, _, stderr := runBuildCode(e, "14", "20")
	if code != 1 || !strings.Contains(stderr, "gh is offline") || !strings.HasSuffix(stderr, "#14's session stays open, so these errors stay readable; run the command again for #14\n") {
		t.Errorf("exit code = %d, stderr = %q, want 1, the lookup error and #14 kept open", code, stderr)
	}
	if len(*argvs) != 0 {
		t.Errorf("build opened tabs: %q", *argvs)
	}
}
