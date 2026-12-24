package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func runBuildCode(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"build"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestBuild(t *testing.T) {
	t.Parallel()
	e, dir, _, argvs := buildPlans(t, []int{14, 16}, nil)
	drafts := map[string]string{"14": writeRendered(t, dir, 14, draftFile(14), "Step one"), "16": writeRendered(t, dir, 16, draftFile(16), "Plan")}
	writeFile(t, filepath.Join(dir, "plans", "14.pr.md"), "feat: old\n\nCloses #14\n")
	writeFile(t, filepath.Join(dir, "plans", "20.pr.md"), "feat: other\n\nCloses #20\n")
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
	if got, want := planFiles(t, dir), "14.md, 16.md, 20.pr.md"; got != want {
		t.Errorf("plan files = %q, want %q", got, want)
	}
}

func TestBuildAll(t *testing.T) {
	t.Parallel()
	e, dir, _, argvs := buildPlans(t, []int{14, 16}, nil)
	writeRendered(t, dir, 14, draftFile(14), "Plan")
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
	e, dir, pids, argvs := buildPlans(t, []int{14}, nil)
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14)})
	writeRendered(t, dir, 14, draftFile(14), "Plan")
	wt := worktreeOf(t, e, 14)
	t.Setenv(worktreeEnv, wt)
	code, stdout, stderr := runBuildCode(e, "14")
	if want := "approved #14\nthe plan session for #14 closes after this turn when it is ready, and then bot-sessions 14 runs in its tab\n"; code != 0 || stdout != want || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and none", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
	if !pids[14].running() {
		t.Error("the plan session was ended")
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("the plan worktree is gone: %v", err)
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || !slices.Equal(records[0].Next(), []string{"14"}) || records[0].HandedOff() {
		t.Fatalf("records = %+v, want the plan session with 14 as its next command", records)
	}

	// The wrapper runs the next command after the turn ends, outside the
	// session.
	os.Unsetenv(worktreeEnv)
	if _, err := e.updateRecord(wt, func(r *session.Session) { handOffTurn(r) }); err != nil {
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
		{"no recorded plan session", []string{"18"}, "#18 has no recorded plan session or saved plan\nno plan session is ready to continue\n"},
		{"no draft", []string{"14"}, "#14's plan session has shown no plan yet: plans/14.draft.md is missing\n#14 is still planning: plans/14.md is missing\nno plan session is ready to continue\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, dir, _, argvs := buildPlans(t, []int{14}, nil)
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
	e, dir, _, argvs := buildPlans(t, []int{14}, []int{14})
	code, stdout, stderr := runBuildCode(e, "14")
	want := "#14's plan is already saved in plans/14.md\nclosing the plan session for #14\nremoved " + worktreeOf(t, e, 14) + "\n" +
		"started " + filepath.Base(dir) + "/14 (build): build 14\nattach with: bot-sessions attach 14\n"
	if code != 0 || stdout != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

func TestBuildSavedPlanWithoutSession(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, prompts, want string
		changed             time.Duration
	}{
		{"current", "build 14", "", -time.Hour},
		{"stale", "", "#14 is still planning: its plan is older than the issue's last change\nno plan session is ready to continue\n", time.Hour},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := newStartRepo(t)
			e := testEnv(t, dir)
			argvs := fakeStart(t, e, "windows")
			writeRendered(t, dir, 14, planFile(14), "Plan")
			setChanged(t, e, time.Now().Add(tt.changed), nil)
			code, stdout, stderr := runBuildCode(e, "14")
			if code != 0 || strings.Contains(stdout, "no recorded plan session") {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and a build without the missing session line", code, stdout, stderr)
			}
			if tt.want != "" && stdout != tt.want {
				t.Errorf("stdout = %q, want %q", stdout, tt.want)
			}
			if got := prompts(*argvs); got != tt.prompts {
				t.Errorf("prompts = %q, want %q", got, tt.prompts)
			}
		})
	}
}

func TestBuildWithoutSessionChecksAgentAndWritesAuto(t *testing.T) {
	t.Parallel()
	saved := func(t *testing.T) (*env, string, *[][]string) {
		dir := newStartRepo(t)
		e := testEnv(t, dir)
		argvs := fakeStart(t, e, "windows")
		writeRendered(t, dir, 14, planFile(14), "Plan")
		setChanged(t, e, time.Now().Add(-time.Hour), nil)
		return e, dir, argvs
	}
	t.Run("missing agent", func(t *testing.T) {
		t.Parallel()
		e, _, argvs := saved(t)
		e.lookPath = missingTool("codex")
		code, _, stderr := runBuildCode(e, "14", "--agent", "codex")
		if code != 1 || !strings.Contains(stderr, "codex is not installed") {
			t.Errorf("exit code = %d, stderr = %q, want 1 and codex named as missing", code, stderr)
		}
		if len(*argvs) != 0 {
			t.Errorf("commands = %q, want none", *argvs)
		}
	})
	t.Run("auto", func(t *testing.T) {
		t.Parallel()
		e, dir, argvs := saved(t)
		if code, _, stderr := runBuildCode(e, "14", "--auto", "merge"); code != 0 {
			t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
		}
		if got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(autoFile(14)))); err != nil || string(got) != "merge\n" {
			t.Errorf("%s = %q, %v, want %q", autoFile(14), got, err, "merge\n")
		}
		if got, want := prompts(*argvs), "build 14"; got != want {
			t.Errorf("prompts = %q, want %q", got, want)
		}
	})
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
	e, dir, _, argvs := buildPlans(t, []int{14}, nil)
	writeRendered(t, dir, 14, draftFile(14), "Plan")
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
	e, dir, _, argvs := buildPlans(t, []int{14}, nil)
	writeRendered(t, dir, 14, draftFile(14), "Plan")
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

// runBuildSessions runs startBuildSessions, the part of build that opens
// build sessions, on args: an optional -C DIR, then --all or issue numbers.
// A session that it runs in records bot-sessions with args as its hand-off
// command.
func runBuildSessions(e *env, args ...string) (int, string, string) {
	e2 := *e
	e = &e2
	if len(args) > 1 && args[0] == "-C" {
		e.callerDirs, e.dir, args = []string{args[1]}, args[1], args[2:]
	}
	e.runArgs = slices.Clone(args)
	var stdout, stderr bytes.Buffer
	all, issues := false, []int{}
	for _, a := range args {
		if a == "--all" {
			all = true
			continue
		}
		n, err := strconv.Atoi(a)
		if err != nil {
			panic(err)
		}
		issues = append(issues, n)
	}
	if err := e.startBuildSessions(issues, all, true, nil, &stdout); err != nil {
		fmt.Fprintf(&stderr, "bot-sessions: %v\n", err)
		return 1, stdout.String(), stderr.String()
	}
	return 0, stdout.String(), stderr.String()
}

// buildPlans starts plan sessions for each issue, each with a running
// wrapper, and saves a plan for each issue in saved. newStartRepo saves the
// plan for 12.
func buildPlans(t *testing.T, issues, saved []int) (*env, string, map[int]sleeper, *[][]string) {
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
	pids := map[int]sleeper{}
	for _, n := range issues {
		pids[n] = startSleeper(t)
		setWrapper(t, e, worktreeOf(t, e, n), pids[n].pid, pids[n].started)
	}
	if !slices.Contains(saved, 12) {
		if err := os.Remove(filepath.Join(dir, "plans", "12.md")); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range saved {
		writeRendered(t, dir, n, planFile(n), "Plan")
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

func TestBuildSessionsAll(t *testing.T) {
	t.Parallel()
	e, dir, pids, argvs := buildPlans(t, []int{14, 16}, []int{14, 16})
	code, stdout, stderr := runBuildSessions(e, "--all")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	repo := filepath.Base(dir)
	want := "closing the plan session for #14\nremoved " + worktreeOf(t, e, 14) + "\n" +
		"closing the plan session for #16\nremoved " + worktreeOf(t, e, 16) + "\n" +
		"started " + repo + "/14 (build): build 14\nattach with: bot-sessions attach 14\nstarted " + repo + "/16 (build): build 16\nattach with: bot-sessions attach 16\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	for n, wrapper := range pids {
		if wrapper.running() {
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

func TestBuildSessionsNamedIssue(t *testing.T) {
	t.Parallel()
	e, _, pids, argvs := buildPlans(t, []int{14, 16}, []int{14, 16})
	if code, _, stderr := runBuildSessions(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	if !pids[16].running() {
		t.Error("the plan session for 16 ended")
	}
	if got, want := recordedModes(t, e), "16 plan, 14 build"; got != want {
		t.Errorf("records = %q, want %q", got, want)
	}
}

func TestBuildSessionsLeavesPlanningSessions(t *testing.T) {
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
			e, _, pids, argvs := buildPlans(t, []int{14, 16}, []int{14})
			setChanged(t, e, time.Now().Add(tt.changed), nil)
			code, stdout, stderr := runBuildSessions(e, "--all")
			if code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			if !strings.HasPrefix(stdout, tt.want) {
				t.Errorf("stdout = %q, want it to start with %q", stdout, tt.want)
			}
			if !pids[16].running() {
				t.Error("the plan session for 16 ended")
			}
			wantPrompts := "build 14"
			if tt.changed > 0 {
				wantPrompts = ""
				if !pids[14].running() {
					t.Error("the plan session for 14 ended")
				}
			}
			if got := prompts(*argvs); got != wantPrompts {
				t.Errorf("prompts = %q, want %q", got, wantPrompts)
			}
		})
	}
}

func TestBuildSessionsNothingReady(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	code, stdout, stderr := runBuildSessions(e, "--all")
	if want := "no plan session is ready to continue\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and none", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
}

func TestBuildSessionsSkipsBuildAndClosingSessions(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	writeFile(t, filepath.Join(dir, "plans", "14.md"), "# Plan\n")
	addRecord(t, e, session.Session{Issue: 12, Mode: "build", Worktree: worktreeOf(t, e, 12)})
	addRecord(t, e, session.Session{Issue: 14, Mode: "plan", Worktree: worktreeOf(t, e, 14), ClosingPID: os.Getpid(), ClosingStarted: time.Now()})
	addRecord(t, e, session.Session{Issue: 18, Mode: "execute", Worktree: worktreeOf(t, e, 18)})
	for _, args := range [][]string{{"--all"}, {"12", "14", "18"}} {
		code, stdout, stderr := runBuildSessions(e, args...)
		want := "no plan session is ready to continue\n"
		if args[0] != "--all" {
			want = "#12 has a build session\n#14's plan session is closing\n#18 has no recorded plan session or saved plan\n" + want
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

func TestBuildSessionsSkipsPlanSessionElsewhere(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	elsewhere := t.TempDir()
	addRecord(t, e, session.Session{Issue: 12, Mode: "plan", Worktree: elsewhere})
	code, stdout, stderr := runBuildSessions(e, "--all")
	want := "#12's plan session runs in " + elsewhere + " instead of " + worktreeOf(t, e, 12) + "; end it, then run bot-sessions 12\nno plan session is ready to continue\n"
	if code != 0 || stdout != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
}

func TestBuildSessionsKeepsPlanSession(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		setup   func(t *testing.T, e *env, wt string)
		wantErr string
	}{
		{"inside the plan worktree", func(t *testing.T, e *env, wt string) {
			e.moveTo(wt)
		}, "bot-sessions: run bot-sessions 14 outside <wt>, because starting the build session for #14 ends the plan session there\n"},
		{"removal declined", func(t *testing.T, e *env, wt string) {
			writeFile(t, filepath.Join(wt, "notes.txt"), "draft\n")
			setStdin(e, "n\n")
		}, "bot-sessions: <wt> stays, so the build session for #14 can't start there\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, _, pids, argvs := buildPlans(t, []int{14}, []int{14})
			wt := worktreeOf(t, e, 14)
			tt.setup(t, e, wt)
			code, _, stderr := runBuildSessions(e, "--all")
			if want := strings.ReplaceAll(tt.wantErr, "<wt>", wt); code != 1 || stderr != want {
				t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
			}
			if !pids[14].running() {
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

func TestBuildSessionsInsidePlanWorktreeNamesEveryIssue(t *testing.T) {
	t.Parallel()
	e, _, _, argvs := buildPlans(t, []int{14, 16}, []int{14, 16})
	wt := worktreeOf(t, e, 14)
	e.moveTo(wt)
	code, _, stderr := runBuildSessions(e, "14", "16")
	if want := "bot-sessions: run bot-sessions 14 16 outside " + wt + ", because starting the build session for #14 ends the plan session there\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
}

func TestBuildSessionsSavesApprovedDraft(t *testing.T) {
	t.Parallel()
	e, dir, _, argvs := buildPlans(t, []int{14}, nil)
	rendered := writeRendered(t, dir, 14, draftFile(14), "Step one")
	if code, _, stderr := runApproveCode(e, "14"); code != 0 {
		t.Fatalf("approve: exit code = %d, stderr:\n%s", code, stderr)
	}
	approved, err := os.Stat(filepath.Join(dir, "plans", "14.approved"))
	if err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runBuildSessions(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	plan := filepath.Join(dir, "plans", "14.md")
	if got, err := os.ReadFile(plan); err != nil || string(got) != rendered {
		t.Errorf("plans/14.md = %q, %v, want the draft's bytes", got, err)
	}
	if info, err := os.Stat(plan); err != nil || !info.ModTime().Equal(approved.ModTime()) {
		t.Errorf("plans/14.md's time = %v, %v, want the approval's time %v", info.ModTime(), err, approved.ModTime())
	}
	if got, want := planFiles(t, dir), "14.md"; got != want {
		t.Errorf("plan files = %q, want %q", got, want)
	}
}

func TestBuildSessionsKeepsUnsavedApproval(t *testing.T) {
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
			e, dir, pids, argvs := buildPlans(t, []int{14}, nil)
			draft := filepath.Join(dir, "plans", "14.draft.md")
			writeRendered(t, dir, 14, draftFile(14), "Plan")
			if code, _, stderr := runApproveCode(e, "14"); code != 0 {
				t.Fatalf("approve: exit code = %d, stderr:\n%s", code, stderr)
			}
			if tt.edit {
				writeFile(t, draft, "# Plan, revised\n")
			}
			setChanged(t, e, time.Now().Add(tt.changed), nil)
			code, stdout, stderr := runBuildSessions(e, "14")
			if code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			if !strings.HasPrefix(stdout, tt.want) {
				t.Errorf("stdout = %q, want it to start with %q", stdout, tt.want)
			}
			if got := planFiles(t, dir); got != tt.files {
				t.Errorf("plan files = %q, want %q", got, tt.files)
			}
			if len(*argvs) != 0 || !pids[14].running() {
				t.Errorf("commands = %q, want none and a running plan session", *argvs)
			}
		})
	}
}

func TestBuildSavesApprovedDraft(t *testing.T) {
	t.Parallel()
	e, dir, _, argvs := buildPlans(t, []int{14}, nil)
	writeRendered(t, dir, 14, draftFile(14), "Plan")
	if code, _, stderr := runApproveCode(e, "14"); code != 0 {
		t.Fatalf("approve: exit code = %d, stderr:\n%s", code, stderr)
	}
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14)})
	code, stdout, stderr := runNextCode(e, "14")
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
	writeRendered(t, dir, n, draftFile(n), "Plan")
	writeFile(t, filepath.Join(dir, filepath.FromSlash(approvalFile(n))), hashObject(t, draft)+"\n")
}

func TestBuildSessionsRemovesApprovalWithoutDraft(t *testing.T) {
	t.Parallel()
	e, dir, _, _ := buildPlans(t, []int{14}, nil)
	draft := filepath.Join(dir, "plans", "14.draft.md")
	writeRendered(t, dir, 14, draftFile(14), "Plan")
	if code, _, stderr := runApproveCode(e, "14"); code != 0 {
		t.Fatalf("approve: exit code = %d, stderr:\n%s", code, stderr)
	}
	if err := os.Remove(draft); err != nil {
		t.Fatal(err)
	}
	want := "#14's approved plan is gone: plans/14.draft.md is missing; removed plans/14.approved\n#14 is still planning: plans/14.md is missing\n"
	if code, stdout, stderr := runBuildSessions(e, "14"); code != 0 || !strings.HasPrefix(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if got := planFiles(t, dir); got != "" {
		t.Errorf("plan files = %q, want none", got)
	}
}

func TestBuildSessionsAllHandsOffBeforeRestarting(t *testing.T) {
	e, _, pids, argvs := buildPlans(t, []int{14, 16}, []int{14, 16})
	mustGit(t, worktreeOf(t, e, 16), "checkout", "-q", "-b", "feat/x")
	t.Setenv(worktreeEnv, worktreeOf(t, e, 14))
	code, stdout, stderr := runBuildSessions(e, "--all")
	if want := "the plan session for #14 closes after this turn when it is ready, and then bot-sessions 14 16 runs in its tab\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and none", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
	for _, n := range []int{14, 16} {
		if !pids[n].running() {
			t.Errorf("the plan session for %d was ended", n)
		}
	}
}

func TestBuildSessionsKeepsRestartedPlanSessionWorktree(t *testing.T) {
	t.Parallel()
	e, dir, pids, argvs := buildPlans(t, []int{14, 16}, []int{16})
	wt := worktreeOf(t, e, 14)
	mustGit(t, wt, "checkout", "-q", "-b", "feat/x")
	commitAll(t, wt, "work")
	head := mustGit(t, wt, "rev-parse", "HEAD")
	plan14 := writeRendered(t, dir, 14, draftFile(14), "Plan 14")
	if code, _, stderr := runApproveCode(e, "14"); code != 0 {
		t.Fatalf("approve: exit code = %d, stderr:\n%s", code, stderr)
	}
	if code, _, stderr := runBuildSessions(e, "14", "16"); code != 0 {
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
	if got := readFile(t, filepath.Join(dir, "plans", "14.md")); got != plan14 {
		t.Errorf("plans/14.md = %q, want the approved draft", got)
	}
	if !pids[14].running() {
		t.Error("startBuildSessions ended the plan session on a branch; its new tab's wrapper ends it")
	}
	if pids[16].running() {
		t.Error("the detached plan session for 16 still runs")
	}
}

func TestBuildSessionsSkipsWorktreeThatGitCantRead(t *testing.T) {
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
			e, _, _, argvs := buildPlans(t, []int{14}, []int{14})
			wt := worktreeOf(t, e, 14)
			tc.damage(t, wt)
			code, stdout, stderr := runBuildSessions(e, "14")
			if code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			hint := "; run bot-sessions end 14, then bot-sessions 14\nno plan session is ready to continue\n"
			if !strings.HasPrefix(stdout, "#14 stays in planning") || !strings.Contains(stdout, tc.want) || !strings.HasSuffix(stdout, hint) {
				t.Errorf("stdout = %q, want #14 kept in planning with %q and the hint %q", stdout, tc.want, hint)
			}
			if len(*argvs) != 0 {
				t.Errorf("startBuildSessions opened tabs: %q", *argvs)
			}
		})
	}
}

// failedHandOff records the state that a plan session's failed hand-off
// leaves for issue 14: an empty, unregistered worktree folder, and a failed
// record in a multiplexer session that is dead when dead is set. It returns
// the multiplexer session's name.
func failedHandOff(t *testing.T, e *env, dead bool) string {
	t.Helper()
	wt := worktreeOf(t, e, 14)
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	name := addRecord(t, e, session.Session{Issue: 14, Mode: "plan", Worktree: wt, Started: time.Now(), Error: "git worktree remove " + wt + ": Permission denied"})
	err := fakeRunnerOf(t, e).update(func(infos []runner.Info) []runner.Info {
		for i := range infos {
			if infos[i].Name == name {
				infos[i].Dead = dead
			}
		}
		return infos
	})
	if err != nil {
		t.Fatal(err)
	}
	return name
}

func TestNextRecoversAFailedHandOff(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14)})
	writeApprovedDraft(t, dir, 14)
	name := failedHandOff(t, e, true)
	// On Windows, the dead session's psmux server holds the folder until
	// the kill.
	heldAtKill := false
	fakeRunnerOf(t, e).kill = func(killed string) {
		if _, err := os.Stat(worktreeOf(t, e, 14)); killed == name && err == nil {
			heldAtKill = true
		}
	}
	code, stdout, stderr := runNextCode(e, "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stdout = %q, stderr:\n%s", code, stdout, stderr)
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	if !heldAtKill {
		t.Errorf("runner calls = %q, want kill %s before the folder's removal", fakeRunnerOf(t, e).calls, name)
	}
	if registered, err := e.worktreeRegistered(dir, worktreeOf(t, e, 14)); err != nil || !registered {
		t.Errorf("build worktree registered = %v, %v, want true", registered, err)
	}
	if got := recordedModes(t, e); got != "14 build" {
		t.Errorf("records = %q, want the build session alone", got)
	}
}

func TestEndDeadMultiplexerKeepsALiveSession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	name := failedHandOff(t, e, false)
	if err := e.endDeadMultiplexer(session.Session{Name: name, Worktree: worktreeOf(t, e, 14)}); err != nil {
		t.Fatal(err)
	}
	fake := fakeRunnerOf(t, e)
	if len(fake.calls) != 0 {
		t.Errorf("runner calls = %q, want none", fake.calls)
	}
	if !slices.ContainsFunc(fake.all(t), func(i runner.Info) bool { return i.Name == name }) {
		t.Errorf("sessions = %+v, want %s kept", fake.all(t), name)
	}
}

func TestBuildSessionsIgnoresOldConfig(t *testing.T) {
	t.Parallel()
	e, dir, _, argvs := buildPlans(t, []int{12, 14}, []int{12})
	writeFile(t, filepath.Join(dir, ".bot-sessions.json"), `{"planPrompt": "/plan issue {n}", "planFile": "docs/{n}.md"}`)
	writeNested(t, filepath.Join(dir, "docs", "14.md"), "# Plan\n")
	code, stdout, stderr := runBuildSessions(e, "12", "14")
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

func TestBuildSessionsWithoutPlansSkipsChangeLookup(t *testing.T) {
	t.Parallel()
	e, _, _, argvs := buildPlans(t, []int{14}, nil)
	calls := setChanged(t, e, time.Time{}, errors.New("unexpected lookup"))
	code, stdout, stderr := runBuildSessions(e, "14")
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

func TestBuildSessionsChangeLookupFails(t *testing.T) {
	t.Parallel()
	e, _, pids, argvs := buildPlans(t, []int{12, 14}, []int{12})
	setChanged(t, e, time.Time{}, errors.New("gh api graphql: exit status 1: Bad credentials"))
	code, stdout, stderr := runBuildSessions(e, "12", "14")
	if want := "bot-sessions: gh api graphql: exit status 1: Bad credentials\n"; code != 1 || stderr != want || stdout != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1, none and %q", code, stdout, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
	if !pids[12].running() {
		t.Error("the plan session for 12 ended")
	}
}

func TestBuildSessionsFromWorktreeBuildsMainPlan(t *testing.T) {
	t.Parallel()
	e, mainWT, wt, argvs := newStartWorktree(t)
	if code, _, stderr := runPlanCode(e, "12"); code != 0 {
		t.Fatalf("plan: exit code = %d, stderr:\n%s", code, stderr)
	}
	*argvs = nil
	// Sessions open in their own worktrees under the main worktree, wherever
	// bot-sessions N runs.
	want := filepath.Join(mainWT, ".bot-sessions", "worktrees", "issue-12")
	wrapper := startSleeper(t)
	setWrapper(t, e, want, wrapper.pid, wrapper.started)
	writeRendered(t, mainWT, 12, planFile(12), "Plan")
	code, stdout, stderr := runBuildSessions(e, "12")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "started " + filepath.Base(mainWT) + "/12 (build): build 12\nattach with: bot-sessions attach 12\n"; !strings.HasSuffix(stdout, want) {
		t.Errorf("stdout = %q, want it to end with %q", stdout, want)
	}
	if len(*argvs) != 1 {
		t.Fatalf("commands = %q, want one", *argvs)
	}
	if j := slices.Index((*argvs)[0], "-C"); j < 0 || (*argvs)[0][j+1] != want {
		t.Errorf("argv = %q, want -C %s", (*argvs)[0], want)
	}
	if wt == mainWT {
		t.Fatal("startBuildSessions ran in the main worktree")
	}
}

func TestBuildValidatesAgentsBeforeApproval(t *testing.T) {
	t.Parallel()
	e, dir, _, tabs := buildPlans(t, []int{14, 16}, nil)
	for _, n := range []int{14, 16} {
		writeRendered(t, dir, n, draftFile(n), "Plan")
	}
	if _, err := e.updateRecord(worktreeOf(t, e, 16), func(r *session.Session) { r.Agent = "codex" }); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runBuildCode(e, "--all", "--agent-args", "--model 'opus"); code == 0 || !strings.Contains(stderr, "--agent-args has an unclosed") || len(*tabs) != 0 || planFiles(t, dir) != "14.draft.md, 16.draft.md" {
		t.Fatalf("stderr %q, tabs %q, plans %s", stderr, *tabs, planFiles(t, dir))
	}
	if code, _, stderr := runBuildCode(e, "--all", "--keep-agent"); code != 0 || len(*tabs) != 2 || !slices.Contains((*tabs)[0], "claude") || !slices.Contains((*tabs)[1], "codex") {
		t.Fatalf("stderr %q, tabs %q", stderr, *tabs)
	}
}

func TestCodexBuildHandOff(t *testing.T) {
	for _, tc := range []struct{ from, to string }{{"codex", "codex"}, {"codex", "claude"}, {"claude", "codex"}} {
		t.Run(tc.from+" to "+tc.to, func(t *testing.T) {
			root := newStartRepo(t)
			e := testEnv(t, root)
			tabs := fakeStart(t, e, "windows")
			if code, _, diag := runPlanCode(e, "14", "--agent", tc.from, "--agent-args", "--model old"); code != 0 {
				t.Fatal(diag)
			}
			if len(*tabs) != 1 || !slices.Contains((*tabs)[0], "old") {
				t.Fatalf("plan %q", *tabs)
			}
			*tabs = nil
			setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14)})
			wt := worktreeOf(t, e, 14)
			wrapper := startSleeper(t)
			setWrapper(t, e, wt, wrapper.pid, wrapper.started)
			t.Setenv(worktreeEnv, wt)
			approved := writeRendered(t, root, 14, draftFile(14), "Approved")
			stop := func() {
				input := turnInput("Stop", wt, "Done.")
				if tc.from == "codex" {
					codexTurn(t, e, input)
				} else {
					runSessionHookWith(t, e, input)
				}
			}
			// Denial leaves the draft and the session available for another prompt.
			stop()
			if next, err := e.takeNext(wt); err != nil || next != nil || !wrapper.running() {
				t.Fatalf("premature handoff %v: %v", next, err)
			}
			// An automatic run's hand-off keeps the issue's last agent.
			args := []string{"14", "--keep-agent"}
			if tc.to != tc.from {
				args = []string{"14", "--agent", tc.to}
			}
			if code, _, diag := runBuildCode(e, args...); code != 0 {
				t.Fatal(diag)
			}
			if next, err := e.takeNext(wt); err != nil || next != nil || len(*tabs) != 0 {
				t.Fatalf("premature launch %v: %v", next, err)
			}
			stop()
			stop()
			os.Unsetenv(worktreeEnv)
			next, err := e.takeNext(wt)
			if err != nil || len(next) == 0 {
				t.Fatalf("handoff %v: %v", next, err)
			}
			if again, err := e.takeNext(wt); err != nil || again != nil {
				t.Fatalf("duplicate %v: %v", again, err)
			}
			var out, diag bytes.Buffer
			if code := e.run(next, &out, &diag); code != 0 {
				t.Fatal(diag.String())
			}
			if len(*tabs) != 1 || prompts(*tabs) != "build 14" || !slices.Contains((*tabs)[0], tc.to) || slices.Contains((*tabs)[0], "--model") {
				t.Fatalf("tabs %q", *tabs)
			}
			if got := readFile(t, filepath.Join(root, "plans", "14.md")); got != approved {
				t.Fatalf("plan %q", got)
			}
		})
	}
}

func TestBuildRefusesUnrenderedPlan(t *testing.T) {
	t.Parallel()
	const missing = "plans/14.json is missing; write the plan form there and run bot-sessions render-plan 14"
	t.Run("hand-written draft", func(t *testing.T) {
		e, dir, pids, argvs := buildPlans(t, []int{14}, nil)
		writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan\n")
		code, stdout, stderr := runBuildCode(e, "14")
		want := "#14 stays unapproved: " + missing + "\n#14 is still planning: plans/14.md is missing\nno plan session is ready to continue\n"
		if code != 0 || stdout != want {
			t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
		}
		if len(*argvs) != 0 || !pids[14].running() {
			t.Errorf("commands = %q, want none and a running plan session", *argvs)
		}
	})
	t.Run("form edited after approval", func(t *testing.T) {
		e, dir, pids, argvs := buildPlans(t, []int{14}, nil)
		writeRendered(t, dir, 14, draftFile(14), "Plan")
		if code, _, stderr := runApproveCode(e, "14"); code != 0 {
			t.Fatalf("approve: exit code = %d, stderr:\n%s", code, stderr)
		}
		writeFile(t, filepath.Join(dir, "plans", "14.json"), planForm("Other"))
		code, stdout, stderr := runBuildSessions(e, "14")
		want := "#14's approved plan stays unsaved: plans/14.draft.md differs from the rendering of plans/14.json; run bot-sessions render-plan 14\n#14 is still planning: plans/14.md is missing\nno plan session is ready to continue\n"
		if code != 0 || stdout != want {
			t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
		}
		if got, want := planFiles(t, dir), "14.approved, 14.draft.md"; got != want {
			t.Errorf("plan files = %q, want %q", got, want)
		}
		if len(*argvs) != 0 || !pids[14].running() {
			t.Errorf("commands = %q, want none and a running plan session", *argvs)
		}
	})
	t.Run("unreadable form", func(t *testing.T) {
		e, dir, _, argvs := buildPlans(t, []int{14}, []int{14})
		form := filepath.Join(dir, "plans", "14.json")
		if err := os.Remove(form); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(form, 0o755); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr := runBuildSessions(e, "14")
		if code != 1 || !strings.Contains(stderr, "14.json") || strings.Contains(stdout, "still planning") {
			t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1 and the read error", code, stdout, stderr)
		}
		if len(*argvs) != 0 {
			t.Errorf("commands = %q, want none", *argvs)
		}
	})
	t.Run("hand-written plan file", func(t *testing.T) {
		e, dir, pids, argvs := buildPlans(t, []int{14}, nil)
		writeFile(t, filepath.Join(dir, "plans", "14.md"), "# Plan\n")
		code, stdout, stderr := runBuildSessions(e, "14")
		want := "#14 is still planning: " + missing + "\nno plan session is ready to continue\n"
		if code != 0 || stdout != want {
			t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
		}
		if len(*argvs) != 0 || !pids[14].running() {
			t.Errorf("commands = %q, want none and a running plan session", *argvs)
		}
	})
}
