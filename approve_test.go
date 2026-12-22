package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func runApproveCode(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"approve"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// approveRepo records a plan session for each issue in plans and a build
// session for 12.
func approveRepo(t *testing.T, plans ...int) string {
	t.Helper()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	addRecord(t, e, session.Session{Issue: 12, Mode: "build", Worktree: worktreeOf(t, e, 12)})
	for _, n := range plans {
		addRecord(t, e, session.Session{Issue: n, Mode: "plan", Worktree: worktreeOf(t, e, n)})
	}
	return dir
}

func hashObject(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("git", "hash-object", "--no-filters", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func planFiles(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, "plans"))
	if err != nil {
		t.Fatal(err)
	}
	// Each test that writes a plan form checks it on its own.
	var names []string
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".json" {
			names = append(names, e.Name())
		}
	}
	return strings.Join(names, ", ")
}

func TestApprove(t *testing.T) {
	t.Parallel()
	dir := approveRepo(t, 14, 16)
	e := testEnv(t, dir)
	draft14 := filepath.Join(dir, "plans", "14.draft.md")
	draft16 := filepath.Join(dir, "plans", "16.draft.md")
	writeRendered(t, dir, 14, draftFile(14), "Step one")
	writeRendered(t, dir, 16, draftFile(16), "Plan")
	code, stdout, stderr := runApproveCode(e, "14", "16")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	h14, h16 := hashObject(t, draft14), hashObject(t, draft16)
	want := "approved #14; next: bot-sessions 14\napproved #16; next: bot-sessions 16\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	for n, h := range map[string]string{"14": h14, "16": h16} {
		got, err := os.ReadFile(filepath.Join(dir, "plans", n+".approved"))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != h+"\n" {
			t.Errorf("%s.approved = %q, want %q", n, got, h+"\n")
		}
	}
	if got, want := planFiles(t, dir), "12.md, 14.approved, 14.draft.md, 16.approved, 16.draft.md"; got != want {
		t.Errorf("plan files = %q, want %q", got, want)
	}
}

func TestApproveAll(t *testing.T) {
	t.Parallel()
	dir := approveRepo(t, 14)
	e := testEnv(t, dir)
	writeFile(t, filepath.Join(dir, "plans", "12.draft.md"), "# Plan\n")
	writeRendered(t, dir, 14, draftFile(14), "Plan")
	code, stdout, stderr := runApproveCode(e, "--all")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "approved #14; next: bot-sessions 14\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if got, want := planFiles(t, dir), "12.draft.md, 12.md, 14.approved, 14.draft.md"; got != want {
		t.Errorf("plan files = %q, want %q", got, want)
	}
}

func TestApproveLeavesFiles(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no recorded plan session", []string{"12", "18"}, "#12 has no recorded plan session\n#18 has no recorded plan session\n"},
		{"no draft", []string{"14"}, "#14's plan session has shown no plan yet: plans/14.draft.md is missing\n"},
		{"no plan session for all", []string{"--all"}, "no plan session is recorded\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var dir string
			if tt.args[0] == "--all" {
				dir = approveRepo(t)
			} else {
				dir = approveRepo(t, 14)
			}
			e := testEnv(t, dir)
			writeFile(t, filepath.Join(dir, "plans", "12.draft.md"), "# Plan\n")
			code, stdout, stderr := runApproveCode(e, tt.args...)
			if code != 0 || stdout != tt.want {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, tt.want)
			}
			if got, want := planFiles(t, dir), "12.draft.md, 12.md"; got != want {
				t.Errorf("plan files = %q, want %q", got, want)
			}
		})
	}
}

func TestApproveSavedPlan(t *testing.T) {
	t.Parallel()
	dir := approveRepo(t, 14)
	e := testEnv(t, dir)
	writeFile(t, filepath.Join(dir, "plans", "14.md"), "# Plan\n")
	code, stdout, stderr := runApproveCode(e, "14")
	if want := "#14's plan is already saved in plans/14.md; next: bot-sessions 14\n"; code != 0 || stdout != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if got, want := planFiles(t, dir), "12.md, 14.md"; got != want {
		t.Errorf("plan files = %q, want %q", got, want)
	}
}

func TestApproveRejectsArguments(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for args, want := range map[string]string{
		"395:":     "bot-sessions approve: \"395:\" is not a range FIRST:LAST of two positive issue numbers\nusage: bot-sessions approve (--all | N...)\n",
		"--mode x": "bot-sessions approve: unknown flag: --mode\nUsage:\n",
	} {
		code, _, stderr := runApproveCode(e, strings.Fields(args)...)
		if code != 2 || !strings.HasPrefix(stderr, want) {
			t.Errorf("approve %s: exit code = %d, stderr = %q, want 2 and %q", args, code, stderr, want)
		}
	}
}

func TestApproveHelp(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	code, stdout, stderr := runApproveCode(e, "-h")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q, want 0 and none", code, stderr)
	}
	assertGolden(t, "help-approve", stdout)
}

func TestPlanReady(t *testing.T) {
	t.Parallel()
	changed := time.Now().Add(-time.Hour)
	tests := []struct {
		name  string
		setup func(t *testing.T, dir string)
		want  bool
		stale bool
	}{
		{"nothing", func(t *testing.T, dir string) {}, false, false},
		{"approved", func(t *testing.T, dir string) { writeApprovedDraft(t, dir, 14) }, true, false},
		{"approved before the issue changed", func(t *testing.T, dir string) {
			writeApprovedDraft(t, dir, 14)
			setTime(t, filepath.Join(dir, "plans", "14.approved"), changed.Add(-time.Minute))
		}, false, true},
		{"draft edited after approval", func(t *testing.T, dir string) {
			writeApprovedDraft(t, dir, 14)
			writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan, revised\n")
		}, false, false},
		{"unapproved draft", func(t *testing.T, dir string) {
			writeRendered(t, dir, 14, draftFile(14), "Plan")
		}, false, false},
		{"saved", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "plans", "14.md"), "# Plan\n")
		}, true, false},
		{"saved before the issue changed", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "plans", "14.md"), "# Plan\n")
			setTime(t, filepath.Join(dir, "plans", "14.md"), changed.Add(-time.Minute))
		}, false, true},
		{"saved with a draft beside it", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "plans", "14.md"), "# Plan\n")
			writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan, revised\n")
		}, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// hashObject runs git in the working directory.
			dir := newRepo(t)
			if err := os.MkdirAll(filepath.Join(dir, "plans"), 0o755); err != nil {
				t.Fatal(err)
			}
			tt.setup(t, dir)
			if got, stale, err := planReady(dir, 14, changed); err != nil || got != tt.want || stale != tt.stale {
				t.Errorf("planReady = %v, %v, %v, want %v, %v", got, stale, err, tt.want, tt.stale)
			}
		})
	}
}

func setTime(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func TestApproveRecordedPlanWithoutGitHub(t *testing.T) {
	t.Parallel()
	dir := approveRepo(t, 14)
	e := testEnv(t, dir)
	writeRendered(t, dir, 14, draftFile(14), "Plan")
	calls := setPRs(t, e, nil, errors.New("gh is offline"))
	code, stdout, stderr := runApproveCode(e, "14", "20")
	if want := "approved #14; next: bot-sessions 14\n"; code != 1 || stdout != want || stderr != "bot-sessions approve: gh is offline\n" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q; want 1, %q and the lookup error", code, stdout, stderr, want)
	}
	if want := [][]int{{20}}; !slices.EqualFunc(*calls, want, slices.Equal) {
		t.Errorf("lookups = %v, want %v", *calls, want)
	}
}

func TestApproveRefusesUnrenderedDraft(t *testing.T) {
	t.Parallel()
	const again = "run bot-sessions render-plan 14"
	tests := []struct {
		name  string
		setup func(t *testing.T, dir string)
		want  string
	}{
		{"hand-written draft", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan\n")
		}, "#14 stays unapproved: plans/14.json is missing; write the plan form there and " + again + "\n"},
		{"draft edited after rendering", func(t *testing.T, dir string) {
			writeRendered(t, dir, 14, draftFile(14), "Plan")
			writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan, edited\n")
		}, "#14 stays unapproved: plans/14.draft.md differs from the rendering of plans/14.json; " + again + "\n"},
		{"form edited after rendering", func(t *testing.T, dir string) {
			writeRendered(t, dir, 14, draftFile(14), "Plan")
			writeFile(t, filepath.Join(dir, "plans", "14.json"), planForm("Other"))
		}, "#14 stays unapproved: plans/14.draft.md differs from the rendering of plans/14.json; " + again + "\n"},
		{"invalid form", func(t *testing.T, dir string) {
			writeRendered(t, dir, 14, draftFile(14), "Plan")
			writeFile(t, filepath.Join(dir, "plans", "14.json"), `{"branch": "feat/x"}`)
		}, "#14 stays unapproved: plans/14.json is invalid; fix it and " + again + ":\nsteps: add at least one step\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := approveRepo(t, 14)
			e := testEnv(t, dir)
			tt.setup(t, dir)
			code, stdout, stderr := runApproveCode(e, "14")
			if code != 0 || stdout != tt.want {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, tt.want)
			}
			if got, want := planFiles(t, dir), "12.md, 14.draft.md"; got != want {
				t.Errorf("plan files = %q, want %q", got, want)
			}
		})
	}
}
