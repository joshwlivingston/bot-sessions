package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

func worktreeOf(t *testing.T, issue int) string {
	t.Helper()
	root, err := git.Root("")
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(filepath.FromSlash(root), ".claude", "worktrees", "issue-"+strconv.Itoa(issue))
}

func TestStartCreatesWorktreeOnFreshMain(t *testing.T) {
	dir := newStartRepo(t)
	origin := strings.TrimSpace(mustGit(t, dir, "remote", "get-url", "origin"))
	other := t.TempDir()
	mustGit(t, other, "clone", "-q", origin, ".")
	commitAll(t, other, "upstream")
	mustGit(t, other, "push", "-q", "origin", "HEAD:main")
	tip := mustGit(t, other, "rev-parse", "HEAD")
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	if got := mustGit(t, wt, "rev-parse", "HEAD"); got != tip {
		t.Errorf("worktree HEAD = %s, want origin's tip %s", got, tip)
	}
	if got := mustGit(t, dir, "rev-parse", "HEAD"); got == tip {
		t.Errorf("the main worktree moved to origin's tip")
	}
	records, err := loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Issue != 14 || records[0].Mode != "plan" || records[0].Worktree != wt || records[0].Started.IsZero() {
		t.Errorf("records = %+v, want one plan session for 14 in %s", records, wt)
	}
}

func TestStartCreatesWorktreeOnUpstreamMain(t *testing.T) {
	dir := newStartRepo(t)
	upstream := t.TempDir()
	mustGit(t, upstream, "init", "-q", "--bare", "-b", "main")
	mustGit(t, dir, "push", "-q", upstream, "HEAD:refs/heads/main")
	mustGit(t, dir, "remote", "add", "upstream", upstream)
	other := t.TempDir()
	mustGit(t, other, "clone", "-q", upstream, ".")
	commitAll(t, other, "upstream")
	mustGit(t, other, "push", "-q", "origin", "HEAD:main")
	tip := mustGit(t, other, "rev-parse", "HEAD")
	commitAll(t, other, "fork only")
	mustGit(t, other, "push", "-q", strings.TrimSpace(mustGit(t, dir, "remote", "get-url", "origin")), "HEAD:main")
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got := mustGit(t, worktreeOf(t, 14), "rev-parse", "HEAD"); got != tip {
		t.Errorf("worktree HEAD = %s, want upstream's tip %s", got, tip)
	}
}

func TestStartRefusesTakenWorktreePath(t *testing.T) {
	t.Run("unrecorded", func(t *testing.T) {
		newStartRepo(t)
		wt := worktreeOf(t, 14)
		if err := os.MkdirAll(wt, 0o755); err != nil {
			t.Fatal(err)
		}
		argvs := fakeStart(t, "windows")
		code, _, stderr := runStartCode("12", "14")
		if want := "bot-sessions start: " + wt + " exists, and bot-sessions didn't create it; move or remove it\n"; code != 1 || stderr != want {
			t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
		}
		if len(*argvs) != 0 {
			t.Errorf("commands = %q, want none", *argvs)
		}
		if _, err := os.Stat(worktreeOf(t, 12)); !os.IsNotExist(err) {
			t.Errorf("start created the worktree for 12: %v", err)
		}
	})
	t.Run("recorded", func(t *testing.T) {
		newStartRepo(t)
		wt := worktreeOf(t, 14)
		addRecord(t, sessionRecord{Issue: 14, Mode: "plan", Worktree: wt})
		argvs := fakeStart(t, "windows")
		code, _, stderr := runStartCode("14")
		if want := "bot-sessions start: issue 14 already has a plan session in " + wt + "; end it or run bot-sessions prune\n"; code != 1 || stderr != want {
			t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
		}
		if len(*argvs) != 0 {
			t.Errorf("commands = %q, want none", *argvs)
		}
	})
	t.Run("recorded with an old mode", func(t *testing.T) {
		newStartRepo(t)
		addRecord(t, sessionRecord{Issue: 14, Mode: "execute", Worktree: worktreeOf(t, 14)})
		argvs := fakeStart(t, "windows")
		if code, _, stderr := runStartCode("14"); code != 0 {
			t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
		}
		if got, want := prompts(*argvs), "plan 14"; got != want {
			t.Errorf("prompts = %q, want %q", got, want)
		}
		if got, want := recordedModes(t), "14 plan"; got != want {
			t.Errorf("records = %q, want %q", got, want)
		}
	})
	t.Run("recorded with -C", func(t *testing.T) {
		dir := newStartRepo(t)
		wt := worktreeOf(t, 14)
		addRecord(t, sessionRecord{Issue: 14, Mode: "plan", Worktree: wt})
		fakeStart(t, "windows")
		code, _, stderr := runFrom(t, t.TempDir(), "-C", dir, "start", "14")
		if want := "bot-sessions start: issue 14 already has a plan session in " + wt + "; end it or run bot-sessions -C " + shellQuote(dir) + " prune\n"; code != 1 || stderr != want {
			t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
		}
	})
}

func TestStartBuildClosesPlanSession(t *testing.T) {
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("plan: exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	planWrapper, _ := startHelper(t, "sleep")
	setWrapper(t, wt, planWrapper, time.Now())
	writeFile(t, filepath.Join(dir, "plans", "14.md"), "# Plan\n")

	code, stdout, stderr := runStartCode("14")
	if code != 0 {
		t.Fatalf("build: exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "closing the plan session for #14\nremoved " + wt + "\nstarted " + filepath.Base(dir) + "/14 (build): build 14\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if runner.Alive(planWrapper, time.Time{}) {
		t.Error("the plan session still runs")
	}
	records, err := loadSessions()
	if err != nil || len(records) != 1 || records[0].Mode != "build" || records[0].WrapperPID != 0 {
		t.Errorf("records = %+v, %v, want one new build session", records, err)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("the build worktree is missing: %v", err)
	}
}

func TestStartBuildModeClosesPlanSessionOfStalePlan(t *testing.T) {
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("plan: exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	planWrapper, _ := startHelper(t, "sleep")
	setWrapper(t, wt, planWrapper, time.Now())
	writeFile(t, filepath.Join(dir, "plans", "14.md"), "# Plan\n")
	setChanged(t, time.Now().Add(time.Hour), nil)

	code, stdout, stderr := runStartCode("--mode", "build", "14")
	if code != 0 {
		t.Fatalf("build: exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "closing the plan session for #14\nremoved " + wt + "\nstarted " + filepath.Base(dir) + "/14 (build): build 14\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if runner.Alive(planWrapper, time.Time{}) {
		t.Error("the plan session still runs")
	}
}

func TestStartKeepsPlanSession(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		setup   func(t *testing.T, dir, wt string)
		wantErr string
	}{
		{"fetch fails", []string{"14"}, func(t *testing.T, dir, wt string) {
			mustGit(t, dir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing"))
		}, "bot-sessions start: git fetch origin: "},
		{"no plan file", []string{"--mode", "build", "14"}, func(t *testing.T, dir, wt string) {
			if err := os.Remove(filepath.Join(dir, "plans", "14.md")); err != nil {
				t.Fatal(err)
			}
		}, "bot-sessions start: issue 14 already has a plan session in "},
		{"removal declined", []string{"14"}, func(t *testing.T, dir, wt string) {
			writeFile(t, filepath.Join(wt, "notes.txt"), "draft\n")
			setStdin(t, "n\n")
		}, "bot-sessions start: " + "<wt> stays, so the build session for #14 can't start there\n"},
		{"inside the plan worktree", []string{"14"}, func(t *testing.T, dir, wt string) {
			t.Chdir(wt)
		}, "bot-sessions start: run bot-sessions start outside <wt>, because starting the build session for #14 ends the plan session there\n"},
		{"inside the plan worktree with -C", []string{"-C", "<dir>", "start", "14"}, func(t *testing.T, dir, wt string) {
			t.Chdir(wt)
		}, "bot-sessions start: run bot-sessions -C <dir> start outside <wt>, because starting the build session for #14 ends the plan session there\n"},
		{"inside the plan worktree with a relative -C", []string{"-C", "../../..", "start", "14"}, func(t *testing.T, dir, wt string) {
			t.Chdir(wt)
		}, "bot-sessions start: run bot-sessions -C <root> start outside <wt>, because starting the build session for #14 ends the plan session there\n"},
		{"another program in the worktree", []string{"14"}, func(t *testing.T, dir, wt string) {
			if runtime.GOOS != "windows" {
				t.Skip("git removes a worktree that a process works in outside Windows")
			}
			runIn(t, wt)
		}, "bot-sessions start: <wt> stays, because other programs work in it: " + filepath.Base(os.Args[0]) + " (process "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := newStartRepo(t)
			fakeStart(t, "windows")
			if code, _, stderr := runStartCode("14"); code != 0 {
				t.Fatalf("plan: exit code = %d, stderr:\n%s", code, stderr)
			}
			wt := worktreeOf(t, 14)
			planWrapper, _ := startHelper(t, "sleep")
			setWrapper(t, wt, planWrapper, time.Now())
			writeFile(t, filepath.Join(dir, "plans", "14.md"), "# Plan\n")
			tt.setup(t, dir, wt)

			args := slices.Clone(tt.args)
			if args[0] == "-C" {
				if args[1] == "<dir>" {
					args[1] = dir
				}
			} else {
				args = append([]string{"start"}, args...)
			}
			var stdout, errOut bytes.Buffer
			code := run(args, &stdout, &errOut)
			stderr := errOut.String()
			root := filepath.Dir(filepath.Dir(filepath.Dir(wt)))
			want := strings.NewReplacer("<root>", shellQuote(root), "<wt>", wt, "<dir>", shellQuote(dir)).Replace(tt.wantErr)
			if code != 1 || !strings.HasPrefix(stderr, want) {
				t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
			}
			if !runner.Alive(planWrapper, time.Time{}) {
				t.Error("the plan session was ended")
			}
			if _, err := os.Stat(wt); err != nil {
				t.Errorf("the plan worktree is gone: %v", err)
			}
		})
	}
}

func TestStartKeepsEveryPlanSessionWhenOneRemovalIsDeclined(t *testing.T) {
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14", "16"); code != 0 {
		t.Fatalf("plan: exit code = %d, stderr:\n%s", code, stderr)
	}
	var wrappers []int
	for _, n := range []int{14, 16} {
		pid, _ := startHelper(t, "sleep")
		setWrapper(t, worktreeOf(t, n), pid, time.Now())
		wrappers = append(wrappers, pid)
		writeFile(t, filepath.Join(dir, "plans", strconv.Itoa(n)+".md"), "# Plan\n")
	}
	writeFile(t, filepath.Join(worktreeOf(t, 16), "notes.txt"), "draft\n")
	setStdin(t, "n\n")

	code, _, stderr := runStartCode("14", "16")
	if want := "bot-sessions start: " + worktreeOf(t, 16) + " stays, so the build session for #16 can't start there\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	for i, n := range []int{14, 16} {
		if !runner.Alive(wrappers[i], time.Time{}) {
			t.Errorf("the plan session for %d was ended", n)
		}
		if _, err := os.Stat(worktreeOf(t, n)); err != nil {
			t.Errorf("the plan worktree for %d is gone: %v", n, err)
		}
	}
}

func TestStartAsksOnceBeforeClosingPlanSessions(t *testing.T) {
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14", "16"); code != 0 {
		t.Fatalf("plan: exit code = %d, stderr:\n%s", code, stderr)
	}
	var wrappers []int
	for _, n := range []int{14, 16} {
		pid, _ := startHelper(t, "sleep")
		setWrapper(t, worktreeOf(t, n), pid, time.Now())
		wrappers = append(wrappers, pid)
		writeFile(t, filepath.Join(dir, "plans", strconv.Itoa(n)+".md"), "# Plan\n")
	}
	writeFile(t, filepath.Join(worktreeOf(t, 16), "notes.txt"), "draft\n")
	setStdin(t, "y\n")

	code, stdout, stderr := runStartCode("14", "16")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if n := strings.Count(stdout, "Remove it anyway?"); n != 1 {
		t.Errorf("asked %d times, want once; stdout:\n%s", n, stdout)
	}
	for i, n := range []int{14, 16} {
		if runner.Alive(wrappers[i], time.Time{}) {
			t.Errorf("the plan session for %d still runs", n)
		}
	}
	if records, err := loadSessions(); err != nil || len(records) != 2 || records[0].Mode != "build" || records[1].Mode != "build" {
		t.Errorf("records = %+v, %v, want two build sessions", records, err)
	}
}

func TestStartWithoutOrigin(t *testing.T) {
	dir := newRepo(t)
	commitAll(t, dir, "init")
	argvs := fakeStart(t, "windows")
	code, _, stderr := runStartCode("14")
	if code != 1 || !strings.HasPrefix(stderr, "bot-sessions start: git fetch origin: ") {
		t.Errorf("exit code = %d, stderr = %q, want 1 and a git fetch error", code, stderr)
	}
	if len(*argvs) != 0 {
		t.Errorf("commands = %q, want none", *argvs)
	}
}

func TestStartBuildFinishesUnregisteredPlanWorktree(t *testing.T) {
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("plan: exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	unregister(t, dir, wt)
	writeFile(t, filepath.Join(dir, "plans", "14.md"), "# Plan\n")
	writeFile(t, filepath.Join(dir, "notes.txt"), "draft\n")
	setStdin(t, "")

	code, stdout, stderr := runStartCode("14")
	if code != 0 {
		t.Fatalf("build: exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "closing the plan session for #14\nremoved " + wt + "\nstarted " + filepath.Base(dir) + "/14 (build): build 14\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if registered, err := worktreeRegistered(dir, wt); err != nil || !registered {
		t.Errorf("the build worktree is registered = %v, %v, want true", registered, err)
	}
	if records, err := loadSessions(); err != nil || len(records) != 1 || records[0].Mode != "build" {
		t.Errorf("records = %+v, %v, want one build session", records, err)
	}
}
