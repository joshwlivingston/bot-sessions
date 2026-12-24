package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func TestRunWithoutArgsPrintsUsage(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := e.run(nil, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	assertGolden(t, "usage", stdout.String())
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty", stderr.String())
	}
}

func TestRunHelp(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, flag := range []string{"-h", "--help"} {
		var stdout, stderr bytes.Buffer
		if code := e.run([]string{flag}, &stdout, &stderr); code != 0 {
			t.Fatalf("%s: exit code = %d, want 0", flag, code)
		}
		assertGolden(t, "usage", stdout.String())
		if stderr.Len() != 0 {
			t.Errorf("%s: stderr = %q, want empty", flag, stderr.String())
		}
	}
}

func TestUsageLeavesOutHiddenCommands(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"-h"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	var hidden int
	for _, c := range newRootCmd(&env{}, io.Discard, io.Discard).Commands() {
		listed := strings.Contains(stdout.String(), "\n  "+c.Name()+" ")
		if c.Hidden {
			hidden++
		}
		if listed == c.Hidden {
			t.Errorf("%s: listed = %v, hidden = %v", c.Name(), listed, c.Hidden)
		}
	}
	if hidden == 0 {
		t.Error("no command is hidden")
	}
}

func TestFlagBeforeCommand(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	calls := fakeGh(t, e, nil, nil)
	for _, args := range [][]string{
		{"--title", "T", "--body-file", "b.md", "issue"},
		{"--title=T", "--body-file=b.md", "issue"},
		{"-h", "issue"},
	} {
		var stdout, stderr bytes.Buffer
		if code := e.run(args, &stdout, &stderr); code != 2 {
			t.Errorf("%v: exit code = %d, want 2", args, code)
		}
		want := "bot-sessions: " + args[0] + " comes before the command; name the command first\n"
		if got := stderr.String(); !strings.HasPrefix(got, want) {
			t.Errorf("%v: stderr = %q, want it to start with %q", args, got, want)
		}
	}
	if len(*calls) > 0 {
		t.Errorf("calls = %q, want none", *calls)
	}
}

func TestCompletion(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"completion", "powershell"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Register-ArgumentCompleter") {
		t.Errorf("stdout lacks Register-ArgumentCompleter:\n%s", stdout.String())
	}
}

func TestCompleteWritesNothingToStderr(t *testing.T) {
	e := testEnv(t, t.TempDir())
	for _, cmd := range []string{"__complete", "__completeNoDesc"} {
		t.Run(cmd, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := e.run([]string{cmd, "st"}, &stdout, &stderr); code != 0 {
				t.Fatalf("exit code = %d", code)
			}
			if stderr.Len() != 0 {
				t.Errorf("stderr = %q, want empty", stderr.String())
			}
			out := stdout.String()
			if !strings.Contains(out, "status") {
				t.Errorf("stdout lacks status:\n%s", out)
			}
			if !strings.HasSuffix(out, ":4\n") {
				t.Errorf("stdout lacks the directive line :4:\n%s", out)
			}
		})
	}
}

func TestCompleteFlagErrorWritesNothingToStderr(t *testing.T) {
	e := testEnv(t, t.TempDir())
	for _, cmd := range []string{"__complete", "__completeNoDesc"} {
		t.Run(cmd, func(t *testing.T) {
			f, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			saved := os.Stderr
			os.Stderr = f
			t.Cleanup(func() { os.Stderr = saved })
			var stdout, stderr bytes.Buffer
			if code := e.run([]string{cmd, "plan", "-version", ""}, &stdout, &stderr); code != 0 {
				t.Fatalf("exit code = %d", code)
			}
			os.Stderr = saved
			if stderr.Len() != 0 {
				t.Errorf("stderr = %q, want empty", stderr.String())
			}
			written, err := os.ReadFile(f.Name())
			if err != nil {
				t.Fatal(err)
			}
			if len(written) != 0 {
				t.Errorf("os.Stderr got %q, want empty", written)
			}
			if out := stdout.String(); !strings.HasSuffix(out, ":0\n") {
				t.Errorf("stdout lacks the directive line :0:\n%s", out)
			}
		})
	}
}

func TestRunUnknownCommand(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"x"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	assertGolden(t, "unknown-command", stderr.String())
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty", stdout.String())
	}
}

func TestRemovedAndUnknownCommandsAreUnknown(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, name := range []string{"start", "continue", "frob", "395:"} {
		var stdout, stderr bytes.Buffer
		code := e.run([]string{name, "12"}, &stdout, &stderr)
		if want := `bot-sessions: unknown command "` + name + `" for "bot-sessions"` + "\n"; code != 2 || !strings.HasPrefix(stderr.String(), want) {
			t.Errorf("%s: exit code = %d, stderr = %q, want 2 and %q", name, code, stderr.String(), want)
		}
		if stdout.Len() != 0 {
			t.Errorf("%s: stdout = %q, want empty", name, stdout.String())
		}
	}
}

func TestUnknownCommandSuggestsCommand(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, args := range [][]string{{"stat"}, {"stat", "--watch"}, {"-m", "plan", "stat", "--watch"}} {
		var stdout, stderr bytes.Buffer
		code := e.run(args, &stdout, &stderr)
		want := `bot-sessions: unknown command "stat" for "bot-sessions"` + "\n\nDid you mean this?\n\tstatus\n\nUsage:"
		if code != 2 || !strings.HasPrefix(stderr.String(), want) {
			t.Errorf("%q: exit code = %d, stderr = %q, want 2 and %q", args, code, stderr.String(), want)
		}
	}
}

func TestVersionFrom(t *testing.T) {
	t.Parallel()
	withVersion := func(v string) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: v}}
	}
	pseudo := "v0.3.0-alpha.0.20261212201936-ad304e666b8e"
	for _, tc := range []struct {
		name string
		set  string
		info *debug.BuildInfo
		ok   bool
		want string
	}{
		{"set version wins", "v1.2.3", withVersion(pseudo), true, "v1.2.3"},
		{"pseudo-version", "dev", withVersion(pseudo), true, pseudo},
		{"devel", "dev", withVersion("(devel)"), true, "dev"},
		{"empty", "dev", withVersion(""), true, "dev"},
		{"no build info", "dev", nil, false, "dev"},
	} {
		if got := versionFrom(tc.set, tc.info, tc.ok); got != tc.want {
			t.Errorf("%s: versionFrom = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestRunVersion(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	e.version = "v1.2.3"
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"--version"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if got := stdout.String(); got != "v1.2.3\n" {
		t.Errorf("stdout = %q, want %q", got, "v1.2.3\n")
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty", stderr.String())
	}
	stdout.Reset()
	if code := e.run([]string{"-v"}, &stdout, &stderr); code != 0 {
		t.Fatalf("-v: exit code = %d, want 0", code)
	}
	if got := stdout.String(); got != "v1.2.3\n" {
		t.Errorf("-v: stdout = %q, want %q", got, "v1.2.3\n")
	}
	stdout.Reset()
	if code := e.run([]string{"-version"}, &stdout, &stderr); code != 2 {
		t.Errorf("-version: exit code = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "-version") {
		t.Errorf("-version: stderr = %q, want it to name the flag", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("-version: stdout = %q, want empty", stdout.String())
	}
}

func TestFlagBeforeSubcommand(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	calls := fakeGh(t, e, nil, nil)
	for _, args := range [][]string{
		{"rules", "--level", "repo", "export", "x"},
		{"rules", "--level=repo", "export", "x"},
	} {
		var stdout, stderr bytes.Buffer
		if code := e.run(args, &stdout, &stderr); code != 2 {
			t.Errorf("%v: exit code = %d, want 2", args, code)
		}
		want := "bot-sessions rules: " + args[1] + " comes before the subcommand; name the subcommand first\n"
		if got := stderr.String(); !strings.HasPrefix(got, want) {
			t.Errorf("%v: stderr = %q, want it to start with %q", args, got, want)
		}
	}
	if len(*calls) > 0 {
		t.Errorf("calls = %q, want none", *calls)
	}
}

// commandArgs returns the words that name c, without bot-sessions.
func commandArgs(c *cobra.Command) []string {
	return strings.Fields(c.CommandPath())[1:]
}

// failingReader fails the test that reads it.
type failingReader struct{ t *testing.T }

func (r failingReader) Read([]byte) (int, error) {
	r.t.Error("the command read standard input")
	return 0, io.EOF
}

func TestCommandHelp(t *testing.T) {
	e := testEnv(t, t.TempDir())
	// Starting any program fails, and nothing may change in the folder.
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	e.moveTo(dir)
	e.stdin = failingReader{t}
	for _, c := range allCommands(newRootCmd(&env{}, io.Discard, io.Discard)) {
		name := commandArgs(c)
		for _, flag := range []string{"-h", "--help"} {
			var stdout, stderr bytes.Buffer
			if code := e.run(append(name, flag), &stdout, &stderr); code != 0 {
				t.Errorf("%v %s: exit code = %d, want 0", name, flag, code)
			}
			assertGolden(t, "help-"+strings.Join(name, "-"), stdout.String())
			if stderr.Len() != 0 {
				t.Errorf("%v %s: stderr = %q, want empty", name, flag, stderr.String())
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("the folder holds %d entries after help, want none", len(entries))
	}
}

// runFrom runs bot-sessions from the folder dir and checks that run leaves e
// in dir.
func runFrom(t *testing.T, e *env, dir string, args ...string) (int, string, string) {
	t.Helper()
	e.moveTo(dir)
	var stdout, stderr bytes.Buffer
	code := e.run(args, &stdout, &stderr)
	if !e.samePath(e.dir, dir) {
		t.Errorf("e.dir after run = %q, want %q", e.dir, dir)
	}
	return code, stdout.String(), stderr.String()
}

func TestDashCStatus(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	fixture, err := os.ReadFile(filepath.Join(testdataDir, "status-states.json"))
	if err != nil {
		t.Fatal(err)
	}
	parent, name := filepath.Dir(dir), filepath.Base(dir)
	cases := [][]string{
		{"-C", dir, "status"},
		{"-C", parent, "-C", name, "status"},
		// A root-relative path, which Windows resolves against the current drive.
		{"-C", strings.TrimPrefix(dir, filepath.VolumeName(dir)), "status"},
	}
	if vol := filepath.VolumeName(dir); vol != "" {
		// A drive-relative path, which starts at the folder that the -C
		// before it names.
		cases = append(cases, []string{"-C", parent, "-C", vol + name, "status"})
	}
	// The control and each case read one page.
	pages := make([][]byte, len(cases)+1)
	for i := range pages {
		pages[i] = fixture
	}
	setPages(t, e, pages...)
	control := runStatusOK(t, e)
	other := t.TempDir()
	for _, args := range cases {
		code, stdout, stderr := runFrom(t, e, other, args...)
		if code != 0 || stdout != control {
			t.Errorf("%q: exit code = %d, stdout =\n%s\nstderr = %q, want the output from inside the repository:\n%s", args, code, stdout, stderr, control)
		}
	}
}

func TestDashCPlan(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	code, _, stderr := runFrom(t, e, t.TempDir(), "-C", dir, "plan", "12", "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	e.moveTo(dir)
	assertGolden(t, "plan-start", formatArgvs(t, e, *argvs))
}

func TestDashCApproveThenNext(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		edit    bool
		prompts string
		files   string
		hint    string
	}{
		{"draft unchanged", false, "build 14", "14.md", "bot-sessions -C DIR build 14\n"},
		{"draft edited after approval", true, "", "14.approved, 14.draft.md", "#14's plan session is still in progress\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, dir, pids, argvs := buildPlans(t, []int{14}, nil)
			setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14)})
			draft := filepath.Join(dir, "plans", "14.draft.md")
			writeRendered(t, dir, 14, draftFile(14), "Plan")
			other := t.TempDir()
			code, stdout, stderr := runFrom(t, e, other, "-C", dir, "approve", "14")
			if code != 0 {
				t.Fatalf("approve: exit code = %d, stderr:\n%s", code, stderr)
			}
			if want := "approved #14; next: bot-sessions -C " + shellQuote(dir) + " 14\n"; stdout != want {
				t.Errorf("approve: stdout = %q, want %q", stdout, want)
			}
			if tt.edit {
				writeFile(t, draft, "# Plan, revised\n")
			}
			code, stdout, stderr = runFrom(t, e, other, "-C", dir, "14")
			if code != 0 {
				t.Fatalf("next step: exit code = %d, stderr:\n%s", code, stderr)
			}
			if want := strings.ReplaceAll(tt.hint, "DIR", shellQuote(dir)); !strings.HasPrefix(stdout, want) {
				t.Errorf("next step: stdout = %q, want it to start with %q", stdout, want)
			}
			if got := prompts(*argvs); got != tt.prompts {
				t.Errorf("prompts = %q, want %q", got, tt.prompts)
			}
			if got := planFiles(t, dir); got != tt.files {
				t.Errorf("plan files = %q, want %q", got, tt.files)
			}
			if alive := pids[14].running(); alive != tt.edit {
				t.Errorf("plan session running = %v, want %v", alive, tt.edit)
			}
		})
	}
}

func TestBuildSessionsApproveAgainHint(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		dash bool
		want string
	}{
		{"without -C", false, "#14's plan changed after approval; run bot-sessions approve 14 again\n"},
		{"with -C", true, "#14's plan changed after approval; run bot-sessions -C DIR approve 14 again\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := newStartRepo(t)
			e := testEnv(t, dir)
			argvs := fakeStart(t, e, "windows")
			if code, _, stderr := runPlanCode(e, "14"); code != 0 {
				t.Fatalf("plan: exit code = %d, stderr:\n%s", code, stderr)
			}
			*argvs = nil
			writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan, revised\n")
			writeFile(t, filepath.Join(dir, "plans", "14.approved"), "0000000000000000000000000000000000000000\n")
			args := []string{"14"}
			if tt.dash {
				args = []string{"-C", dir, "14"}
			}
			code, stdout, stderr := runBuildSessions(e, args...)
			if code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			if want := strings.ReplaceAll(tt.want, "DIR", shellQuote(dir)); !strings.HasPrefix(stdout, want) {
				t.Errorf("stdout = %q, want it to start with %q", stdout, want)
			}
			if len(*argvs) != 0 {
				t.Errorf("commands = %q, want none", *argvs)
			}
		})
	}
}

func TestSelfCommand(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, tc := range []struct {
		dirs []string
		want string
	}{
		{nil, "bot-sessions 14"},
		{[]string{`C:\projects\app`}, `bot-sessions -C C:\projects\app 14`},
		{[]string{`C:\projects`, "app"}, `bot-sessions -C C:\projects -C app 14`},
		{[]string{`C:\My projects\app`}, `bot-sessions -C "C:\My projects\app" 14`},
		{[]string{`C:\My projects\`}, `bot-sessions -C "C:\My projects\\" 14`},
		{[]string{"../app"}, "bot-sessions -C ../app 14"},
	} {
		e.callerDirs = tc.dirs
		if got := e.selfCommand("14"); got != tc.want {
			t.Errorf("%q: selfCommand = %q, want %q", tc.dirs, got, tc.want)
		}
	}
}

func TestDashCApproveFromFolderWithSpace(t *testing.T) {
	t.Parallel()
	e, dir, _, _ := buildPlans(t, []int{14}, nil)
	writeRendered(t, dir, 14, draftFile(14), "Plan")
	if err := os.Mkdir(filepath.Join(dir, "sub dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runFrom(t, e, t.TempDir(), "-C", dir, "-C", "sub dir", "approve", "14")
	want := "approved #14; next: bot-sessions -C " + shellQuote(dir) + ` -C "sub dir" 14` + "\n"
	if code != 0 || stdout != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
}

func TestDashCBuildSkipsPlanSessionElsewhere(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	elsewhere := t.TempDir()
	addRecord(t, e, session.Session{Issue: 12, Mode: "plan", Worktree: elsewhere})
	code, stdout, stderr := runFrom(t, e, t.TempDir(), "-C", dir, "build", "--all")
	want := "; end it, then run bot-sessions -C " + shellQuote(dir) + " 12\n"
	if code != 0 || !strings.Contains(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
}

func TestDashCBuild(t *testing.T) {
	t.Parallel()
	e, dir, _, argvs := buildPlans(t, []int{14}, nil)
	writeRendered(t, dir, 14, draftFile(14), "Plan")
	if code, _, stderr := runFrom(t, e, t.TempDir(), "-C", dir, "build", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got, want := prompts(*argvs), "build 14"; got != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	if got, want := planFiles(t, dir), "14.md"; got != want {
		t.Errorf("plan files = %q, want %q", got, want)
	}
}

func TestDashCIssueDraftReadsFileFromDir(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	writeFile(t, filepath.Join(dir, "finding.md"), "The README skips install.\nIt needs a section.\n")
	other := t.TempDir()
	writeFile(t, filepath.Join(other, "finding.md"), "The wrong finding.\n")
	code, _, stderr := runFrom(t, e, other, "-C", dir, "draft", "--file", "finding.md")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	e.moveTo(dir)
	assertGolden(t, "issue-draft-start", strings.ReplaceAll(formatArgvs(t, e, *argvs), `\`, "/"))
	if got, want := readFile(t, draftPromptFile(dir, 1)), "The README skips install.\nIt needs a section."; got != want {
		t.Errorf("prompt file = %q, want %q", got, want)
	}
}

func TestDashCErrors(t *testing.T) {
	dir := newRepo(t)
	e := testEnv(t, dir)
	other := t.TempDir()
	missing := filepath.Join(other, "missing")
	file := filepath.Join(other, "file.txt")
	writeFile(t, file, "x\n")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-C", missing, "status"}, "bot-sessions: -C " + missing + ": "},
		{[]string{"-C", file, "status"}, "bot-sessions: -C " + file + ": the path is a file, not a folder\n"},
		{[]string{"-C", other, "status"}, "bot-sessions: -C " + other + ": the folder is outside a Git repository\n"},
		{[]string{"status", "-C", dir}, "bot-sessions status: -C comes before the command\n"},
		{[]string{"-C" + dir, "status"}, "bot-sessions: -C" + dir + " comes before the command"},
	} {
		code, stdout, stderr := runFrom(t, e, other, tc.args...)
		if code != 2 || stdout != "" || !strings.HasPrefix(stderr, tc.want) {
			t.Errorf("%q: exit code = %d, stdout = %q, stderr = %q, want 2 and %q", tc.args, code, stdout, stderr, tc.want)
		}
	}
	t.Run("git fails", func(t *testing.T) {
		bin := t.TempDir()
		writeFile(t, filepath.Join(bin, "git.bat"), "@echo fatal: unsafe repository 1>&2\r\n@exit /b 128\r\n")
		writeFile(t, filepath.Join(bin, "git"), "#!/bin/sh\necho 'fatal: unsafe repository' >&2\nexit 128\n")
		if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin)
		code, _, stderr := runFrom(t, e, other, "-C", dir, "plan", "1")
		if want := "bot-sessions: -C " + dir + ": git rev-parse: fatal: unsafe repository\n"; code != 2 || stderr != want {
			t.Errorf("exit code = %d, stderr = %q, want 2 and %q", code, stderr, want)
		}
	})
	t.Run("git missing", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		code, _, stderr := runFrom(t, e, other, "-C", dir, "plan", "1")
		if want := "bot-sessions: -C " + dir + ": exec: "; code != 2 || !strings.HasPrefix(stderr, want) || !strings.Contains(stderr, "git") {
			t.Errorf("exit code = %d, stderr = %q, want 2 and %q naming git", code, stderr, want)
		}
	})
}

func TestHelpWrapsDescriptions(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, c := range []struct {
		args   []string
		width  int
		golden string
	}{
		{[]string{"-h"}, 60, "help-wrapped-root"},
		{[]string{"rules", "-h"}, 60, "help-wrapped-rules"},
		{[]string{"review", "-h"}, 60, "help-wrapped-review"},
		{[]string{"-h"}, 300, "usage"},
		{[]string{"rules", "-h"}, 300, "help-rules"},
		{[]string{"review", "-h"}, 300, "help-review"},
	} {
		e.termWidth = func(io.Writer) int { return c.width }
		var stdout, stderr bytes.Buffer
		if code := e.run(c.args, &stdout, &stderr); code != 0 {
			t.Fatalf("%v at width %d: exit code = %d, want 0", c.args, c.width, code)
		}
		assertGolden(t, c.golden, stdout.String())
	}
}

func TestWrapFlags(t *testing.T) {
	t.Parallel()
	pad := strings.Repeat(" ", 16)
	for _, c := range []struct {
		name   string
		width  int
		usages string
		want   string
	}{
		{"fits", 60, "  -h, --help   help for opt-in\n", "  -h, --help   help for opt-in\n"},
		{"wraps -C", 40, "  -C DIR        run as if bot-sessions started in DIR\n", "  -C DIR        run as if bot-sessions\n" + pad + "started in DIR\n"},
		{"wraps long name", 50, "      --reason string   say why the session restarts, in a sentence\n", "      --reason string   say why the session\n" + strings.Repeat(" ", 24) + "restarts, in a sentence\n"},
		{"narrow column", 30, "  -C DIR        run as if bot-sessions started in DIR\n", "  -C DIR        run as if bot-sessions started in DIR\n"},
		{"pipe", 0, "  -C DIR        run as if bot-sessions started in DIR\n", "  -C DIR        run as if bot-sessions started in DIR\n"},
	} {
		if got := wrapFlags(c.width, c.usages); got != c.want {
			t.Errorf("%s: wrapFlags = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestHelpAfterFlag(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for name, args := range map[string][]string{
		"status": {"status", "--md", "-h"},
		"issue":  {"issue", "--title", "x", "-h"},
	} {
		var stdout, stderr bytes.Buffer
		if code := e.run(args, &stdout, &stderr); code != 0 {
			t.Fatalf("%v: exit code = %d, want 0", args, code)
		}
		assertGolden(t, "help-"+name, stdout.String())
		if stderr.Len() != 0 {
			t.Errorf("%v: stderr = %q, want empty", args, stderr.String())
		}
	}
}

func TestUnknownFlagPrintsUsageToStderr(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, name := range []string{"status", "issue"} {
		var stdout, stderr bytes.Buffer
		if code := e.run(append(strings.Fields(name), "--x"), &stdout, &stderr); code != 2 {
			t.Fatalf("%s: exit code = %d, want 2", name, code)
		}
		assertGolden(t, strings.ReplaceAll(name, " ", "-")+"-unknown-flag", stderr.String())
		if stdout.Len() != 0 {
			t.Errorf("%s: stdout = %q, want empty", name, stdout.String())
		}
	}
}

func TestToolArgsFlagsOnlyWhereToolStarts(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, args := range [][]string{
		{"plan", "1", "--claude-args", "x"},
		{"plan", "1", "--codex-args", "x"},
		{"review-branch", "--roborev-args", "x"},
		{"end", "1", "--agent-args", "x"},
		{"status", "--agent-args", "x"},
		{"review-branch", "--agent-args", "x"},
		{"plan", "1", "--reviewer-args", "x"},
		{"plan", "1", "--provider", "x"},
		{"plan", "1", "--provider-args", "x"},
		{"review-branch", "--reviewer-provider", "x"},
	} {
		var stdout, stderr bytes.Buffer
		want := "bot-sessions " + args[0] + ": unknown flag: " + args[len(args)-2] + "\n"
		if code := e.run(args, &stdout, &stderr); code != 2 || stdout.Len() != 0 || !strings.HasPrefix(stderr.String(), want) {
			t.Errorf("%q: exit code = %d, stdout = %q, stderr = %q, want 2, empty and %q", args, code, stdout.String(), stderr.String(), want)
		}
	}
}

func TestMissingFlagValuePrintsUsageToStderr(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"--mode"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	want := "bot-sessions: flag needs an argument: --mode\n"
	if got := stderr.String(); !strings.HasPrefix(got, want) || !strings.Contains(got, "Usage:") {
		t.Errorf("stderr = %q, want %q and the usage", got, want)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty", stdout.String())
	}
}

func TestSingleDashLongFlag(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"-mode", "plan", "1"}, "bot-sessions: unknown flag -mode; long flags take two dashes, as in --mode\n"},
		{[]string{"status", "-md"}, "bot-sessions status: unknown flag -md; long flags take two dashes, as in --md\n"},
		{[]string{"issue", "-title", "x"}, "bot-sessions issue: unknown flag -title; long flags take two dashes, as in --title\n"},
		{[]string{"-all"}, "bot-sessions: unknown flag -all; long flags take two dashes, as in --all\n"},
		{[]string{"status", "-watch"}, "bot-sessions status: unknown flag -watch; long flags take two dashes, as in --watch\n"},
		{[]string{"status", "-interval", "5s"}, "bot-sessions status: unknown flag -interval; long flags take two dashes, as in --interval\n"},
		{[]string{"-yes", "--all"}, "bot-sessions: unknown flag -yes; long flags take two dashes, as in --yes\n"},
		{[]string{"-help"}, "bot-sessions: unknown flag -help; long flags take two dashes, as in --help\n"},
		// -foo names no long flag, so the hint would point to a flag that doesn't exist.
		{[]string{"-foo"}, "bot-sessions: unknown shorthand flag: 'f' in -foo\n"},
	}
	for _, tt := range tests {
		var stdout, stderr bytes.Buffer
		if code := e.run(tt.args, &stdout, &stderr); code != 2 {
			t.Errorf("%v: exit code = %d, want 2", tt.args, code)
		}
		if got := stderr.String(); !strings.HasPrefix(got, tt.want) {
			t.Errorf("%v: stderr = %q, want it to start with %q", tt.args, got, tt.want)
		}
		if stdout.Len() != 0 {
			t.Errorf("%v: stdout = %q, want empty", tt.args, stdout.String())
		}
	}
}

// sampleValues holds a value that parses for each flag type.
var sampleValues = map[string]string{
	"string":      "plan",
	"bool":        "true",
	"int":         "14",
	"duration":    "5s",
	"stringArray": "bug",
	"issue":       "84",
}

func TestLongFlagForms(t *testing.T) {
	t.Parallel()
	for _, c := range allCommands(newRootCmd(&env{}, io.Discard, io.Discard)) {
		name := strings.Join(commandArgs(c), " ")
		c.Flags().VisitAll(func(f *pflag.Flag) {
			if f.Name == "help" {
				return
			}
			value, ok := sampleValues[f.Value.Type()]
			if !ok {
				t.Errorf("%s --%s: no sample value for type %s", name, f.Name, f.Value.Type())
				return
			}
			forms := [][]string{{"--" + f.Name + "=" + value}}
			if f.Value.Type() != "bool" {
				forms = append(forms, []string{"--" + f.Name, value})
			}
			for _, args := range forms {
				if !parseFresh(t, name, args...).Changed(f.Name) {
					t.Errorf("%s %v: --%s is unset", name, args, f.Name)
				}
			}
		})
	}
}

// parseFresh parses args with a new copy of the named command, such as
// "rules export". A new tree for each parse keeps values from carrying over.
func parseFresh(t *testing.T, name string, args ...string) *pflag.FlagSet {
	t.Helper()
	cmd, _, err := newRootCmd(&env{}, io.Discard, io.Discard).Find(strings.Fields(name))
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.ParseFlags(args); err != nil {
		t.Errorf("%s %v: %v", name, args, err)
	}
	return cmd.Flags()
}

func TestShortFlagForms(t *testing.T) {
	t.Parallel()
	shorthands := map[string]string{}
	for _, c := range allCommands(newRootCmd(&env{}, io.Discard, io.Discard)) {
		name := strings.Join(commandArgs(c), " ")
		c.Flags().VisitAll(func(f *pflag.Flag) {
			if f.Shorthand == "" || f.Name == "help" {
				return
			}
			shorthands[name+" --"+f.Name] = f.Shorthand
			value := sampleValues[f.Value.Type()]
			forms := [][]string{{"-" + f.Shorthand}}
			if f.Value.Type() != "bool" {
				forms = [][]string{{"-" + f.Shorthand, value}, {"-" + f.Shorthand + value}}
			}
			for _, args := range forms {
				if !parseFresh(t, name, args...).Changed(f.Name) {
					t.Errorf("%s %v: --%s is unset", name, args, f.Name)
				}
			}
		})
	}
	want := map[string]string{
		"approve --all":         "a",
		"build --all":           "a",
		"plan --all":            "a",
		"queue --all":           "a",
		"queue --yes":           "y",
		"restart --all":         "a",
		"merge --all":           "a",
		"end --all":             "a",
		"review --all":          "a",
		"wait --all":            "a",
		"restart --mode":        "m",
		"status --watch":        "w",
		"status --interval":     "i",
		"status --search":       "S",
		"status --label":        "l",
		"status --expand":       "e",
		"status --chain":        "c",
		"status --around":       "A",
		"status --all":          "a",
		"status --blocked-by":   "B",
		"status --unblocked-by": "u",
		"status --md":           "M",
		"submit --all":          "a",
		"issue --repo":          "R",
		"issue --title":         "t",
		"issue --body-file":     "F",
		"issue --label":         "l",
		"issue --blocked-by":    "B",
		"issue --parent":        "P",
	}
	if !reflect.DeepEqual(shorthands, want) {
		t.Errorf("shorthands = %v, want %v", shorthands, want)
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"", []string{"-ay"}},
		{"status", []string{"-wec"}},
		{"status", []string{"-Mec"}},
	} {
		name, args := tc.name, tc.args
		flags := parseFresh(t, name, args...)
		for _, letter := range strings.Split(args[0][1:], "") {
			if f := flags.ShorthandLookup(letter); !f.Changed {
				t.Errorf("%s %v: --%s is unset", name, args, f.Name)
			}
		}
	}
	root := newRootCmd(&env{}, io.Discard, io.Discard)
	for name, want := range map[string]string{"version": "v", "all": "a", "mode": "m", "yes": "y", "dry-run": "n"} {
		if f := root.Flags().Lookup(name); f.Shorthand != want {
			t.Errorf("--%s shorthand = %q, want %s", name, f.Shorthand, want)
		}
	}
}

func TestMainArgsRunsGhAsShim(t *testing.T) {
	t.Setenv(gh.GHPathEnv, "real-gh")
	for _, argv0 := range []string{filepath.Join("bin", "gh.exe"), filepath.Join("bin", "gh"), "bot-sessions"} {
		argv := []string{argv0, "issue", "view", "1"}
		if argv0 == "bot-sessions" {
			argv = []string{argv0, "gh", "issue", "view", "1"}
		}
		args, err := mainArgs(argv, os.Args[0])
		if err != nil {
			t.Fatalf("%s: %v", argv0, err)
		}
		e := testEnv(t, t.TempDir())
		calls := stubGhCommand(e, "", false)
		var stdout, stderr bytes.Buffer
		if code := e.run(args, &stdout, &stderr); code != 0 || len(*calls) != 1 || strings.Join((*calls)[0], " ") != "issue view 1" {
			t.Errorf("%s: exit code = %d, stderr = %q, gh calls = %q, want one gh issue view 1", argv0, code, stderr.String(), *calls)
		}
	}
}

func TestShimAnswersIssueViewFromCopy(t *testing.T) {
	t.Setenv(gh.GHPathEnv, "real-gh")
	args, err := mainArgs([]string{filepath.Join("bin", "gh"), "issue", "view", "9"}, os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	e, _ := localStatusEnv(t, "https://github.com/o/r.git")
	fillViewCopy(t, e)
	calls := stubGhCommand(e, "", false)
	var stdout, stderr bytes.Buffer
	if code := e.run(args, &stdout, &stderr); code != 0 || len(*calls) != 0 {
		t.Errorf("exit code = %d, stderr = %q, gh calls = %q, want 0 without a gh run", code, stderr.String(), *calls)
	}
	assertGolden(t, "gh-issue-view", stdout.String())
}

func TestMainArgsSkipsShimFolder(t *testing.T) {
	shim, real := t.TempDir(), t.TempDir()
	name := "gh"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(shim, name)
	for _, path := range []string{exe, filepath.Join(real, name)} {
		writeFile(t, path, "#!/bin/sh\n")
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+real)
	for _, inherited := range []string{"", exe} {
		t.Setenv(gh.GHPathEnv, inherited)
		if _, err := mainArgs([]string{"gh", "issue", "view", "1"}, exe); err != nil {
			t.Fatal(err)
		}
		if got := os.Getenv(gh.GHPathEnv); got != filepath.Join(real, name) {
			t.Errorf("with %s = %q, the shim runs gh at %q, want the gh in %s", gh.GHPathEnv, inherited, got, real)
		}
	}
}
