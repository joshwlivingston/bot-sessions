package main

import (
	"bytes"
	"path/filepath"
	"testing"
)

func runPlanCode(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"plan"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestPlan(t *testing.T) {
	dir := newStartRepo(t)
	argvs := fakeStart(t, "windows")
	code, stdout, stderr := runPlanCode("12", "14", "12")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "plan 12, plan 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	repo := filepath.Base(dir)
	if want := "started " + repo + "/12 (plan): plan 12\nstarted " + repo + "/14 (plan): plan 14\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	for _, n := range []int{12, 14} {
		if registered, err := worktreeRegistered(dir, worktreeOf(t, n)); err != nil || !registered {
			t.Errorf("worktree for %d: registered = %v, %v, want true", n, registered, err)
		}
	}
}

func TestPlanKeepsApprovedDraft(t *testing.T) {
	dir := newStartRepo(t)
	writeApprovedDraft(t, dir, 14)
	fakeStart(t, "windows")
	if code, _, stderr := runPlanCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := planFiles(t, dir), "12.md, 14.approved, 14.draft.md"; got != want {
		t.Errorf("plan files = %q, want %q", got, want)
	}
}

func TestPlanRecordedSession(t *testing.T) {
	newStartRepo(t)
	wt := worktreeOf(t, 14)
	addRecord(t, sessionRecord{Issue: 14, Mode: "build", Worktree: wt})
	argvs := fakeStart(t, "windows")
	code, _, stderr := runPlanCode("14")
	if want := "bot-sessions plan: issue 14 already has a build session in " + wt + "; end it or run bot-sessions prune\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
}

func TestPlanRejectsArguments(t *testing.T) {
	const usage = "usage: bot-sessions plan N...\n" + numbersHelp + "\n"
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no numbers", nil, "bot-sessions plan: name at least one issue or pull request number\n" + usage},
		{"word", []string{"abc"}, "bot-sessions plan: \"abc\" is not an issue or pull request number\n"},
		{"zero", []string{"0"}, "bot-sessions plan: \"0\" is not an issue or pull request number\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if code, stdout, stderr := runPlanCode(tt.args...); code != 2 || stdout != "" || stderr != tt.want {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 2, empty and %q", code, stdout, stderr, tt.want)
			}
		})
	}
}
