package approval

import (
	"bytes"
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
	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/roborev"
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

// runInput runs the hook with input on stdin and returns its exit code,
// stdout and stderr.
func runInput(t *testing.T, input string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(claude.Claude{}, testCommands, strings.NewReader(input), &stdout, &stderr, nil)
	return code, stdout.String(), stderr.String()
}

// hookInput is a hook's input whose transcript shows, in the current turn,
// the title of each write in command as a line and its body in a fence.
func hookInput(t *testing.T, event, tool, command, cwd string) string {
	t.Helper()
	psExe := ""
	if tool == "PowerShell" {
		psExe = toolPowerShell()
	}
	self, _ := os.Executable()
	drafts := Evaluate(command, psExe, cwd, os.Getenv(session.ModeEnv), self, testCommands, nil).drafts
	var shown []string
	for _, d := range drafts {
		for _, title := range d.Titles {
			shown = append(shown, title.Text)
		}
		for _, body := range d.Bodies {
			fence := "```"
			for strings.Contains(body.Text, fence) {
				fence += "`"
			}
			shown = append(shown, fence+"\n"+body.Text+"\n"+fence)
		}
	}
	return hookInputWith(event, tool, command, cwd, chatTranscript(t, strings.Join(shown, "\n\n")))
}

// hookInputWith is a hook's input with a transcript path, or without one
// when transcript is "".
func hookInputWith(event, tool, command, cwd, transcript string) string {
	in := map[string]any{
		"hook_event_name": event,
		"tool_name":       tool,
		"tool_input":      map[string]string{"command": command},
		"cwd":             cwd,
	}
	if transcript != "" {
		in["transcript_path"] = transcript
	}
	data, _ := json.Marshal(in)
	return string(data)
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

// askReason returns the reason when stdout asks, and fails otherwise.
func askReason(t *testing.T, stdout string) string {
	t.Helper()
	var out struct {
		HookSpecificOutput struct {
			HookEventName, PermissionDecision, PermissionDecisionReason string
		}
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("stdout %q: %v", stdout, err)
	}
	h := out.HookSpecificOutput
	if h.HookEventName != "PreToolUse" || h.PermissionDecision != "ask" {
		t.Fatalf("output = %+v, want a PreToolUse ask", h)
	}
	return h.PermissionDecisionReason
}

func TestDecisions(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "f.md"), "F body.\n")
	writeFile(t, filepath.Join(dir, "b.md"), "B body.\n")
	for _, tc := range []struct {
		name, event, tool, command, want string
	}{
		{"gh read", "PreToolUse", "Bash", "gh issue view 1", "none"},
		{"gh issue create", "PreToolUse", "Bash", `gh issue create --title "T" --body-file f.md`, "none"},
		{"gh issue close", "PreToolUse", "Bash", "gh issue close 5", "none"},
		{"gh pr merge", "PreToolUse", "Bash", "gh pr merge 3 --squash", "none"},
		{"gh api POST", "PreToolUse", "Bash", "gh api -X POST repos/o/r/issues", "none"},
		{"gh api input", "PreToolUse", "Bash", "gh api repos/o/r/issues --input f.json", "none"},
		{"gh graphql mutation", "PreToolUse", "Bash", `gh api graphql -f query='mutation { addStar(input: {starrableId: "x"}) { clientMutationId } }'`, "none"},
		{"git push", "PreToolUse", "Bash", "git -C " + dir + " push -u origin feat/x", "none"},
		{"unparsable gh", "PreToolUse", "Bash", `gh issue create --title "x`, "none"},
		{"gh in a substitution", "PreToolUse", "Bash", `echo "$(gh issue comment 1 -b x)"`, "none"},
		{"gh in bash -c", "PreToolUse", "Bash", `bash -lc "gh issue close 1 && git push"`, "none"},
		{"gh in pwsh -Command", "PreToolUse", "PowerShell", `pwsh -NoProfile -Command "gh issue close 1; git push"`, "none"},
		{"gh in a written script", "PreToolUse", "Bash", "cat > x.sh <<'EOF'\ngh issue close 1\ngit push\nEOF\nbash x.sh", "none"},
		{"gh in PowerShell", "PreToolUse", "PowerShell", "& gh issue create --title 'T' --body $b", "none"},
		{"gh in Monitor", "PreToolUse", "Monitor", "gh pr comment 1 -b x", "none"},
		{"gh in a skill", "PreSkillShellCommand", "Bash", "gh issue create -t x -b y", "none"},
		{"not bot-sessions", "PreToolUse", "Bash", "echo merge && git status", "none"},
		{"after other commands", "PreToolUse", "Bash", "cd /x && git status; bot-sessions merge 3", "ask"},
		{"in a substitution", "PreToolUse", "Bash", `echo "$(bot-sessions merge 3)"`, "ask"},
		{"in backticks", "PreToolUse", "Bash", "echo `bot-sessions merge 3`", "ask"},
		{"behind env", "PreToolUse", "Bash", "GH_TOKEN=x env bot-sessions merge 3", "ask"},
		{"windows path", "PreToolUse", "Bash", `"C:/Program Files/bot-sessions/bot-sessions.exe" merge 3`, "ask"},
		{"unparsable", "PreToolUse", "Bash", `bot-sessions merge "3`, "ask"},
		{"powershell", "PreToolUse", "PowerShell", "& bot-sessions merge 3", "ask"},
		{"powershell script block", "PreToolUse", "PowerShell", "1,2 | ForEach-Object { bot-sessions merge $_ }", "ask"},
		{"powershell backtick", "PreToolUse", "PowerShell", "bot-sessions `\n  merge 3", "ask"},
		{"monitor", "PreToolUse", "Monitor", "bot-sessions merge 3", "ask"},
		{"bash -c", "PreToolUse", "Bash", `bash -lc "bot-sessions merge 3"`, "ask"},
		{"bash -c read", "PreToolUse", "Bash", `bash -c "bot-sessions status"`, "none"},
		{"eval", "PreToolUse", "Bash", `eval "bot-sessions merge 3"`, "ask"},
		{"unquoted heredoc", "PreToolUse", "Bash", "cat <<EOF\n$(bot-sessions merge 3)\nEOF", "ask"},
		{"quoted heredoc", "PreToolUse", "Bash", "cat > f.md <<'EOF'\nRun bot-sessions merge 3 later.\nEOF", "none"},
		{"unquoted heredoc skips a review", "PreToolUse", "Bash", "cat <<EOF\n$(bot-sessions review-gate --skip 4)\nEOF", "ask"},
		{"unquoted heredoc runs the gate", "PreToolUse", "Bash", "cat <<EOF\n$(bot-sessions review-gate --branch)\nEOF", "none"},
		{"unquoted heredoc queues", "PreToolUse", "Bash", "cat <<EOF\n$(bot-sessions queue)\nEOF", "ask"},
		{"unquoted heredoc reads", "PreToolUse", "Bash", "cat <<EOF\n$(bot-sessions status)\nEOF", "none"},
		{"cmd /c", "PreToolUse", "Bash", `cmd /c "bot-sessions merge 3"`, "ask"},
		{"pwsh -Command", "PreToolUse", "PowerShell", `pwsh -NoProfile -Command "bot-sessions merge 3"`, "ask"},
		{"pwsh -EncodedCommand", "PreToolUse", "PowerShell", "pwsh -EncodedCommand YgBvAHQALQBzAGUAcwBzAGkAbwBuAHMAIABtAGUAcgBnAGUAIAAzAA==", "ask"},
		{"pwsh bad encoding", "PreToolUse", "PowerShell", "pwsh -ec !!!", "ask"},
		{"Invoke-Expression", "PreToolUse", "PowerShell", `Invoke-Expression 'bot-sessions merge 3'`, "ask"},
		{"expandable here-string", "PreToolUse", "PowerShell", "$x = @\"\n$(bot-sessions merge 3)\n\"@", "ask"},
		{"trailing @", "PreToolUse", "PowerShell", "echo hi; @", "none"},
		{"bash reads a heredoc", "PreToolUse", "Bash", "bash <<'EOF'\nbot-sessions merge 3\nEOF", "ask"},
		{"bash reads a heredoc read", "PreToolUse", "Bash", "bash <<'EOF'\nbot-sessions status\nEOF", "none"},
		{"echo into sh", "PreToolUse", "Bash", "echo 'bot-sessions merge 3' | sh", "ask"},
		{"unknown pipe into sh", "PreToolUse", "Bash", "cat cmds.txt | sh", "ask"},
		{"script written earlier", "PreToolUse", "Bash", "cat > x.sh <<'EOF'\nbot-sessions merge 3\nEOF\nbash x.sh", "ask"},
		{"script file from elsewhere", "PreToolUse", "Bash", "bash build.sh && bot-sessions status", "none"},
		{"bash -s with operands", "PreToolUse", "Bash", "bash -s -- x <<'EOF'\nbot-sessions merge 3\nEOF", "ask"},
		{"bash -o value", "PreToolUse", "Bash", "bash -euo pipefail <<'EOF'\nbot-sessions merge 3\nEOF", "ask"},
		{"bash reads a written file", "PreToolUse", "Bash", "cat > x.sh <<'EOF'\nbot-sessions merge 3\nEOF\nbash < x.sh", "ask"},
		{"bot-sessions issue", "PreToolUse", "Bash", "bot-sessions issue --title T --body-file b.md --blocked-by 84", "ask"},
		{"bot-sessions issue in PowerShell", "PreToolUse", "PowerShell", "& 'C:/bin/bot-sessions.exe' issue --title T --body-file b.md", "ask"},
		{"bot-sessions issue help", "PreToolUse", "Bash", "bot-sessions issue --help", "none"},
		{"bot-sessions issue help false", "PreToolUse", "Bash", "bot-sessions issue --title T --body-file b.md --help=false", "ask"},
		{"bot-sessions issue short help false", "PreToolUse", "Bash", "bot-sessions issue --title T --body-file b.md -h=false", "ask"},
		{"bot-sessions issue help after a variable", "PreToolUse", "Bash", "bot-sessions issue --title $X --help", "ask"},
		{"bot-sessions issue help in a PowerShell splat", "PreToolUse", "PowerShell", "bot-sessions issue @a --help", "ask"},
		{"bot-sessions expanded command word", "PreToolUse", "Bash", "bot-sessions $C --title T --body-file b.md", "ask"},
		{"bot-sessions issue expanded argument", "PreToolUse", "Bash", "bot-sessions issue $X --title T --body-file b.md", "ask"},
		{"bot-sessions issue arguments in a PowerShell splat", "PreToolUse", "PowerShell", "bot-sessions issue @a --title T --body-file b.md", "ask"},
		{"removed bot-sessions issue create", "PreToolUse", "Bash", "bot-sessions issue create --title T --body-file b.md", "ask"},
		{"bot-sessions status", "PreToolUse", "Bash", "bot-sessions status", "none"},
		{"unparsable bot-sessions issue", "PreToolUse", "Bash", `bot-sessions issue --title "T`, "ask"},
		{"skill read", "PreSkillShellCommand", "Bash", "bot-sessions status", "none"},
		{"skill write", "PreSkillShellCommand", "Bash", "bot-sessions merge 3", "block"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := decision(t, tc.event, tc.tool, tc.command, dir); got != tc.want {
				t.Errorf("decision = %s, want %s", got, tc.want)
			}
		})
	}
}

// decision runs the hook on command and returns none, ask or block.
func decision(t *testing.T, event, tool, command, dir string) string {
	t.Helper()
	code, stdout, stderr := runInput(t, hookInput(t, event, tool, command, dir))
	switch {
	case code == 2 && stdout == "" && strings.Contains(stderr, "blocked"):
		return "block"
	case code == 0 && strings.Contains(stdout, `"permissionDecision":"deny"`):
		denyReason(t, stdout)
		return "deny"
	case code == 0 && stdout != "":
		askReason(t, stdout)
		return "ask"
	case code != 0 || stdout != "" || stderr != "":
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	return "none"
}

// unshownDenial returns the reason when stdout denies with the unshown draft
// denial, and fails otherwise.
func unshownDenial(t *testing.T, stdout string) string {
	t.Helper()
	reason := denyReason(t, stdout)
	if !strings.HasPrefix(reason, chatcheck.DenyUnshown+"\n\n") {
		t.Errorf("reason = %q, want it to start with the unshown draft denial", reason)
	}
	return reason
}

// afterDenial copies the transcript at path and adds a Bash tool use that
// ran command, with the error result that Claude Code writes when the hook
// denies it with reason. It returns the copy's path.
func afterDenial(t *testing.T, path, command, reason string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, m := range []map[string]any{
		{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": map[string]string{"command": command}}}}},
		{"type": "user", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "is_error": true, "content": "PreToolUse:Bash hook error: " + reason}}}},
	} {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	copied := filepath.Join(t.TempDir(), "session.jsonl")
	writeFile(t, copied, string(data)+strings.Join(lines, "\n")+"\n")
	return copied
}

// denyReason returns the reason when stdout denies, and fails otherwise.
func denyReason(t *testing.T, stdout string) string {
	t.Helper()
	var out struct {
		HookSpecificOutput struct {
			HookEventName, PermissionDecision, PermissionDecisionReason string
		}
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("stdout %q: %v", stdout, err)
	}
	h := out.HookSpecificOutput
	if h.HookEventName != "PreToolUse" || h.PermissionDecision != "deny" {
		t.Fatalf("output = %+v, want a PreToolUse deny", h)
	}
	return h.PermissionDecisionReason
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

func TestQuotePrompts(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "body.md"), "Line one.\n\n- item\n")
	issueQuote := `bot-sessions issue --repo o/r --title 'a "b" c' --body-file body.md`
	for _, tc := range []struct {
		name, tool, command string
		pwsh                bool
	}{
		{"bot-sessions-issue-quote-ps51", "PowerShell", issueQuote, false},
		{"bot-sessions-issue-quote-ps73", "PowerShell", issueQuote, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubPowerShell(t, tc.pwsh, "Standard\n", nil)
			_, stdout, stderr := runInput(t, hookInput(t, "PreToolUse", tc.tool, tc.command, dir))
			if stderr != "" {
				t.Errorf("stderr = %q", stderr)
			}
			assertGolden(t, "approval-"+tc.name, askReason(t, stdout))
		})
	}
}

func TestDeniesIssueCreationOutsideDraftSessions(t *testing.T) {
	dir := t.TempDir()
	for _, mode := range []string{"", "plan", "build"} {
		for _, tc := range []struct{ name, tool, command string }{
			{"bot-sessions issue", "Bash", "bot-sessions issue --title T --body-file b.md"},
			{"bot-sessions -C", "Bash", "bot-sessions -C /x -C y issue --title T --body-file b.md"},
			{"removed bot-sessions issue draft", "Bash", `bot-sessions issue draft "x"`},
			{"unparsable bot-sessions -C", "Bash", `bot-sessions -C x issue --title "T`},
			{"unparsable bot-sessions -C with a space", "Bash", `bot-sessions -C "C:/My Projects/app" -C 'b c' issue --title "T`},
			{"PowerShell", "PowerShell", "& 'C:/bin/bot-sessions.exe' issue --title T --body-file b.md"},
			{"bash -c", "Bash", `bash -c "bot-sessions issue -t T -F b.md"`},
			{"after gh issue create", "Bash", "gh issue create -t T -b B && bot-sessions issue -t T -F b.md"},
			{"substitution", "Bash", "x=$(bot-sessions issue -t T -F b.md)"},
			{"unquoted heredoc", "Bash", "cat <<EOF\n$(bot-sessions issue -t T -F b.md)\nEOF"},
		} {
			t.Run(mode+" "+tc.name, func(t *testing.T) {
				t.Setenv(session.ModeEnv, mode)
				code, stdout, stderr := runInput(t, hookInput(t, "PreToolUse", tc.tool, tc.command, dir))
				if code != 0 || stderr != "" {
					t.Fatalf("exit code = %d, stderr = %q", code, stderr)
				}
				assertGolden(t, "approval-issue-create-denied", denyReason(t, stdout))
			})
		}
	}
	t.Run("skill", func(t *testing.T) {
		t.Setenv(session.ModeEnv, "")
		code, stdout, stderr := runInput(t, hookInput(t, "PreSkillShellCommand", "Bash", "bot-sessions issue -t T -F b.md", dir))
		if code != 2 || stdout != "" || !strings.Contains(stderr, "bot-sessions draft") {
			t.Errorf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
		}
	})
	for _, command := range []string{
		"gh issue create -t T -b B",
		"gh issue new -t T -b B",
		"gh api repos/o/r/issues -f title=T",
		`gh api graphql -f query='mutation { createIssue(input: {repositoryId: "x", title: "T"}) { issue { number } } }'`,
		"cat <<EOF\n$(gh issue create -t T -b B)\nEOF",
		`bash -c "gh issue create -t T -b B"`,
		`pwsh -Command "gh issue create -t T -b B"`,
	} {
		t.Run("gh "+command, func(t *testing.T) {
			t.Setenv(session.ModeEnv, "build")
			code, stdout, stderr := runInput(t, hookInput(t, "PreToolUse", "Bash", command, dir))
			if code != 0 || stdout != "" || stderr != "" {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want no output", code, stdout, stderr)
			}
		})
	}
}

func TestLetsIssueDraftRun(t *testing.T) {
	dir := t.TempDir()
	for _, mode := range []string{"", "build", "draft"} {
		for _, command := range []string{
			`bot-sessions draft "The README skips install."`,
			"bot-sessions draft --file x.md",
			`bot-sessions draft "Fix the issue in the plan step."`,
		} {
			t.Run(mode+" "+command, func(t *testing.T) {
				t.Setenv(session.ModeEnv, mode)
				code, stdout, stderr := runInput(t, hookInput(t, "PreToolUse", "Bash", command, dir))
				if code != 0 || stdout != "" || stderr != "" {
					t.Errorf("exit code = %d, stdout = %q, stderr = %q, want no output", code, stdout, stderr)
				}
			})
		}
	}
}

func TestAsksOnBadInput(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"not json", `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"cmd":"x"}}`} {
		code, stdout, _ := runInput(t, input)
		if code != 0 {
			t.Fatalf("exit code = %d", code)
		}
		if reason := askReason(t, stdout); !strings.Contains(reason, "asks") {
			t.Errorf("reason = %q", reason)
		}
	}
}

func TestPromptText(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "body.md"), []byte("Line one.\n\n- item\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, tool, command, cwd string }{
		{"bot-sessions-issue", "Bash", `bot-sessions issue --repo o/r --title "Fix the thing" --label bug --label docs --body-file body.md --blocked-by 84 --blocked-by a/b#12 --parent 135`, dir},
		{"bot-sessions-issue-expanded", "Bash", `bot-sessions issue --repo $R --title T --body-file body.md`, dir},
		{"bot-sessions-issue-expanded-help", "Bash", `bot-sessions issue --title $X --help`, dir},
		{"bot-sessions-issue-expanded-issue-word", "Bash", `bot-sessions $X --repo o/r --title T --body-file body.md`, dir},
		{"bot-sessions-issue-create-removed", "Bash", `bot-sessions issue create --title T --body-file body.md`, dir},
		{"bot-sessions-issue-bad-flags", "Bash", `bot-sessions issue --title T --body-file body.md --parent x`, dir},
		{"bot-sessions-issue-single-dash", "Bash", `bot-sessions issue -title x --body-file body.md`, dir},
		{"bot-sessions-issue-short-flags", "Bash", `bot-sessions issue -R o/r -t "Fix the thing" -F body.md -l bug -l docs -B 84 -B a/b#12 -P 135`, dir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, stdout, stderr := runInput(t, hookInput(t, "PreToolUse", tc.tool, tc.command, tc.cwd))
			if stderr != "" {
				t.Errorf("stderr = %q", stderr)
			}
			reason := askReason(t, stdout)
			reason = filepath.ToSlash(strings.ReplaceAll(reason, dir, "<dir>"))
			assertGolden(t, "approval-"+tc.name, reason)
		})
	}
}

func TestBotSessionsDashC(t *testing.T) {
	t.Setenv("GH_REPO", "")
	repo := branchRepo(t, "main")
	mustGit(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	writeFile(t, filepath.Join(repo, "body.md"), "Body from the repository.\n")
	other := t.TempDir()
	writeFile(t, filepath.Join(other, "body.md"), "Body from the other folder.\n")
	parent, name := filepath.Dir(repo), filepath.Base(repo)
	prompt := func(tool, command, cwd string) string {
		t.Helper()
		input := hookInput(t, "PreToolUse", tool, command, cwd)
		if strings.Contains(command, "$D") || strings.Contains(command, "/tmp/x") {
			// The hook can't find the body, so the chat can't show it.
			input = hookInputWith("PreToolUse", tool, command, cwd, "")
		}
		_, stdout, stderr := runInput(t, input)
		if stderr != "" {
			t.Errorf("stderr = %q", stderr)
		}
		return askReason(t, stdout)
	}
	control := prompt("Bash", "bot-sessions issue --title T --body-file body.md", repo)
	assertGolden(t, "approval-bot-sessions-issue-dash-c", control)
	slash := filepath.ToSlash(repo)
	for _, tc := range []struct{ name, tool, command string }{
		{"Bash", "Bash", "bot-sessions -C " + slash + " issue --title T --body-file body.md"},
		{"PowerShell", "PowerShell", "bot-sessions -C '" + repo + "' issue --title T --body-file body.md"},
		{"repeated", "Bash", "bot-sessions -C " + filepath.ToSlash(parent) + " -C " + name + " issue --title T --body-file body.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := prompt(tc.tool, tc.command, other); got != control {
				t.Errorf("prompt from another folder =\n%s\nwant\n%s", got, control)
			}
		})
	}
	t.Run("expanded folder", func(t *testing.T) {
		got := prompt("Bash", "bot-sessions -C $D issue --title T --body-file body.md", other)
		if !strings.Contains(got, "Warning: the shell expands some of the arguments") {
			t.Errorf("prompt = %q, want the expansion warning", got)
		}
	})
	t.Run("unconverted folder", func(t *testing.T) {
		oldGoos, oldCygpath := goos, cygpath
		t.Cleanup(func() { goos, cygpath = oldGoos, oldCygpath })
		goos = "windows"
		cygpath = func(string) (string, error) { return "", errors.New("no cygpath") }
		got := prompt("Bash", "bot-sessions -C /tmp/x issue --title T --body-file body.md", other)
		if want := "Warning: bot-sessions can't find the folder -C /tmp/x, because cygpath couldn't convert the path"; !strings.Contains(got, want) {
			t.Errorf("prompt = %q, want %q", got, want)
		}
	})
}

func TestBodyFileSource(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"body.md": "old body\n", "sub/body.md": "sub body\n", "notes.md": "notes\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustGit(t, dir, "init", "-q")
	oldGoos, oldCygpath := goos, cygpath
	t.Cleanup(func() { goos, cygpath = oldGoos, oldCygpath })
	goos = "windows"
	cygpath = func(p string) (string, error) { return filepath.Join(dir, strings.TrimPrefix(p, "/tmp/")), nil }
	for _, tc := range []struct{ name, tool, command, want string }{
		{"written by heredoc", "Bash", "cat > body.md <<'EOF'\nnew body\nEOF\nbot-sessions issue -t T -F body.md", "Body (from body.md):\nnew body"},
		{"written by echo", "Bash", "echo fresh > body.md && bot-sessions issue -t T -F body.md", "Body (from body.md):\nfresh"},
		{"appended", "Bash", "echo more >> body.md; bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"Set-Content", "PowerShell", "Set-Content -Path body.md -Value 'ps body'; bot-sessions issue -t T -F body.md", "Body (from body.md):\nps body"},
		{"Set-Content single-quoted dollar", "PowerShell", "Set-Content -Path body.md -Value 'Costs $5.'; bot-sessions issue -t T -F body.md", "Body (from body.md):\nCosts $5."},
		{"Set-Content joined single-quoted dollar", "PowerShell", "Set-Content -Path body.md -Value:'Costs $5.'; bot-sessions issue -t T -F body.md", "Body (from body.md):\nCosts $5."},
		{"Out-File single-quoted dollar", "PowerShell", "Out-File -FilePath body.md -InputObject 'Costs $5.'; bot-sessions issue -t T -F body.md", "Body (from body.md):\nCosts $5."},
		{"Tee-Object single-quoted dollar", "PowerShell", "Tee-Object -FilePath body.md -InputObject 'Costs $5.'; bot-sessions issue -t T -F body.md", "Body (from body.md):\nCosts $5."},
		{"Set-Content double-quoted dollar", "PowerShell", `Set-Content -Path body.md -Value "Costs $5."; bot-sessions issue -t T -F body.md`, "an earlier command in the line writes"},
		{"Out-File double-quoted variable", "PowerShell", `Out-File -FilePath body.md -InputObject "$x"; bot-sessions issue -t T -F body.md`, "an earlier command in the line writes"},
		{"Add-Content after Set-Content", "PowerShell", "Set-Content body.md -Value 'a'; Add-Content body.md -Value 'Costs $5.'; bot-sessions issue -t T -F body.md", "Body (from body.md):\na\nCosts $5."},
		{"Out-File -Append after Set-Content", "PowerShell", "Set-Content body.md -Value 'a'; Out-File body.md -Append -InputObject 'Costs $5.'; bot-sessions issue -t T -F body.md", "Body (from body.md):\na\nCosts $5."},
		{"Add-Content after Set-Content -NoNewline", "PowerShell", "Set-Content body.md -Value 'Costs' -NoNewline; Add-Content body.md -Value ' $5.'; bot-sessions issue -t T -F body.md", "Body (from body.md):\nCosts $5."},
		{"Add-Content alone", "PowerShell", "Add-Content body.md -Value 'Costs $5.'; bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"Add-Content variable after Set-Content", "PowerShell", "Set-Content body.md -Value 'a'; Add-Content body.md -Value $x; bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"cd in a subshell", "Bash", "(cd sub && ls); bot-sessions issue -t T -F body.md", "Body (from body.md):\nold body"},
		{"cd", "Bash", "cd sub && bot-sessions issue -t T -F body.md", "Body (from body.md):\nsub body"},
		{"popd", "Bash", "pushd sub; popd; bot-sessions issue -t T -F body.md", "Body (from body.md):\nold body"},
		{"git bash tmp path", "Bash", "bot-sessions issue -t T -F /tmp/notes.md", "Body (from /tmp/notes.md):\nnotes"},
		{"Out-File with encoding", "PowerShell", "'piped body' | Out-File -Encoding utf8 body.md; bot-sessions issue -t T -F body.md", "Body (from body.md):\npiped body"},
		{"lowercase short parameters", "PowerShell", "set-content -va 'short' -pat body.md; bot-sessions issue -t T -F body.md", "Body (from body.md):\nshort"},
		{"variable value", "PowerShell", "Set-Content -Path body.md -Value $b; bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"piped variable", "PowerShell", `"$body" | Out-File body.md; bot-sessions issue -t T -F body.md`, "an earlier command in the line writes"},
		{"piped quoted heredoc", "Bash", "cat <<'EOF' | tee body.md\ncosts $5\nEOF\nbot-sessions issue -t T -F body.md", "Body (from body.md):\ncosts $5"},
		{"piped single-quoted string", "PowerShell", "'costs $5' | Out-File body.md; bot-sessions issue -t T -F body.md", "Body (from body.md):\ncosts $5"},
		{"here-string with quote and dollar", "PowerShell", "@'\nRun \"$env:X\" first.\n'@ | Set-Content body.md; bot-sessions issue -t T -F body.md", "Body (from body.md):\nRun \"$env:X\" first."},
		{"single-quoted string with quote and dollar", "PowerShell", `'Run "$x" first.' | Out-File body.md; bot-sessions issue -t T -F body.md`, "Body (from body.md):\nRun \"$x\" first."},
		{"piped expandable here-string", "PowerShell", "@\"\nRun $x\n\"@ | Set-Content body.md; bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"single-quoted string joined to a double-quoted one", "PowerShell", `'a'"$x" | Out-File body.md; bot-sessions issue -t T -F body.md`, "an earlier command in the line writes"},
		{"piped unquoted heredoc", "Bash", "cat <<EOF | tee body.md\nC:\\dir\nEOF\nbot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"tee variable", "Bash", `echo "$BODY" | tee body.md; bot-sessions issue -t T -F body.md`, "an earlier command in the line writes"},
		{"echo variable", "Bash", `echo "$BODY" > body.md; bot-sessions issue -t T -F body.md`, "an earlier command in the line writes"},
		{"unquoted heredoc", "Bash", "cat > body.md <<EOF\n$X\nEOF\nbot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"Set-Location in a block", "PowerShell", "if ($true) { Set-Location sub }; bot-sessions issue -t T -F body.md", "Body (from body.md):\nsub body"},
		{"cp", "Bash", "cp /tmp/x body.md && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"cp -t", "Bash", "cp -t . /tmp/body.md && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"cp into a folder", "Bash", "cp /tmp/x . && bot-sessions issue -t T -F x", "an earlier command in the line writes"},
		{"mv", "Bash", "mv /tmp/x body.md && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"install", "Bash", "install -m 644 /tmp/x body.md && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"ln", "Bash", "ln -sf /tmp/x body.md && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"Copy-Item", "PowerShell", "Copy-Item x.md -Destination body.md; bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"Move-Item", "PowerShell", "Move-Item -Path x.md -Destination body.md; bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"Set-Content after cp", "PowerShell", "cp x.md body.md; Set-Content body.md -Value 'lit'; bot-sessions issue -t T -F body.md", "Body (from body.md):\nlit"},
		{"cp that reads the body", "Bash", "cp body.md /tmp/x && bot-sessions issue -t T -F body.md", "Body (from body.md):\nold body"},
		{"sed -i", "Bash", "sed -i 's/a/b/' body.md && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"sed -i with a suffix and -e", "Bash", "sed -i.bak -e s/a/b/ body.md && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"sed -ni", "Bash", "sed -ni p body.md && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"sed --in-place", "Bash", "sed --in-place=.bak s/a/b/ body.md && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"sed -i -f", "Bash", "sed -i -f script.sed body.md && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"sed that reads the body", "Bash", "sed 's/a/b/' body.md > /tmp/y && bot-sessions issue -t T -F body.md", "Body (from body.md):\nold body"},
		{"git checkout --", "Bash", "git checkout -- body.md && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"git restore", "Bash", "git restore body.md && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"git -C restore", "Bash", "git -C sub restore body.md && bot-sessions issue -t T -F sub/body.md", "an earlier command in the line writes"},
		{"git checkout a branch", "Bash", "git checkout main && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"git switch", "Bash", "git switch main && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"git switch in a subfolder", "Bash", "git -C sub switch main && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"git restore glob", "Bash", "git restore '*.md' && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"git checkout pathspec magic", "Bash", "git checkout -- ':/body.md' && bot-sessions issue -t T -F body.md", "an earlier command in the line writes"},
		{"git checkout of another file", "Bash", "git checkout -- notes.md && bot-sessions issue -t T -F body.md", "Body (from body.md):\nold body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Some bodies stay unread, and the chat can't show them.
			_, stdout, _ := runInput(t, hookInputWith("PreToolUse", tc.tool, tc.command, dir, ""))
			if reason := askReason(t, stdout); !strings.Contains(reason, tc.want) {
				t.Errorf("reason = %q, want it to contain %q", reason, tc.want)
			}
		})
	}
}

func TestPromptDropsCarriageReturns(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "crlf.md"), "one\r\n\r\ntwo\r\n")
	_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", "bot-sessions issue --repo o/r -t T -F crlf.md", dir))
	if got, want := askReason(t, stdout), "Action: bot-sessions issue\nRepository: o/r\nTitle: T\nLabels: bot-sessions\nBody (from crlf.md):\none\n\ntwo"; got != want {
		t.Errorf("reason = %q, want %q", got, want)
	}
}

// TestIssueRepoFromLine checks the repository that the line walk passes to
// issueprompt: a GH_REPO assignment before the command, and a line that sets
// GH_REPO before it.
func TestIssueRepoFromLine(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	repo := branchRepo(t, "feat/x")
	mustGit(t, repo, "remote", "add", "origin", "git@github.com:own/app.git")
	for _, d := range []string{dir, repo} {
		writeFile(t, filepath.Join(d, "b.md"), "B body.\n")
	}
	const create = "bot-sessions issue -t T -F b.md"
	for _, tc := range []struct{ name, tool, command, cwd, want string }{
		{"origin remote", "Bash", create, repo, "Repository: own/app (from the origin remote)\n"},
		{"GH_REPO assignment", "Bash", "GH_REPO=o/env " + create, dir, "Repository: o/env\n"},
		{"GH_REPO assignment before gh", "Bash", "GH_REPO=o/x gh issue list; " + create, repo, "Repository: own/app (from the origin remote)\n"},
		{"GH_REPO assignment before bot-sessions", "Bash", "GH_REPO=o/x " + create + "; " + create, repo, "Repository: unknown; an earlier command in the line sets GH_REPO\n"},
		{"bare GH_REPO assignment", "Bash", "GH_REPO=o/x; " + create, repo, "Repository: unknown; an earlier command in the line sets GH_REPO\n"},
		{"GH_REPO set in eval", "Bash", "eval 'export GH_REPO=o/x'; " + create, repo, "Repository: unknown; an earlier command in the line sets GH_REPO\n"},
		{"export GH_REPO", "Bash", "export GH_REPO=o/x; " + create, repo, "Repository: unknown; an earlier command in the line sets GH_REPO\n"},
		{"PowerShell environment", "PowerShell", "$env:GH_REPO = 'o/x'; " + create, repo, "Repository: unknown; an earlier command in the line sets GH_REPO\n"},
		{"PowerShell Set-Item", "PowerShell", "Set-Item Env:GH_REPO o/x; " + create, repo, "Repository: unknown; an earlier command in the line sets GH_REPO\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", tc.tool, tc.command, tc.cwd))
			if reason := askReason(t, stdout); !strings.Contains(reason, tc.want) {
				t.Errorf("reason = %q, want it to contain %q", reason, tc.want)
			}
		})
	}
}

func TestSubmitPrompt(t *testing.T) {
	t.Parallel()
	repo := branchRepo(t, "main")
	// The draft's path comes from git worktree list, and a write earlier in
	// the line counts only under the same form of the path.
	top, err := exec.Command("git", "-C", repo, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatal(err)
	}
	repo = filepath.FromSlash(strings.TrimSpace(string(top)))
	mustGit(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	mustGit(t, repo, "worktree", "add", "-q", "-b", "feat/x", session.IssueDir(repo, 3))
	// The hook finds issue worktrees only under session.WorktreesFolder.
	mustGit(t, repo, "worktree", "add", "-q", "-b", "feat/y", filepath.Join(repo, ".claude", "worktrees", "issue-6"))
	if err := os.Mkdir(filepath.Join(repo, "plans"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "plans", "3.pr.md"), "feat: add x\r\n\r\nAdds x.\r\n\r\nCloses #3.\r\n")
	// Issue 5's draft outlived its worktree, so submit --all leaves it out.
	writeFile(t, filepath.Join(repo, "plans", "5.pr.md"), "feat: add y\n\nCloses #5.\n")
	writeFile(t, filepath.Join(repo, "plans", "6.pr.md"), "feat: add z\n\nCloses #6.\n")
	shown := "Repository: o/r (from the origin remote)\nArguments: %s\nIssue: #3\nPush: feat/x to origin (o/r)\nTitle: feat: add x\nBody:\nAdds x.\n\nCloses #3."
	for _, tc := range []struct{ name, command, want string }{
		{"number", "bot-sessions submit 3", strings.Replace(shown, "%s", "#3", 1)},
		{"all", "bot-sessions submit --all", strings.Replace(shown, "%s", "--all", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", tc.command, repo))
			reason := askReason(t, stdout)
			if !strings.Contains(reason, "Action: bot-sessions submit\n"+tc.want) {
				t.Errorf("reason = %q, want it to contain %q", reason, tc.want)
			}
			if strings.Contains(reason, "#5") || strings.Contains(reason, "#6") {
				t.Errorf("reason = %q, want it to leave out #5 and #6", reason)
			}
		})
	}
	t.Run("worktree under .claude/worktrees", func(t *testing.T) {
		_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", "bot-sessions submit 6", repo))
		if want := "Push: (git lists no worktree for #6, so submit stops for it) to origin"; !strings.Contains(askReason(t, stdout), want) {
			t.Errorf("reason = %q, want it to contain %q", askReason(t, stdout), want)
		}
	})
	t.Run("draft written earlier in the line", func(t *testing.T) {
		command := "cat > plans/3.pr.md <<'EOF'\nfix: other\n\nOther.\nEOF\nbot-sessions submit 3"
		_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", command, repo))
		if want := "Title: fix: other\nBody:\nOther."; !strings.Contains(askReason(t, stdout), want) {
			t.Errorf("reason = %q, want it to contain %q", askReason(t, stdout), want)
		}
	})
	t.Run("draft missing from the chat", func(t *testing.T) {
		_, stdout, _ := runInput(t, hookInputWith("PreToolUse", "Bash", "bot-sessions submit 3", repo, chatTranscript(t, "Submitting.")))
		if want := "Missing: title; body"; !strings.Contains(askReason(t, stdout), want) {
			t.Errorf("reason = %q, want it to contain %q", askReason(t, stdout), want)
		}
	})
	for _, tc := range []struct{ name, command, want string }{
		{"missing draft", "bot-sessions submit 4", "4.pr.md can't be read"},
		{"draft that the line copies", "cp /tmp/x plans/3.pr.md && bot-sessions submit 3", "the prompt can't show what it writes"},
		{"draft that the line writes from a variable", "echo $X > plans/3.pr.md && bot-sessions submit 3", "the prompt can't show what it writes"},
		{"range", "bot-sessions submit 3:4", "comes from a range"},
		{"expanded number", "bot-sessions submit $N", "comes from arguments that the shell expands"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", tc.command, repo))
			if reason := denyReason(t, stdout); !strings.Contains(reason, tc.want) {
				t.Errorf("reason = %q, want it to contain %q", reason, tc.want)
			}
		})
	}
	t.Run("help", func(t *testing.T) {
		if code, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", "bot-sessions submit -h", repo)); code != 0 || stdout != "" {
			t.Errorf("exit code = %d, stdout = %q, want 0 and nothing", code, stdout)
		}
	})
}

func TestSessionCommandPrompt(t *testing.T) {
	repo := branchRepo(t, "main")
	mustGit(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	fork := branchRepo(t, "main")
	mustGit(t, fork, "remote", "add", "origin", "https://github.com/me/r.git")
	mustGit(t, fork, "remote", "add", "upstream", "https://github.com/them/r.git")
	_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", "bot-sessions -C "+filepath.ToSlash(fork)+" build 3", repo))
	assertGolden(t, "approval-bot-sessions-build", askReason(t, stdout))
	for _, sub := range []string{"approve", "build", "end", "merge", "plan", "prune", "review"} {
		for _, tc := range []struct{ tool, command string }{
			{"Bash", "bot-sessions " + sub + " 3"},
			{"PowerShell", "bot-sessions.exe " + sub + " 3"},
		} {
			t.Run(tc.tool+" "+sub, func(t *testing.T) {
				_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", tc.tool, tc.command, repo))
				want := "Action: bot-sessions " + sub + "\nRepository: o/r (from the origin remote)\nArguments: #3"
				if reason := askReason(t, stdout); !strings.Contains(reason, want) {
					t.Errorf("reason = %q, want it to contain %q", reason, want)
				}
			})
		}
	}
	for _, tc := range []struct{ name, tool, command, cwd, want string }{
		{"several numbers", "PowerShell", "& 'C:/bin/bot-sessions.exe' merge 3 4", repo, "Arguments: #3, #4"},
		{"all", "Bash", "bot-sessions approve --all", repo, "Arguments: --all"},
		{"range", "Bash", "bot-sessions 380 395:397", repo, "Action: bot-sessions N (the next workflow step)\nRepository: o/r (from the origin remote)\nArguments: #380, issues #395 to #397"},
		{"reversed range", "Bash", "bot-sessions merge 400:395", repo, "Arguments: 400:395"},
		{"mode", "Bash", "bot-sessions --mode build 3", repo, "Action: bot-sessions N (the next workflow step)\nRepository: o/r (from the origin remote)\nArguments: --mode, build, #3"},
		{"draft label", "Bash", "bot-sessions draft-1", repo, "Action: bot-sessions N (the next workflow step)\nRepository: o/r (from the origin remote)\nArguments: draft-1"},
		{"next step with dash C", "Bash", "bot-sessions -C " + filepath.ToSlash(fork) + " 42", repo, "Action: bot-sessions N (the next workflow step)\nRepository: them/r (from the upstream remote)\nArguments: #42"},
		{"next step for all", "Bash", "bot-sessions --all", repo, "Action: bot-sessions N (the next workflow step)\nRepository: o/r (from the origin remote)\nArguments: --all"},
		{"next step after a flag's value", "Bash", "bot-sessions --agent codex 42", repo, "Action: bot-sessions N (the next workflow step)\nRepository: o/r (from the origin remote)\nArguments: --agent, codex, #42"},
		{"next step in PowerShell", "PowerShell", "bot-sessions.exe 3", repo, "Action: bot-sessions N (the next workflow step)\nRepository: o/r (from the origin remote)\nArguments: #3"},
		{"next step without a dry run", "Bash", "bot-sessions --dry-run=false 42", repo, "Action: bot-sessions N (the next workflow step)\nRepository: o/r (from the origin remote)\nArguments: --dry-run=false, #42"},
		{"expanded dry run", "Bash", "bot-sessions --dry-run $N", repo, "Warning: the shell expands some of the arguments"},
		{"dry run with an unknown flag", "Bash", "bot-sessions --dry-run --frob 42", repo, "Action: bot-sessions N (the next workflow step)\nRepository: o/r (from the origin remote)\nArguments: --dry-run, --frob, #42"},
		{"unparsed next step", "Bash", "cat <<EOF\n$(bot-sessions 42)\nEOF", repo, "bot-sessions approval doesn't read the commands that the shell expands in this text"},
		{"unparsed next step for all", "Bash", "cat <<EOF\n$(bot-sessions --yes --all)\nEOF", repo, "bot-sessions approval doesn't read the commands that the shell expands in this text"},
		{"unparsed short flags", "Bash", "cat <<EOF\n$(bot-sessions -ny 42)\nEOF", repo, "bot-sessions approval doesn't read the commands that the shell expands in this text"},
		{"unparsed end of flags", "Bash", "cat <<EOF\n$(bot-sessions -- 42)\nEOF", repo, "bot-sessions approval doesn't read the commands that the shell expands in this text"},
		{"without arguments", "Bash", "bot-sessions prune", repo, "Action: bot-sessions prune\nRepository: o/r (from the origin remote)\nArguments: none"},
		{"auto list", "Bash", "bot-sessions plan 3 --auto submit,merge", repo, "Arguments: #3, --auto, submit,merge\nAuto: for each issue, these commands run without a prompt: submit,merge"},
		{"empty auto list", "Bash", "bot-sessions build 3 --auto=", repo, "Arguments: #3, --auto=\nAuto: for each issue, these commands run without a prompt: none; every command asks"},
		{"next step after the auto list", "Bash", "bot-sessions --auto merge 42", repo, "Action: bot-sessions N (the next workflow step)\nRepository: o/r (from the origin remote)\nArguments: --auto, merge, #42\nAuto: for each issue, these commands run without a prompt: merge"},
		{"upstream remote", "Bash", "bot-sessions merge 3", fork, "Repository: them/r (from the upstream remote)"},
		{"expanded number", "Bash", "bot-sessions merge $N", repo, "Warning: the shell expands some of the arguments"},
		{"expanded help", "Bash", "bot-sessions merge $N --help", repo, "Arguments: $N, --help"},
		{"dash C", "Bash", "bot-sessions -C " + filepath.ToSlash(fork) + " merge 3", repo, "Repository: them/r (from the upstream remote)\nArguments: #3"},
		{"dash C before end", "Bash", "bot-sessions -C " + filepath.ToSlash(fork) + " end 3", repo, "Action: bot-sessions end\nRepository: them/r (from the upstream remote)\nArguments: #3"},
		{"dash C in PowerShell", "PowerShell", "bot-sessions -C '" + fork + "' build 3", repo, "Action: bot-sessions build\nRepository: them/r (from the upstream remote)\nArguments: #3"},
		{"repeated dash C", "Bash", "bot-sessions -C " + filepath.ToSlash(filepath.Dir(fork)) + " -C " + filepath.Base(fork) + " merge 3", repo, "Repository: them/r (from the upstream remote)\nArguments: #3"},
		{"expanded dash C", "Bash", "bot-sessions -C $D merge 3", repo, "Warning: the shell expands some of the arguments"},
		{"unparsed text", "Bash", "cat <<EOF\n$(bot-sessions build 3)\nEOF", repo, "bot-sessions approval doesn't read the commands that the shell expands in this text"},
		{"unparsed text ending in an operator", "Bash", "cat <<EOF\n$(bot-sessions prune&&x)\nEOF", repo, "bot-sessions approval doesn't read the commands that the shell expands in this text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", tc.tool, tc.command, tc.cwd))
			if reason := askReason(t, stdout); !strings.Contains(reason, tc.want) {
				t.Errorf("reason = %q, want it to contain %q", reason, tc.want)
			}
		})
	}
	t.Run("unconverted dash C", func(t *testing.T) {
		oldGoos, oldCygpath := goos, cygpath
		t.Cleanup(func() { goos, cygpath = oldGoos, oldCygpath })
		goos = "windows"
		cygpath = func(string) (string, error) { return "", errors.New("no cygpath") }
		_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", "bot-sessions -C /tmp/x merge 3", repo))
		if want := "Warning: bot-sessions can't find the folder -C /tmp/x, because cygpath couldn't convert the path"; !strings.Contains(askReason(t, stdout), want) {
			t.Errorf("reason = %q, want it to contain %q", askReason(t, stdout), want)
		}
	})
	for _, command := range []string{
		"bot-sessions",
		"bot-sessions -h",
		"bot-sessions --help",
		"bot-sessions --version",
		"bot-sessions -v",
		"bot-sessions merge -h",
		"bot-sessions merge --help",
		"bot-sessions build --help",
		"bot-sessions status",
		"bot-sessions wait 3",
		"bot-sessions review-branch",
		"cat <<EOF\n$(bot-sessions review-branch)\nEOF",
		`bot-sessions draft "x"`,
		"bot-sessions -C " + filepath.ToSlash(fork) + ` draft "x"`,
		"bot-sessions -C " + filepath.ToSlash(fork) + " merge --help",
		"bot-sessions -C " + filepath.ToSlash(fork) + " end -h",
		"bot-sessions -C " + filepath.ToSlash(fork) + " status",
		"bot-sessions --agent codex status",
		"bot-sessions --dry-run -- status",
		"bot-sessions --dry-run 42",
		"bot-sessions -n 42",
		"bot-sessions --dry-run --all",
		"bot-sessions -n --all",
		"bot-sessions -ny 42",
		"bot-sessions -C " + filepath.ToSlash(fork) + " --dry-run 42",
	} {
		t.Run(command, func(t *testing.T) {
			if _, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", command, repo)); stdout != "" {
				t.Errorf("stdout = %q, want no prompt", stdout)
			}
		})
	}
}

func TestDryRunInCompoundCommand(t *testing.T) {
	t.Parallel()
	repo := branchRepo(t, "main")
	_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", "bot-sessions --dry-run 41 && bot-sessions 42", repo))
	reason := askReason(t, stdout)
	if !strings.Contains(reason, "Arguments: #42") || strings.Contains(reason, "#41") {
		t.Errorf("reason = %q, want a prompt for #42 only", reason)
	}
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
}

func TestHandOffPrompt(t *testing.T) {
	repo := branchRepo(t, "main")
	const line = "Session: when this session's step is done and no other command waits for its tab, the session closes after this turn and the command runs in its tab; otherwise the command runs at once"
	const endLine = "Session: when the command names this session, its step is done and no other command waits for its tab, the session closes after this turn and the command runs in its tab; otherwise the command runs at once"
	for _, tc := range []struct {
		name, mode, command, want string
	}{
		{"plan in a session", "draft", "bot-sessions plan 50", line},
		{"next step in a session", "plan", "bot-sessions 50", line},
		{"next step outside a session", "", "bot-sessions 50", ""},
		{"restart in a session", "build", "bot-sessions restart --mode review 14", line},
		{"restart that doesn't parse", "build", "bot-sessions restart 14 --mode", ""},
		{"approve in a session", "draft", "bot-sessions approve 50", ""},
		{"plan outside a session", "", "bot-sessions plan 50", ""},
		{"end in a session", "build", "bot-sessions end draft-22", endLine},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(session.ModeEnv, tc.mode)
			_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", tc.command, repo))
			reason := askReason(t, stdout)
			var got string
			for l := range strings.SplitSeq(reason, "\n") {
				if strings.HasPrefix(l, "Session: ") {
					got = l
				}
			}
			if got != tc.want {
				t.Errorf("reason = %q, want the session line %q", reason, tc.want)
			}
		})
	}
}

func TestSetupDraftPrompt(t *testing.T) {
	repo := branchRepo(t, "main")
	mustGit(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	file := filepath.Join(t.TempDir(), "finding.md")
	if err := os.WriteFile(file, []byte("Add the bug label.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(session.ModeEnv, session.SetupMode)
	for _, tc := range []struct{ name, command, want string }{
		{"message", `bot-sessions draft "Add the bug label."`, "Action: bot-sessions draft\nRepository: o/r (from the origin remote)\nMessage:\nAdd the bug label."},
		{"file", "bot-sessions draft --file " + filepath.ToSlash(file), "Action: bot-sessions draft\nRepository: o/r (from the origin remote)\nFile: " + filepath.ToSlash(file) + "\nMessage:\nAdd the bug label."},
		{"codex args", `bot-sessions draft --agent codex --agent-args "--model gpt-5" "Add the bug label."`, "Action: bot-sessions draft\nRepository: o/r (from the origin remote)\nAgent: codex\nAgent flags: --model gpt-5\nMessage:\nAdd the bug label."},
		{"claude args", `bot-sessions draft --agent-args "--model opus" "Add the bug label."`, "Action: bot-sessions draft\nRepository: o/r (from the origin remote)\nAgent flags: --model opus\nMessage:\nAdd the bug label."},
		{"two messages", "bot-sessions draft Add label", "Action: bot-sessions draft\nRepository: o/r (from the origin remote)\nProblem: the command gives 2 messages, and bot-sessions draft takes one"},
		{"message and file", "bot-sessions draft --file " + filepath.ToSlash(file) + " x", "Action: bot-sessions draft\nRepository: o/r (from the origin remote)\nProblem: the command gives a message and --file, and bot-sessions draft refuses both"},
		{"nothing", "bot-sessions draft", "Action: bot-sessions draft\nRepository: o/r (from the origin remote)\nProblem: the command lacks a message and --file, and bot-sessions draft refuses it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", tc.command, repo))
			if got := askReason(t, stdout); got != tc.want {
				t.Errorf("reason = %q, want %q", got, tc.want)
			}
		})
	}
	if _, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", "bot-sessions draft -h", repo)); stdout != "" {
		t.Errorf("help: stdout = %q, want no prompt", stdout)
	}
	t.Setenv(session.ModeEnv, "build")
	if _, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", `bot-sessions draft "Add the bug label."`, repo)); stdout != "" {
		t.Errorf("build session: stdout = %q, want no prompt", stdout)
	}
}

func TestBranchBuildPrompt(t *testing.T) {
	repo := branchRepo(t, "main")
	mustGit(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	branch := filepath.Join(t.TempDir(), "bot-sessions.exe")
	other := filepath.Join(t.TempDir(), "bot-sessions.exe")
	installed := filepath.Join(t.TempDir(), "bot-sessions.exe")
	writeFile(t, branch, "branch build")
	writeFile(t, other, "another build")
	writeFile(t, installed, "installed build")
	quoted := func(path string) string { return "'" + filepath.ToSlash(path) + "'" }
	draft := quoted(branch) + ` draft "Add the bug label."`
	t.Setenv(session.ModeEnv, "build")
	_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", draft, repo))
	assertGolden(t, "approval-branch-build-draft", strings.ReplaceAll(askReason(t, stdout), branch, "<branch>"))
	if got := Evaluate(quoted(branch)+" plan 3", "", repo, "build", installed, testCommands, nil).Request; !strings.Contains(got, "Action: bot-sessions plan\nProgram: "+branch+"\n") {
		t.Errorf("plan: request = %q, want it to name the program", got)
	}
	for _, tc := range []struct{ psExe, command string }{
		{"", `PATH="/x:$PATH" bot-sessions draft "Add the bug label."`},
		{"", `PATH+=:/x bot-sessions draft x`},
		{"", `export PATH=/x:$PATH; bot-sessions draft "Add the bug label."`},
		{"", `PATH=/x bash -c 'bot-sessions draft "Add the bug label."'`},
		{"pwsh", `$env:Path = 'C:\x;' + $env:Path; bot-sessions draft 'Add the bug label.'`},
		{"pwsh", `$env:Path+=';C:\x'; bot-sessions draft x`},
		{"", `export PATH=/x:$PATH; bot-sessions plan 3`},
		{"", `env -u PATH bot-sessions plan 3`},
		{"", `env -C . PATH=/x:$PATH bot-sessions plan 3`},
		{"", `/usr/bin/env PATH=/x:$PATH bot-sessions plan 3`},
		{"", `builtin export PATH=/x:$PATH; bot-sessions plan 3`},
		{"", `command export PATH=/x:$PATH; bot-sessions plan 3`},
		{"", `command -- export PATH=/x:$PATH; bot-sessions plan 3`},
		{"", `env -SPATH=/x:/usr/bin bot-sessions plan 3`},
		{"", `alias bot-sessions=/x/bot-sessions; bot-sessions plan 3`},
		{"", `unalias bot-sessions; bot-sessions plan 3`},
		{"pwsh", `Set-Alias bot-sessions C:\x\bot-sessions.exe; bot-sessions plan 3`},
		{"pwsh", `Remove-Item Alias:bot-sessions; bot-sessions plan 3`},
		{"pwsh", `Set-Item Env:PATH 'C:\x'; bot-sessions draft x`},
		{"pwsh", `Microsoft.PowerShell.Management\Set-Item Env:PATH 'C:\x'; bot-sessions draft x`},
		{"", `bot-sessions() { ./x "$@"; }; bot-sessions plan 3`},
		{"", `bot-sessions () { ./x "$@"; }; bot-sessions plan 3`},
		{"", `PATH=/x:$PATH:/y/bot-sessions; bot-sessions plan 3`},
		{"", `export bot-sessions PATH=/x:$PATH; bot-sessions plan 3`},
	} {
		if d := Evaluate(tc.command, tc.psExe, repo, "build", installed, testCommands, nil); d.Denial != denyChangedLookup || len(d.Actions) != 0 {
			t.Errorf("%s: denial = %q, actions = %+v, want the changed lookup denial", tc.command, d.Denial, d.Actions)
		}
	}
	for _, command := range []string{`bot-sessions restart 3 --reason "Fix the PATH lookup."`, `bot-sessions plan 3; bot-sessions -C path plan 4`} {
		if d := Evaluate(command, "", repo, "build", installed, testCommands, nil); d.Denial != "" || d.Request == "" {
			t.Errorf("%s: denial = %q, request = %q, want a prompt", command, d.Denial, d.Request)
		}
	}
	if d := Evaluate(`export PATH=/x:$PATH; `+draft, "", repo, "build", installed, testCommands, nil); d.Denial != "" || !strings.Contains(d.Request, "Program: "+branch+"\n") {
		t.Errorf("full path after a PATH change: denial = %q, request = %q, want a prompt that names the program", d.Denial, d.Request)
	}
	for _, command := range []string{`bot-sessions draft "Add the bug label."`, `bot-sessions draft "Fix the PATH lookup."`, `cat docs/path.md; bot-sessions draft "Add the bug label."`, quoted(installed) + ` draft "Add the bug label."`} {
		if got := Evaluate(command, "", repo, "build", installed, testCommands, nil).Request; got != "" {
			t.Errorf("%s: request = %q, want none", command, got)
		}
	}
	if got := Evaluate(quoted(installed)+" plan 3", "", repo, "build", installed, testCommands, nil).Request; got == "" || strings.Contains(got, "Program:") {
		t.Errorf("installed plan: request = %q, want one without the program", got)
	}
	for _, name := range []string{"newcmd", "new_cmd", "newCmd"} {
		if d := Evaluate(quoted(branch)+" "+name+" 5", "", repo, "build", installed, testCommands, nil); d.Denial != "" || len(d.Actions) != 1 || !strings.Contains(d.Request, "Action: bot-sessions "+name+"\nProgram: "+branch+"\n") {
			t.Errorf("branch build's %s: denial = %q, request = %q, want a prompt that names the program", name, d.Denial, d.Request)
		}
	}
	if got := Evaluate("go build -o "+quoted(branch)+" .", "", repo, "build", installed, testCommands, nil).Request; got != "" {
		t.Errorf("build into a path: request = %q, want none", got)
	}
	for _, command := range []string{"go build -o bot-sessions.exe .", "bot-sessions newcmd 5"} {
		if got := Evaluate(command, "", repo, "build", installed, testCommands, nil).Request; got != "" {
			t.Errorf("%s: request = %q, want none", command, got)
		}
	}
	d := Evaluate(draft, "", repo, "build", installed, testCommands, nil)
	if len(d.Actions) != 1 || d.Actions[0].Program != branch {
		t.Fatalf("actions = %+v, want one draft from %s", d.Actions, branch)
	}
	a := d.Actions[0]
	if !Matches(a, installed, testCommands, repo, a.Args, "build", nil) {
		t.Error("refused the approved branch build")
	}
	a.Program = other
	if Matches(a, installed, testCommands, repo, a.Args, "build", nil) {
		t.Error("accepted another program")
	}
}

func TestPathReadsPreserveInstalledDecisions(t *testing.T) {
	t.Parallel()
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

func TestRestartPrompt(t *testing.T) {
	t.Parallel()
	repo := branchRepo(t, "main")
	other := t.TempDir()
	prompt := func(command string) string {
		t.Helper()
		_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", command, repo))
		return askReason(t, stdout)
	}
	got := prompt("bot-sessions -C " + filepath.ToSlash(other) + " restart 14 --mode plan --fresh --reason 'The plan misses Windows.'")
	for _, want := range []string{"Action: bot-sessions restart\n", "Folder: " + filepath.Clean(other) + "\n", "Numbers: #14\n", "Mode: plan\n", "Fresh: yes", "Reason:\nThe plan misses Windows."} {
		if !strings.Contains(got, want) {
			t.Errorf("reason = %q, want it to contain %q", got, want)
		}
	}
	for _, command := range []string{"bot-sessions restart 14 --mode", "bot-sessions restart 14 16"} {
		if n := strings.Count(prompt(command), "Action: bot-sessions restart"); n != 1 {
			t.Errorf("%s: the prompt describes the restart %d times, want once", command, n)
		}
	}
	_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "PowerShell", "& 'C:/bin/bot-sessions.exe' restart 14", repo))
	if got := askReason(t, stdout); strings.Count(got, "Action: bot-sessions restart") != 1 || !strings.Contains(got, "Numbers: #14\n") {
		t.Errorf("PowerShell: reason = %q, want one restart with Numbers: #14", got)
	}
	got = prompt("bot-sessions restart 14 16")
	if want := "Numbers: #14, #16\nMode: each session's current mode"; !strings.Contains(got, want) || strings.Contains(got, "Fresh") || strings.Contains(got, "Reason") {
		t.Errorf("reason = %q, want it to contain %q, without Fresh or Reason", got, want)
	}
	for _, tc := range []struct{ command, want string }{
		{"bot-sessions restart 14:16", "Numbers: issues #14 to #16\n"},
		{"bot-sessions restart 14 --fresh", "Problem: --fresh needs --mode plan, so the command restarts nothing"},
		{"bot-sessions restart $N", "Warning: the shell expands some of the arguments"},
		{"bot-sessions restart 14 --mode", "Problem: the arguments don't parse"},
	} {
		if got := prompt(tc.command); !strings.Contains(got, tc.want) || (strings.Contains(tc.command, "fresh") && strings.Contains(got, "Fresh:")) {
			t.Errorf("%s: reason = %q, want it to contain %q", tc.command, got, tc.want)
		}
	}
	for _, command := range []string{"bot-sessions restart -h", "bot-sessions -C " + filepath.ToSlash(other) + " restart --help", "bot-sessions status"} {
		t.Run(command, func(t *testing.T) {
			if _, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", command, repo)); stdout != "" {
				t.Errorf("stdout = %q, want no prompt", stdout)
			}
		})
	}
}

func TestReviewGatePrompt(t *testing.T) {
	cwd, other := branchRepo(t, "main"), t.TempDir()
	mustGit(t, cwd, "remote", "add", "origin", "https://github.com/o/r.git")
	var lookedIn string
	old := findJob
	t.Cleanup(func() { findJob = old })
	findJob = func(dir string, id int) (roborev.Job, error) {
		lookedIn = dir
		if id == 5 {
			return roborev.Job{ID: 5, Status: "failed", GitRef: "abc"}, nil
		}
		if id != 4 {
			return roborev.Job{}, errors.New("roborev list: exit status 1: daemon is not running")
		}
		return roborev.Job{ID: 4, Status: "failed", WorktreePath: filepath.Join(dir, "issue-14"), GitRef: "dba83c31e77cf9bd0c8b929ca90e55655523c0a3", Error: "agent: claude exited:\nexit status 1 (stderr: )"}, nil
	}
	prompt := func(command string) string {
		t.Helper()
		_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", command, cwd))
		return askReason(t, stdout)
	}
	assertGolden(t, "approval-review-gate-skip", prompt("bot-sessions review-gate --skip 4"))
	otherIssue := filepath.Join(other, "issue-15")
	mustGit(t, cwd, "worktree", "add", "--detach", otherIssue, "HEAD")
	if got := prompt("bot-sessions -C \"" + filepath.ToSlash(otherIssue) + "\" review-gate --skip 5"); strings.Contains(got, "Issue:") || !strings.Contains(got, "Job: 5") {
		t.Fatalf("job without a known worktree: %s", got)
	}
	for _, tc := range []struct{ name, command, want string }{
		{"equals sign", "bot-sessions review-gate --skip=4", "Job: 4\nRef: dba83c31e77cf9bd0c8b929ca90e55655523c0a3"},
		{"expanded id", "bot-sessions review-gate --skip $ID", "Warning: the shell expands some of the arguments"},
		{"lookup error", "bot-sessions review-gate --skip 9", "Job: 9\nProblem: bot-sessions can't look the job up (roborev list: exit status 1: daemon is not running)"},
		{"bad flags", "bot-sessions review-gate --skip x", "Problem: the arguments don't parse"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := prompt(tc.command); !strings.Contains(got, tc.want) {
				t.Errorf("reason = %q, want it to contain %q", got, tc.want)
			}
		})
	}
	t.Run("dash C", func(t *testing.T) {
		prompt("bot-sessions -C " + filepath.ToSlash(other) + " review-gate --skip 4")
		if lookedIn != filepath.Clean(other) {
			t.Errorf("roborev list ran in %q, want %q", lookedIn, other)
		}
	})
	for _, command := range []string{"bot-sessions review-gate", "bot-sessions review-gate --branch", "bot-sessions review-gate -h", "bot-sessions review-gate --skip 4 --help"} {
		t.Run(command, func(t *testing.T) {
			if _, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", command, cwd)); stdout != "" {
				t.Errorf("stdout = %q, want no prompt", stdout)
			}
		})
	}
}

func TestWithoutCygpath(t *testing.T) {
	oldGoos, oldCygpath := goos, cygpath
	t.Cleanup(func() { goos, cygpath = oldGoos, oldCygpath })
	goos = "windows"
	cygpath = func(string) (string, error) { return "", errors.New("not found") }
	_, stdout, _ := runInput(t, hookInputWith("PreToolUse", "Bash", "bot-sessions issue -t T -F /tmp/body.md", t.TempDir(), ""))
	if want := "Body (from /tmp/body.md):\n(bot-sessions can't find /tmp/body.md, because cygpath couldn't convert the path)"; !strings.Contains(askReason(t, stdout), want) {
		t.Errorf("reason = %q, want it to contain %q", askReason(t, stdout), want)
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

func TestAsksDespiteChatApproval(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	body := "First line.\n\n- item"
	writeFile(t, filepath.Join(dir, "body.md"), body+"\n")
	draft := map[string]any{"type": "assistant", "message": map[string]any{"id": "m1", "role": "assistant", "content": []any{
		map[string]any{"type": "text", "text": "Repository: o/r\nTitle: Fix the approval hook\n\n```markdown\n" + body + "\n```\n\nRepository: o/r\nTitle: Document the approval hook\n\n```markdown\n" + body + "\n```"},
	}}}
	approve := map[string]any{"type": "user", "origin": map[string]string{"kind": "human"}, "message": map[string]any{"role": "user", "content": "approve"}}
	transcript := writeJSONL(t, approve, draft)
	for _, tc := range []struct {
		name    string
		command string
		titles  []string
	}{
		{"two writes", `bot-sessions issue --repo o/r --title "Fix the approval hook" --body-file body.md && bot-sessions issue --repo o/r --title "Document the approval hook" --body-file body.md`, []string{"Title: Fix the approval hook", "Title: Document the approval hook"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input, err := json.Marshal(map[string]any{
				"hook_event_name": "PreToolUse",
				"tool_name":       "Bash",
				"tool_input":      map[string]string{"command": tc.command},
				"cwd":             dir,
				"transcript_path": transcript,
			})
			if err != nil {
				t.Fatal(err)
			}
			_, stdout, _ := runInput(t, string(input))
			reason := askReason(t, stdout)
			if want := "Body (from body.md):\n" + body; !strings.Contains(reason, want) {
				t.Errorf("reason = %q, want it to contain %q", reason, want)
			}
			for _, title := range tc.titles {
				if !strings.Contains(reason, title) {
					t.Errorf("reason = %q, want it to contain %q", reason, title)
				}
			}
		})
	}
}

func TestRequiresShownPlan(t *testing.T) {
	t.Setenv(session.ModeEnv, "plan")
	dir := t.TempDir()
	const plan = "# Plan for #14\n\nBranch: `feat/x`\n\n## 1. Change x\n"
	resolve := func(_ string, args []string) (Targets, error) {
		action := "bot-sessions " + args[0]
		if args[0] == "14" {
			action = "bot-sessions build"
		}
		return Targets{Drafts: []chatcheck.Draft{{Action: action, Repo: "o/r", Plans: []chatcheck.Plan{{Path: "/repo/plans/14.draft.md", Text: plan}}}}}, nil
	}
	run := func(t *testing.T, command, transcript string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		Run(claude.Claude{}, testCommands, strings.NewReader(hookInputWith("PreToolUse", "Bash", command, dir, transcript)), &stdout, &stderr, resolve)
		return stdout.String()
	}
	unshownChat := chatTranscript(t, "The plan is ready.")
	shown := chatTranscript(t, "Here is the plan.\n\n"+plan+"\nApproving it now.")
	for _, command := range []string{"bot-sessions build 14", "bot-sessions approve 14", "bot-sessions 14"} {
		t.Run(command, func(t *testing.T) {
			reason := denyReason(t, run(t, command, unshownChat))
			if command == "bot-sessions build 14" {
				assertGolden(t, "approval-plan-unshown-deny", reason)
			}
			if !strings.HasPrefix(reason, chatcheck.DenyUnshownPlan+"\n\n") || !strings.HasSuffix(reason, "\nMissing: plan in /repo/plans/14.draft.md") {
				t.Errorf("reason = %q, want the unshown plan denial", reason)
			}
			if again := denyReason(t, run(t, command, afterDenial(t, unshownChat, command, reason))); again != reason {
				t.Errorf("rerun denial = %q, want %q", again, reason)
			}
			askReason(t, run(t, command, shown))
		})
	}
}

func TestRequiresShownDraft(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "body.md"), "Body text.\n")
	writeFile(t, filepath.Join(dir, "crlf.md"), "Line one.\r\n\r\nLine two.\r\n")
	shown := chatTranscript(t, "Repository: o/r\nTitle: Fix the approval hook\n\n```markdown\nBody text.\n```\n\n```\nLine one.\n\nLine two.\n```")
	unshownChat := chatTranscript(t, "I drafted the issue and will file it now.")
	decide := func(t *testing.T, event, command, transcript string) (code int, stdout, stderr string) {
		t.Helper()
		return runInput(t, hookInputWith(event, "Bash", command, dir, transcript))
	}
	for _, command := range []string{
		`bot-sessions issue --repo o/r --title "Fix the approval hook" --body-file body.md`,
		`bot-sessions issue --repo o/r -t "Fix the approval hook" -F crlf.md`,
		`bash -c "bot-sessions issue --repo o/r -t 'Fix the approval hook' -F body.md"`,
		`pwsh -Command "bot-sessions issue --repo o/r -t 'Fix the approval hook' -F body.md"`,
	} {
		t.Run(command, func(t *testing.T) {
			_, stdout, _ := decide(t, "PreToolUse", command, unshownChat)
			reason := unshownDenial(t, stdout)
			if !strings.Contains(reason, "\nMissing: ") {
				t.Errorf("reason = %q, want a Missing line", reason)
			}
			_, stdout, _ = decide(t, "PreToolUse", command, afterDenial(t, unshownChat, command, reason))
			if again := unshownDenial(t, stdout); again != reason {
				t.Errorf("rerun denial = %q, want %q", again, reason)
			}
			_, stdout, _ = decide(t, "PreToolUse", command, shown)
			askReason(t, stdout)
		})
	}
	t.Run("ask message", func(t *testing.T) {
		const command = `bot-sessions issue --repo o/r -t "Fix the approval hook" -F body.md`
		chat := chatTranscript(t, "Title: Fix the approval hook")
		_, stdout, _ := decide(t, "PreToolUse", command, chat)
		denial := unshownDenial(t, stdout)
		assertGolden(t, "approval-draft-unshown-deny", denial)
		_, stdout, _ = decide(t, "PreToolUse", command, afterDenial(t, chat, command, denial))
		if again := unshownDenial(t, stdout); again != denial {
			t.Errorf("rerun denial = %q, want %q", again, denial)
		}
	})
	t.Run("title missing", func(t *testing.T) {
		_, stdout, _ := decide(t, "PreToolUse", `bot-sessions issue --repo o/r -t "Fix it" -F body.md`, shown)
		if reason := unshownDenial(t, stdout); !strings.HasSuffix(reason, "\nMissing: title") {
			t.Errorf("reason = %q, want Missing: title", reason)
		}
	})
	t.Run("copied body file", func(t *testing.T) {
		const issue = "; bot-sessions issue --title T --body-file body.md"
		var outs []string
		for _, command := range []string{"cp x.md body.md" + issue, "Set-Content body.md -Value $x" + issue} {
			_, stdout, _ := runInput(t, hookInputWith("PreToolUse", "PowerShell", command, dir, unshownChat))
			denyReason(t, stdout)
			outs = append(outs, stdout)
		}
		if outs[0] != outs[1] {
			t.Errorf("cp stdout = %q, want the Set-Content stdout %q", outs[0], outs[1])
		}
	})
	t.Run("missing body file", func(t *testing.T) {
		_, stdout, _ := decide(t, "PreToolUse", `bot-sessions issue --repo o/r -t "Fix the approval hook" -F nope.md`, shown)
		if reason := denyReason(t, stdout); !strings.HasSuffix(reason, "Missing: body, which bot-sessions can't read") {
			t.Errorf("reason = %q, want Missing: body, which bot-sessions can't read", reason)
		}
	})
	for _, tc := range []struct{ tool, command string }{
		{"Bash", `bot-sessions issue --repo o/r --title "Fix the approval hook" --body-file "$F"`},
		{"Bash", `bot-sessions issue --repo o/r -t "$(cat t.txt)" -F body.md`},
		{"PowerShell", `bot-sessions issue --repo o/r --title $env:TITLE --body-file body.md`},
	} {
		t.Run("unread "+tc.command, func(t *testing.T) {
			chat := chatTranscript(t, "Fix the approval hook\n$(cat t.txt)\n$env:TITLE\n```\nBody text.\n```")
			_, stdout, _ := runInput(t, hookInputWith("PreToolUse", tc.tool, tc.command, dir, chat))
			if reason := denyReason(t, stdout); !strings.Contains(reason, chatcheck.DenyUnread) || !strings.Contains(reason, "which bot-sessions can't read") {
				t.Errorf("reason = %q, want the unread deny", reason)
			}
		})
	}
	fenced := "Run:\n```\nmake\n```"
	for _, tc := range []struct{ name, body, chat string }{
		{"body in a longer fence", fenced, "Fix the approval hook\n\n````\nRun:\n```\nmake\n```\n````"},
		{"body in a tilde fence", fenced, "Fix the approval hook\n\n~~~markdown\nRun:\n```\nmake\n```\n~~~"},
		{"body in a list item", fenced, "- Title: Fix the approval hook\n- Body:\n\n    ````\n    Run:\n    ```\n    make\n    ```\n    ````"},
		{"body after an HTML comment", fenced, "Fix the approval hook\n\n<!--\nnote\n-->\n\n````\nRun:\n```\nmake\n```\n````"},
		{"body with a line of mixed fence characters", "Run:\n``` ``\nmake", "Fix the approval hook\n\n```\nRun:\n``` ``\nmake\n```"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeFile(t, filepath.Join(dir, "fenced.md"), tc.body)
			_, stdout, _ := decide(t, "PreToolUse", `bot-sessions issue --repo o/r -t "Fix the approval hook" -F fenced.md`, chatTranscript(t, tc.chat))
			if reason := askReason(t, stdout); strings.HasPrefix(reason, chatcheck.UnshownWarning) {
				t.Errorf("reason = %q, want it without the unshown draft warning", reason)
			}
		})
	}
	for _, tc := range []struct{ name, chat string }{
		{"body as prose", "Title: Fix the approval hook\n\nLine one.\n\nLine two."},
		{"body split across fences", "Fix the approval hook\n\n```\nLine one.\n```\n\n```\nLine two.\n```"},
		{"body in a fence inside an HTML comment", "Fix the approval hook\n\n<!--\n```\nLine one.\n\nLine two.\n```\n-->"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, stdout, _ := decide(t, "PreToolUse", `bot-sessions issue --repo o/r -t "Fix the approval hook" -F crlf.md`, chatTranscript(t, tc.chat))
			if reason := unshownDenial(t, stdout); !strings.HasSuffix(reason, "\nMissing: body") {
				t.Errorf("reason = %q, want Missing: body", reason)
			}
		})
	}
	t.Run("unread message", func(t *testing.T) {
		_, stdout, _ := decide(t, "PreToolUse", `bot-sessions issue --repo o/r -t "Fix the approval hook" -F "$F"`, shown)
		assertGolden(t, "approval-draft-unread", denyReason(t, stdout))
	})
	const create = `bot-sessions issue --repo o/r -t "Fix the approval hook" -F body.md`
	t.Run("fence left open in an earlier message", func(t *testing.T) {
		say := func(text string) map[string]any {
			return map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}}
		}
		prompt := map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "file it"}}
		_, stdout, _ := decide(t, "PreToolUse", create, writeJSONL(t, prompt, say("Fix the approval hook\n\nDraft:\n```"), say("Body text.")))
		if reason := unshownDenial(t, stdout); !strings.HasSuffix(reason, "\nMissing: body") {
			t.Errorf("reason = %q, want Missing: body", reason)
		}
		_, stdout, _ = decide(t, "PreToolUse", create, writeJSONL(t, prompt, say("Fix the approval hook\n\nDraft:"), say("```\nBody text.\n```")))
		if reason := askReason(t, stdout); strings.HasPrefix(reason, chatcheck.UnshownWarning) {
			t.Errorf("reason = %q, want it without the unshown draft warning", reason)
		}
	})
	t.Run("earlier turn", func(t *testing.T) {
		earlier := writeJSONL(t,
			map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "draft it"}},
			map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Fix the approval hook\n\n```\nBody text.\n```"}}}},
			map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "file it"}},
			map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Filing it."}}}},
		)
		_, stdout, _ := decide(t, "PreToolUse", create, earlier)
		unshownDenial(t, stdout)
	})
	t.Run("skill", func(t *testing.T) {
		code, stdout, stderr := decide(t, "PreSkillShellCommand", create, unshownChat)
		if code != 2 || stdout != "" || !strings.Contains(stderr, chatcheck.DenyUnshown) {
			t.Errorf("exit code = %d, stdout = %q, stderr = %q, want the unshown draft denial", code, stdout, stderr)
		}
	})
	for name, transcript := range map[string]string{"no transcript path": "", "missing transcript": filepath.Join(dir, "missing.jsonl")} {
		t.Run(name, func(t *testing.T) {
			_, stdout, _ := decide(t, "PreToolUse", create, transcript)
			if reason, want := askReason(t, stdout), chatcheck.NoChatWarning+"\n\nAction: bot-sessions issue\n"; !strings.HasPrefix(reason, want) {
				t.Errorf("reason = %q, want it to start with %q", reason, want)
			}
		})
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

func TestSharedDecision(t *testing.T) {
	dir := branchRepo(t, "main")
	mustGit(t, dir, "remote", "add", "origin", "https://github.com/o/r.git")
	other := branchRepo(t, "main")
	mustGit(t, other, "remote", "add", "origin", "https://github.com/o/other.git")
	command := "bot-sessions status && bash -c 'bot-sessions plan 4; bot-sessions plan 4'; bot-sessions -C \"" + filepath.ToSlash(other) + "\" merge 5"
	plan := "Action: bot-sessions plan\nRepository: o/r (from the origin remote)\nArguments: #4"
	merge := "Action: bot-sessions merge\nRepository: o/other (from the origin remote)\nArguments: #5"
	want := strings.Join([]string{plan, plan, merge}, "\n\n")
	t.Setenv(session.ModeEnv, "")
	d := Evaluate(command, "", dir, "", "", testCommands, nil)
	_, out, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", command, dir))
	if d.Denial != "" || d.Request != want || len(d.Actions) != 3 || d.Actions[2].Dir != other || askReason(t, out) != want {
		t.Fatalf("decision %+v, Claude %s, want %s", d, out, want)
	}
	if d := Evaluate(command+"; bot-sessions issue --title T --body-file x", "", dir, "build", "", testCommands, nil); d.Denial != session.DenyIssueCreate("build") || d.Request != "" {
		t.Errorf("forbidden compound: %+v", d)
	}
	if d := Evaluate("bot-sessions status", "", dir, "build", "", testCommands, nil); d.Request != "" || d.Denial != "" || len(d.Actions) != 0 {
		t.Errorf("read: %+v", d)
	}
}

func TestAutoSkipsPrompt(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "body.md"), "Body text.\n")
	auto := func(_ string, args []string) (Targets, error) {
		return Targets{Auto: args[0] == "merge" || args[0] == "issue"}, nil
	}
	asks := func(string, []string) (Targets, error) { return Targets{}, nil }
	run := func(resolve Resolver, command, transcript string) (int, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := Run(claude.Claude{}, testCommands, strings.NewReader(hookInputWith("PreToolUse", "Bash", command, dir, transcript)), &stdout, &stderr, resolve)
		return code, stdout.String()
	}
	if code, out := run(auto, "bot-sessions merge 5", ""); code != 0 || out != "" {
		t.Errorf("auto merge: exit code %d, stdout %q; want 0 and no output", code, out)
	}
	_, out := run(asks, "bot-sessions merge 5", "")
	askReason(t, out)
	_, out = run(auto, "bot-sessions merge 5 && bot-sessions submit 5", "")
	askReason(t, out)
	_, out = run(auto, "bot-sessions merge 5; cat cmds.txt | sh", "")
	askReason(t, out)
	const issue = `bot-sessions issue --repo o/r -t "Fix the approval hook" -F body.md`
	_, out = run(auto, issue, chatTranscript(t, "I will file it now."))
	unshownDenial(t, out)
	_, out = run(auto, issue, "")
	if reason := askReason(t, out); !strings.HasPrefix(reason, chatcheck.NoChatWarning) {
		t.Errorf("auto issue without a transcript: reason = %q, want the warning", reason)
	}
	shown := chatTranscript(t, "Repository: o/r\nTitle: Fix the approval hook\n\n```markdown\nBody text.\n```")
	if code, out := run(auto, issue, shown); code != 0 || out != "" {
		t.Errorf("auto issue: exit code %d, stdout %q; want 0 and no output", code, out)
	}
	_, out = run(asks, issue, shown)
	askReason(t, out)
}
