package approval

import (
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata/*.golden")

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
	"gh":            {NoApproval: true},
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
	"replan":        {HandOff: true},
	"review":        {HandOff: true},
	"approve":       {},
	"issue":         {},
	"merge":         {},
	"prune":         {},
	"queue":         {HandOff: true},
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

func TestProtected(t *testing.T) {
	t.Parallel()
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
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"draft", "--auto", "plan", "m"}, true},
		{[]string{"draft", "--auto=plan", "m"}, true},
		{[]string{"draft", "m"}, false},
		{[]string{"test", "--draft", "--draft-auto", "plan"}, true},
		{[]string{"test", "--draft"}, false},
	} {
		if got := (Command{NoApproval: true}).Protected(tc.args[0], tc.args, "build", false); got != tc.want {
			t.Errorf("Protected(%q) = %v, want %v", tc.args, got, tc.want)
		}
	}
	for args, want := range map[string]bool{"show -h": false, "show --help": false, "show submit 3": true, "show submit -h": true} {
		if got := (Command{}).Protected(ShowCommand, strings.Fields(args), "build", false); got != want {
			t.Errorf("Protected(%q) = %v, want %v", args, got, want)
		}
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
