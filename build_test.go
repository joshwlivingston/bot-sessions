package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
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

func runContinueCode(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"continue"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// continuePlans starts plan sessions for each issue, each with a running
// wrapper, and saves a plan for each issue in saved. newStartRepo saves the
// plan for 12.
func continuePlans(t *testing.T, issues, saved []int) (*env, string, map[int]int, *[][]string) {
	t.Helper()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	var args []string
	for _, n := range issues {
		args = append(args, strconv.Itoa(n))
	}
	if code, _, stderr := runPlanCode(e, args...); code != 0 {
		t.Fatalf("plan: exit code = %d, stderr:\n%s", code, stderr)
	}
	*argvs = nil
	pids := map[int]int{}
	for _, n := range issues {
		pids[n], _ = startHelper(t, "sleep")
		setWrapper(t, e, worktreeOf(t, e, n), pids[n], time.Now())
	}
	if !slices.Contains(saved, 12) {
		if err := os.Remove(filepath.Join(dir, "plans", "12.md")); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range saved {
		writeFile(t, filepath.Join(dir, "plans", strconv.Itoa(n)+".md"), "# Plan\n")
	}
	return e, dir, pids, argvs
}

func recordedModes(t *testing.T, e *env) string {
	t.Helper()
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	var modes []string
	for _, r := range records {
		modes = append(modes, strconv.Itoa(r.Issue)+" "+r.Mode)
	}
	return strings.Join(modes, ", ")
}

func TestContinueAll(t *testing.T) {
	t.Parallel()
	e, dir, pids, argvs := continuePlans(t, []int{14, 16}, []int{14, 16})
	code, stdout, stderr := runContinueCode(e, "--all")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	repo := filepath.Base(dir)
	want := "closing the plan session for #14\nremoved " + worktreeOf(t, e, 14) + "\n" +
		"closing the plan session for #16\nremoved " + worktreeOf(t, e, 16) + "\n" +
		"started " + repo + "/14 (build): build 14\nstarted " + repo + "/16 (build): build 16\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	for n, pid := range pids {
		if runner.Alive(pid, time.Time{}) {
			t.Errorf("the plan session for %d still runs", n)
		}
	}
	if got, want := prompts(*argvs), "build 14, build 16"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	if got, want := recordedModes(t, e), "14 build, 16 build"; got != want {
		t.Errorf("records = %q, want %q", got, want)
	}
}

func TestContinueNamedIssue(t *testing.T) {
	t.Parallel()
	e, _, pids, argvs := continuePlans(t, []int{14, 16}, []int{14, 16})
	if code, _, stderr := runContinueCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	if !runner.Alive(pids[16], time.Time{}) {
		t.Error("the plan session for 16 ended")
	}
	if got, want := recordedModes(t, e), "16 plan, 14 build"; got != want {
		t.Errorf("records = %q, want %q", got, want)
	}
}

func TestContinueNamedRange(t *testing.T) {
	t.Parallel()
	e, _, pids, argvs := continuePlans(t, []int{14, 16}, []int{14, 16})
	setRangeIssues(t, e, 14, 16)
	if code, _, stderr := runContinueCode(e, "13:15"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	if !runner.Alive(pids[16], time.Time{}) {
		t.Error("the plan session for 16 ended")
	}
}

func TestContinueByPullRequest(t *testing.T) {
	t.Parallel()
	e, _, _, argvs := continuePlans(t, []int{14, 16}, []int{14, 16})
	calls := setPRs(t, e, map[int][]int{20: {14}}, nil)
	code, stdout, stderr := runContinueCode(e, "20")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !strings.HasPrefix(stdout, "PR #20 closes #14\n") {
		t.Errorf("stdout = %q, want the pull request's issues first", stdout)
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	if want := [][]int{{20}}; !slices.EqualFunc(*calls, want, slices.Equal) {
		t.Errorf("lookups = %v, want %v", *calls, want)
	}
}

func TestContinueLookupFails(t *testing.T) {
	t.Parallel()
	e, _, _, argvs := continuePlans(t, []int{14, 16}, []int{14, 16})
	setPRs(t, e, nil, errors.New("gh api graphql: exit status 1: Bad credentials"))
	code, _, stderr := runContinueCode(e, "20", "14")
	if want := "bot-sessions continue: gh api graphql: exit status 1: Bad credentials\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

func TestContinueLeavesPlanningSessions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		changed time.Duration
		want    string
	}{
		{"missing plan", -time.Hour, "#16 is still planning: plans/16.md is missing\n"},
		{"stale plan", time.Hour, "#14 is still planning: its plan is older than the issue's last change\n#16 is still planning: plans/16.md is missing\nno plan session is ready to continue\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, _, pids, argvs := continuePlans(t, []int{14, 16}, []int{14})
			setChanged(t, e, time.Now().Add(tt.changed), nil)
			code, stdout, stderr := runContinueCode(e, "--all")
			if code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			if !strings.HasPrefix(stdout, tt.want) {
				t.Errorf("stdout = %q, want it to start with %q", stdout, tt.want)
			}
			if !runner.Alive(pids[16], time.Time{}) {
				t.Error("the plan session for 16 ended")
			}
			wantPrompts := "build 14"
			if tt.changed > 0 {
				wantPrompts = ""
				if !runner.Alive(pids[14], time.Time{}) {
					t.Error("the plan session for 14 ended")
				}
			}
			if got := prompts(*argvs); got != wantPrompts {
				t.Errorf("prompts = %q, want %q", got, wantPrompts)
			}
		})
	}
}

func TestContinueNothingReady(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	code, stdout, stderr := runContinueCode(e, "--all")
	if want := "no plan session is ready to continue\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and none", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
}

func TestContinueSkipsBuildAndClosingSessions(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	writeFile(t, filepath.Join(dir, "plans", "14.md"), "# Plan\n")
	addRecord(t, e, sessionRecord{Issue: 12, Mode: "build", Worktree: worktreeOf(t, e, 12)})
	addRecord(t, e, sessionRecord{Issue: 14, Mode: "plan", Worktree: worktreeOf(t, e, 14), ClosingPID: os.Getpid(), ClosingStarted: time.Now()})
	addRecord(t, e, sessionRecord{Issue: 18, Mode: "execute", Worktree: worktreeOf(t, e, 18)})
	for _, args := range [][]string{{"--all"}, {"12", "14", "18"}} {
		code, stdout, stderr := runContinueCode(e, args...)
		want := "no plan session is ready to continue\n"
		if args[0] != "--all" {
			want = "#12 has a build session\n#14's plan session is closing\n#18 has no recorded plan session\n" + want
		}
		if code != 0 || stdout != want {
			t.Errorf("%v: exit code = %d, stdout = %q, stderr = %q, want 0 and %q", args, code, stdout, stderr, want)
		}
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
	if got, want := recordedModes(t, e), "12 build, 14 plan, 18 execute"; got != want {
		t.Errorf("records = %q, want %q", got, want)
	}
}

func TestContinueSkipsPlanSessionElsewhere(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	elsewhere := t.TempDir()
	addRecord(t, e, sessionRecord{Issue: 12, Mode: "plan", Worktree: elsewhere})
	code, stdout, stderr := runContinueCode(e, "--all")
	want := "#12's plan session runs in " + elsewhere + " instead of " + worktreeOf(t, e, 12) + "; end it, then run bot-sessions start 12\nno plan session is ready to continue\n"
	if code != 0 || stdout != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
}

func TestContinueKeepsPlanSession(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		setup   func(t *testing.T, e *env, wt string)
		wantErr string
	}{
		{"inside the plan worktree", func(t *testing.T, e *env, wt string) {
			e.moveTo(wt)
		}, "bot-sessions continue: run bot-sessions continue outside <wt>, because starting the build session for #14 ends the plan session there\n"},
		{"removal declined", func(t *testing.T, e *env, wt string) {
			writeFile(t, filepath.Join(wt, "notes.txt"), "draft\n")
			setStdin(e, "n\n")
		}, "bot-sessions continue: <wt> stays, so the build session for #14 can't start there\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, _, pids, argvs := continuePlans(t, []int{14}, []int{14})
			wt := worktreeOf(t, e, 14)
			tt.setup(t, e, wt)
			code, _, stderr := runContinueCode(e, "--all")
			if want := strings.ReplaceAll(tt.wantErr, "<wt>", wt); code != 1 || stderr != want {
				t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
			}
			if !runner.Alive(pids[14], time.Time{}) {
				t.Error("the plan session was ended")
			}
			if _, err := os.Stat(wt); err != nil {
				t.Errorf("the plan worktree is gone: %v", err)
			}
			if len(*argvs) != 0 {
				t.Errorf("commands = %q, want none", *argvs)
			}
		})
	}
}

func TestContinueRejectsArguments(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for args, want := range map[string]string{
		"395:":     "bot-sessions continue: \"395:\" is not a range FIRST:LAST of two positive issue numbers\n" + continueUsage + "\n",
		"--mode x": "bot-sessions continue: unknown flag: --mode\nUsage:\n",
	} {
		code, _, stderr := runContinueCode(e, strings.Fields(args)...)
		if code != 2 || !strings.HasPrefix(stderr, want) {
			t.Errorf("continue %s: exit code = %d, stderr = %q, want 2 and %q", args, code, stderr, want)
		}
	}
}

func TestContinueHelp(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	code, stdout, stderr := runContinueCode(e, "-h")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q, want 0 and none", code, stderr)
	}
	assertGolden(t, "help-continue", stdout)
}

func TestContinueSavesApprovedDraft(t *testing.T) {
	t.Parallel()
	e, dir, _, argvs := continuePlans(t, []int{14}, nil)
	draft := filepath.Join(dir, "plans", "14.draft.md")
	writeFile(t, draft, "# Plan\r\n\r\n- Step one\r\n")
	if code, _, stderr := runApproveCode(e, "14"); code != 0 {
		t.Fatalf("approve: exit code = %d, stderr:\n%s", code, stderr)
	}
	approved, err := os.Stat(filepath.Join(dir, "plans", "14.approved"))
	if err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runContinueCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	plan := filepath.Join(dir, "plans", "14.md")
	if got, err := os.ReadFile(plan); err != nil || string(got) != "# Plan\r\n\r\n- Step one\r\n" {
		t.Errorf("plans/14.md = %q, %v, want the draft's bytes", got, err)
	}
	if info, err := os.Stat(plan); err != nil || !info.ModTime().Equal(approved.ModTime()) {
		t.Errorf("plans/14.md's time = %v, %v, want the approval's time %v", info.ModTime(), err, approved.ModTime())
	}
	if got, want := planFiles(t, dir), "14.md"; got != want {
		t.Errorf("plan files = %q, want %q", got, want)
	}
}

func TestContinueKeepsUnsavedApproval(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		edit    bool
		changed time.Duration
		want    string
		files   string
	}{
		{"draft edited after approval", true, -time.Hour, "#14's plan changed after approval; run bot-sessions approve 14 again\n#14 is still planning: plans/14.md is missing\n", "14.approved, 14.draft.md"},
		{"issue changed after approval", false, time.Hour, "#14 is still planning: its plan is older than the issue's last change\n", "14.md"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, dir, pids, argvs := continuePlans(t, []int{14}, nil)
			draft := filepath.Join(dir, "plans", "14.draft.md")
			writeFile(t, draft, "# Plan\n")
			if code, _, stderr := runApproveCode(e, "14"); code != 0 {
				t.Fatalf("approve: exit code = %d, stderr:\n%s", code, stderr)
			}
			if tt.edit {
				writeFile(t, draft, "# Plan, revised\n")
			}
			setChanged(t, e, time.Now().Add(tt.changed), nil)
			code, stdout, stderr := runContinueCode(e, "14")
			if code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			if !strings.HasPrefix(stdout, tt.want) {
				t.Errorf("stdout = %q, want it to start with %q", stdout, tt.want)
			}
			if got := planFiles(t, dir); got != tt.files {
				t.Errorf("plan files = %q, want %q", got, tt.files)
			}
			if len(*argvs) != 0 || !runner.Alive(pids[14], time.Time{}) {
				t.Errorf("commands = %q, want none and a running plan session", *argvs)
			}
		})
	}
}

func TestStartSavesApprovedDraft(t *testing.T) {
	t.Parallel()
	e, dir, _, argvs := continuePlans(t, []int{14}, nil)
	writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan\n")
	if code, _, stderr := runApproveCode(e, "14"); code != 0 {
		t.Fatalf("approve: exit code = %d, stderr:\n%s", code, stderr)
	}
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14)})
	code, stdout, stderr := runStartCode(e, "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !strings.HasPrefix(stdout, "bot-sessions build 14\n") {
		t.Errorf("stdout = %q, want the build command first", stdout)
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	if got, want := planFiles(t, dir), "14.md"; got != want {
		t.Errorf("plan files = %q, want %q", got, want)
	}
}

// writeApprovedDraft writes issue n's draft and the approval that
// bot-sessions approve records for it.
func writeApprovedDraft(t *testing.T, dir string, n int) {
	t.Helper()
	draft := filepath.Join(dir, filepath.FromSlash(draftFile(n)))
	writeFile(t, draft, "# Plan\n")
	writeFile(t, filepath.Join(dir, filepath.FromSlash(approvalFile(n))), hashObject(t, draft)+"\n")
}

func TestContinueRemovesApprovalWithoutDraft(t *testing.T) {
	t.Parallel()
	e, dir, _, _ := continuePlans(t, []int{14}, nil)
	draft := filepath.Join(dir, "plans", "14.draft.md")
	writeFile(t, draft, "# Plan\n")
	if code, _, stderr := runApproveCode(e, "14"); code != 0 {
		t.Fatalf("approve: exit code = %d, stderr:\n%s", code, stderr)
	}
	if err := os.Remove(draft); err != nil {
		t.Fatal(err)
	}
	want := "#14's approved plan is gone: plans/14.draft.md is missing; removed plans/14.approved\n#14 is still planning: plans/14.md is missing\n"
	if code, stdout, stderr := runContinueCode(e, "14"); code != 0 || !strings.HasPrefix(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if got := planFiles(t, dir); got != "" {
		t.Errorf("plan files = %q, want none", got)
	}
}

func TestContinueAllHandsOffBeforeRestarting(t *testing.T) {
	e, _, pids, argvs := continuePlans(t, []int{14, 16}, []int{14, 16})
	mustGit(t, worktreeOf(t, e, 16), "checkout", "-q", "-b", "feat/x")
	t.Setenv(worktreeEnv, worktreeOf(t, e, 14))
	code, stdout, stderr := runContinueCode(e, "--all")
	if want := "the plan session for #14 closes after this turn when it is ready, and then bot-sessions continue --all runs in its tab\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and none", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
	for _, n := range []int{14, 16} {
		if !runner.Alive(pids[n], time.Time{}) {
			t.Errorf("the plan session for %d was ended", n)
		}
	}
}

func TestContinueKeepsRestartedPlanSessionWorktree(t *testing.T) {
	t.Parallel()
	e, dir, pids, argvs := continuePlans(t, []int{14, 16}, []int{16})
	wt := worktreeOf(t, e, 14)
	mustGit(t, wt, "checkout", "-q", "-b", "feat/x")
	commitAll(t, wt, "work")
	head := mustGit(t, wt, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan 14\n")
	if code, _, stderr := runApproveCode(e, "14"); code != 0 {
		t.Fatalf("approve: exit code = %d, stderr:\n%s", code, stderr)
	}
	if code, _, stderr := runContinueCode(e, "14", "16"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := []string{"--issue 16 --mode build build 16", "--issue 14 --mode build --replace build 14"}
	if got := tabs(*argvs); !slices.Equal(got, want) {
		t.Errorf("tabs = %q, want %q", got, want)
	}
	if got := mustGit(t, wt, "symbolic-ref", "--short", "HEAD"); got != "feat/x\n" {
		t.Errorf("branch = %q, want feat/x", got)
	}
	if got := mustGit(t, wt, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD = %q, want %q", got, head)
	}
	if got := readFile(t, filepath.Join(dir, "plans", "14.md")); got != "# Plan 14\n" {
		t.Errorf("plans/14.md = %q, want the approved draft", got)
	}
	if !runner.Alive(pids[14], time.Time{}) {
		t.Error("continue ended the plan session on a branch; its new tab's wrapper ends it")
	}
	if runner.Alive(pids[16], time.Time{}) {
		t.Error("the detached plan session for 16 still runs")
	}
}

func TestContinueSkipsWorktreeThatGitCantRead(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		damage func(t *testing.T, wt string)
		want   string
	}{
		"broken .git file": {func(t *testing.T, wt string) {
			writeFile(t, filepath.Join(wt, ".git"), "gitdir: "+filepath.Join(t.TempDir(), "gone")+"\n")
		}, ": git symbolic-ref HEAD in "},
		"missing .git file": {func(t *testing.T, wt string) {
			if err := os.Remove(filepath.Join(wt, ".git")); err != nil {
				t.Fatal(err)
			}
		}, " lacks a readable .git entry: "},
	} {
		t.Run(name, func(t *testing.T) {
			e, _, _, argvs := continuePlans(t, []int{14}, []int{14})
			wt := worktreeOf(t, e, 14)
			tc.damage(t, wt)
			code, stdout, stderr := runContinueCode(e, "14")
			if code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			hint := "; run bot-sessions end 14, then bot-sessions start 14\nno plan session is ready to continue\n"
			if !strings.HasPrefix(stdout, "#14 stays in planning") || !strings.Contains(stdout, tc.want) || !strings.HasSuffix(stdout, hint) {
				t.Errorf("stdout = %q, want #14 kept in planning with %q and the hint %q", stdout, tc.want, hint)
			}
			if len(*argvs) != 0 {
				t.Errorf("continue opened tabs: %q", *argvs)
			}
		})
	}
}

func TestContinueInsideWorktreeKeepsSessionAfterLookupError(t *testing.T) {
	t.Parallel()
	e, _, _, argvs := continuePlans(t, []int{14}, []int{14})
	wt := worktreeOf(t, e, 14)
	mustGit(t, wt, "checkout", "-q", "-b", "feat/x")
	setPRs(t, e, nil, errors.New("gh is offline"))
	e.moveTo(wt)
	code, _, stderr := runContinueCode(e, "14", "99")
	if code != 1 || !strings.Contains(stderr, "gh is offline") || !strings.HasSuffix(stderr, "#14's session stays open, so these errors stay readable; run the command again for #14\n") {
		t.Errorf("exit code = %d, stderr = %q, want 1, the lookup error and #14 kept open", code, stderr)
	}
	if len(*argvs) != 0 {
		t.Errorf("continue opened tabs: %q", *argvs)
	}
}

func TestContinueIgnoresOldConfig(t *testing.T) {
	t.Parallel()
	e, dir, _, argvs := continuePlans(t, []int{12, 14}, []int{12})
	writeFile(t, filepath.Join(dir, ".bot-sessions.json"), `{"planPrompt": "/plan issue {n}", "planFile": "docs/{n}.md"}`)
	writeNested(t, filepath.Join(dir, "docs", "14.md"), "# Plan\n")
	code, stdout, stderr := runContinueCode(e, "12", "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "#14 is still planning: plans/14.md is missing\n"; !strings.HasPrefix(stdout, want) {
		t.Errorf("stdout = %q, want it to start with %q", stdout, want)
	}
	if got, want := prompts(*argvs), "build 12"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

// setChanged makes fetchChanged report that every issue last changed at
// changed, and returns the issues of each call.
func setChanged(t *testing.T, e *env, changed time.Time, err error) *[][]int {
	t.Helper()
	var calls [][]int
	e.fetchChanged = func(_ *env, _, _ string, issues []int) (map[int]time.Time, error) {
		calls = append(calls, issues)
		m := map[int]time.Time{}
		for _, n := range issues {
			m[n] = changed
		}
		return m, err
	}
	return &calls
}

func TestContinueWithoutPlansSkipsChangeLookup(t *testing.T) {
	t.Parallel()
	e, _, _, argvs := continuePlans(t, []int{14}, nil)
	calls := setChanged(t, e, time.Time{}, errors.New("unexpected lookup"))
	code, stdout, stderr := runContinueCode(e, "14")
	if want := "#14 is still planning: plans/14.md is missing\nno plan session is ready to continue\n"; code != 0 || stdout != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
	if len(*calls) != 0 {
		t.Errorf("fetchChanged calls = %v, want none", *calls)
	}
}

func TestContinueChangeLookupFails(t *testing.T) {
	t.Parallel()
	e, _, pids, argvs := continuePlans(t, []int{12, 14}, []int{12})
	setChanged(t, e, time.Time{}, errors.New("gh api graphql: exit status 1: Bad credentials"))
	code, stdout, stderr := runContinueCode(e, "12", "14")
	if want := "bot-sessions continue: gh api graphql: exit status 1: Bad credentials\n"; code != 1 || stderr != want || stdout != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1, none and %q", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
	if !runner.Alive(pids[12], time.Time{}) {
		t.Error("the plan session for 12 ended")
	}
}

func TestContinueFromWorktreeBuildsMainPlan(t *testing.T) {
	t.Parallel()
	e, mainWT, wt, argvs := newStartWorktree(t)
	if code, _, stderr := runPlanCode(e, "12"); code != 0 {
		t.Fatalf("plan: exit code = %d, stderr:\n%s", code, stderr)
	}
	*argvs = nil
	// Sessions open in their own worktrees under the main worktree, wherever
	// continue runs.
	want := filepath.Join(mainWT, ".claude", "worktrees", "issue-12")
	pid, _ := startHelper(t, "sleep")
	setWrapper(t, e, want, pid, time.Now())
	writeFile(t, filepath.Join(mainWT, "plans", "12.md"), "# Plan\n")
	code, stdout, stderr := runContinueCode(e, "12")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "started " + filepath.Base(mainWT) + "/12 (build): build 12\n"; !strings.HasSuffix(stdout, want) {
		t.Errorf("stdout = %q, want it to end with %q", stdout, want)
	}
	if len(*argvs) != 1 {
		t.Fatalf("commands = %q, want one", *argvs)
	}
	if j := slices.Index((*argvs)[0], "-d"); j < 0 || (*argvs)[0][j+1] != want {
		t.Errorf("argv = %q, want -d %s", (*argvs)[0], want)
	}
	if wt == mainWT {
		t.Fatal("continue ran in the main worktree")
	}
}
