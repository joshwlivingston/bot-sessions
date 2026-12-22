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
		{"bot-sessions issue help after a variable", "PreToolUse", "Bash", "bot-sessions issue --title $X --help", "deny"},
		{"bot-sessions issue help in a PowerShell splat", "PreToolUse", "PowerShell", "bot-sessions issue @a --help", "deny"},
		{"bot-sessions expanded command word", "PreToolUse", "Bash", "bot-sessions $C --title T --body-file b.md", "deny"},
		{"bot-sessions issue expanded argument", "PreToolUse", "Bash", "bot-sessions issue $X --title T --body-file b.md", "deny"},
		{"bot-sessions issue arguments in a PowerShell splat", "PreToolUse", "PowerShell", "bot-sessions issue @a --title T --body-file b.md", "deny"},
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

func TestDryRunInCompoundCommand(t *testing.T) {
	repo := branchRepo(t, "main")
	_, stdout, _ := runInput(t, hookInput(t, "PreToolUse", "Bash", "bot-sessions --dry-run 41 && bot-sessions 42", repo))
	reason := askReason(t, stdout)
	if !strings.Contains(reason, "Arguments: #42") || strings.Contains(reason, "#41") {
		t.Errorf("reason = %q, want a prompt for #42 only", reason)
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
