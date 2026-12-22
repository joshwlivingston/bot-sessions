package approval

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

var update = flag.Bool("update", false, "rewrite testdata/*.golden")

// TestMain runs the tests as a draft session, where the hook asks before an
// issue is filed, with pwsh 7.3 as the PowerShell tool's program. Tests of
// other sessions set session.ModeEnv themselves, and stubPowerShell picks another
// PowerShell.
func TestMain(m *testing.M) {
	os.Setenv(session.ModeEnv, "draft")
	findPwsh = func() bool { return true }
	psArgumentPassing = func() (string, error) { return "Standard\n", nil }
	chatcheck.Wait = 0
	os.Exit(m.Run())
}

// stubPowerShell makes the PowerShell tool run pwsh when pwsh is set, and
// Windows PowerShell otherwise. pwsh prints out for
// $PSNativeCommandArgumentPassing, or fails with err.
func stubPowerShell(t *testing.T, pwsh bool, out string, err error) {
	t.Helper()
	oldFind, oldPassing := findPwsh, psArgumentPassing
	t.Cleanup(func() { findPwsh, psArgumentPassing = oldFind, oldPassing })
	findPwsh = func() bool { return pwsh }
	psArgumentPassing = func() (string, error) { return out, err }
}

// testdataDir is absolute because tests change the working directory.
var testdataDir = func() string {
	wd, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	return filepath.Join(wd, "testdata")
}()

func assertGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join(testdataDir, name+".golden")
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s mismatch\n--- got\n%s\n--- want\n%s", path, got, want)
	}
}

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// branchRepo is a new repository with one commit, checked out on branch.
func branchRepo(t *testing.T, branch string) string {
	t.Helper()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q", "-b", "main")
	mustGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init")
	if branch != "main" {
		mustGit(t, dir, "checkout", "-q", "-b", branch)
	}
	return dir
}

// testCommands are the approval declarations of bot-sessions's commands.
var testCommands = Commands{
	"approval":      {NoApproval: true},
	"completion":    {NoApproval: true},
	"doctor":        {NoApproval: true},
	"draft":         {NoApproval: true},
	"help":          {NoApproval: true},
	"interrupt":     {NoApproval: true},
	"opt-in":        {NoApproval: true},
	"review-branch": {NoApproval: true},
	"review-gate":   {NoApproval: true},
	"rules":         {NoApproval: true},
	"session":       {NoApproval: true},
	"session-hook":  {NoApproval: true},
	"sessions":      {NoApproval: true},
	"setup":         {NoApproval: true},
	"status":        {NoApproval: true},
	"test":          {NoApproval: true},
	"wait":          {NoApproval: true},
	"build":         {HandOff: true},
	"":              {HandOff: true},
	"end":           {HandOff: true},
	"plan":          {HandOff: true},
	"restart":       {HandOff: true},
	"review":        {HandOff: true},
	"approve":       {},
	"issue":         {},
	"merge":         {},
	"prune":         {},
	"queue":         {},
	"submit":        {},
}

// chatTranscript writes a transcript whose current turn shows text, and
// returns its path.
func chatTranscript(t *testing.T, text string) string {
	t.Helper()
	return writeJSONL(t,
		map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "go"}},
		map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}},
	)
}

func TestSplitsQuotes(t *testing.T) {
	for _, tc := range []struct {
		name, psExe, out string
		err              error
		want             bool
	}{
		{"POSIX shell", "", "", nil, false},
		{"Windows PowerShell", "powershell", "", nil, true},
		{"Standard", "pwsh", "Standard\r\n", nil, false},
		{"Windows", "pwsh", "Windows\n", nil, false},
		{"profile output first", "pwsh", "Loading profile\nStandard\n", nil, false},
		{"Legacy", "pwsh", "Legacy\n", nil, true},
		{"before 7.3", "pwsh", "", nil, true},
		{"error", "pwsh", "Standard\n", errors.New("exit status 1"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubPowerShell(t, true, tc.out, tc.err)
			if got := splitsQuotes(tc.psExe); got != tc.want {
				t.Errorf("splitsQuotes(%q) with output %q = %v, want %v", tc.psExe, tc.out, got, tc.want)
			}
		})
	}
}

func TestProtected(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"--dry-run", "42"}, false},
		{[]string{"-n", "--all"}, false},
		{[]string{"--dry-run", "--all"}, false},
		{[]string{"42"}, true},
		{[]string{"--dry-run=false", "42"}, true},
		{[]string{"--dry-run", "plan", "14"}, true},
		{[]string{"--dry-run", "--frob", "42"}, true},
	} {
		if got := testCommands[""].Protected("", tc.args, "build", false); got != tc.want {
			t.Errorf("Protected(%q) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

func TestPathReadsPreserveInstalledDecisions(t *testing.T) {
	repo := branchRepo(t, "main")
	for _, shell := range []struct{ name, read string }{
		{"", `printf '%s\n' "$PATH"`},
		{"", `env printf '%s\n' "$PATH"`},
		{"pwsh", `Write-Output $env:PATH`},
		{"pwsh", `Get-Item Env:PATH`},
	} {
		for _, command := range []string{"bot-sessions plan 3", "bot-sessions draft x"} {
			want := Evaluate(command, shell.name, repo, "build", "", testCommands, nil)
			got := Evaluate(shell.read+"; "+command, shell.name, repo, "build", "", testCommands, nil)
			if got.Denial != want.Denial || got.Request != want.Request || len(got.Actions) != len(want.Actions) {
				t.Errorf("%s; %s: decision = %+v, want %+v", shell.read, command, got, want)
			}
		}
	}
}

func TestSplitCommands(t *testing.T) {
	t.Parallel()
	line, err := splitCommands(`A=1 gh issue view 1 2>&1 | grep x; echo 'a;b' "c\"d" && (cd x) || f > out.txt`, false)
	if err != nil {
		t.Fatal(err)
	}
	var got [][]string
	for _, c := range line.cmds {
		got = append(got, c.words)
	}
	want := [][]string{{"A=1", "gh", "issue", "view", "1"}, {"grep", "x"}, {"echo", "a;b", `c"d`}, {"cd", "x"}, {"f"}}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("words = %q, want %q", got, want)
	}
}

// writeJSONL writes messages as a transcript and returns its path.
func writeJSONL(t *testing.T, messages ...map[string]any) string {
	t.Helper()
	var lines []string
	for _, m := range messages {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	writeFile(t, path, strings.Join(lines, "\n")+"\n")
	return path
}
