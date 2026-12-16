package guard

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/roborev"
)

var update = flag.Bool("update", false, "rewrite testdata/*.golden")

// TestMain runs the tests as a draft session, where guard asks before an
// issue is filed, with pwsh 7.3 as the PowerShell tool's program. Tests of
// other sessions set ModeEnv themselves, and stubPowerShell picks another
// PowerShell.
func TestMain(m *testing.M) {
	os.Setenv(ModeEnv, "draft")
	findPwsh = func() bool { return true }
	psArgumentPassing = func() (string, error) { return "Standard\n", nil }
	chatWait = 0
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

// runGuardInput runs guard with input on stdin and returns its exit code,
// stdout and stderr.
func runGuardInput(t *testing.T, input string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(strings.NewReader(input), &stdout, &stderr)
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
	_, drafts, _ := guardReason(command, psExe, cwd)
	var shown []string
	for _, d := range drafts {
		for _, title := range d.titles {
			shown = append(shown, title.text)
		}
		for _, body := range d.bodies {
			fence := "```"
			for strings.Contains(body.text, fence) {
				fence += "`"
			}
			shown = append(shown, fence+"\n"+body.text+"\n"+fence)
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

func TestGuardDecisions(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "f.md"), "F body.\n")
	writeFile(t, filepath.Join(dir, "b.md"), "B body.\n")
	for _, tc := range []struct {
		name, event, tool, command, want string
	}{
		{"issue view", "PreToolUse", "Bash", "gh issue view 1", "none"},
		{"issue list with repo", "PreToolUse", "Bash", "gh -R o/r issue list --state open", "none"},
		{"api GET", "PreToolUse", "Bash", "gh api --method GET repos/o/r/issues -f state=open", "none"},
		{"api plain", "PreToolUse", "Bash", "gh api repos/o/r/issues/1/parent --jq .number", "none"},
		{"help", "PreToolUse", "Bash", "gh issue create --help", "none"},
		{"not gh", "PreToolUse", "Bash", "echo create && git status", "none"},
		{"git push in a message", "PreToolUse", "Bash", `git commit -m "push the fix"`, "none"},
		{"issue create", "PreToolUse", "Bash", `gh issue create --title "T" --body-file f.md`, "ask"},
		{"issue close", "PreToolUse", "Bash", "gh issue close 5", "ask"},
		{"label create", "PreToolUse", "Bash", "gh label create bug", "ask"},
		{"pr merge", "PreToolUse", "Bash", "gh pr merge 3 --squash", "ask"},
		{"unlisted command", "PreToolUse", "Bash", "gh repo delete o/r --yes", "ask"},
		{"api POST", "PreToolUse", "Bash", "gh api -X POST repos/o/r/issues", "ask"},
		{"api glued lowercase method", "PreToolUse", "Bash", "gh api -Xpost repos/o/r/issues", "ask"},
		{"api field", "PreToolUse", "Bash", "gh api repos/o/r/labels -f name=x", "ask"},
		{"api input", "PreToolUse", "Bash", "gh api repos/o/r/issues --input f.json", "deny"},
		{"after other commands", "PreToolUse", "Bash", "cd /x && git status; gh pr comment 2 -b hi", "ask"},
		{"in a substitution", "PreToolUse", "Bash", `echo "$(gh issue comment 1 -b x)"`, "ask"},
		{"in backticks", "PreToolUse", "Bash", "echo `gh issue close 1`", "ask"},
		{"behind env", "PreToolUse", "Bash", "GH_TOKEN=x env gh issue edit 1 --title y", "ask"},
		{"windows path", "PreToolUse", "Bash", `"C:/Program Files/GitHub CLI/gh.exe" pr create`, "ask"},
		{"git push", "PreToolUse", "Bash", "git -C " + dir + " push -u origin feat/x", "ask"},
		{"unparsable", "PreToolUse", "Bash", `gh issue create --title "x`, "ask"},
		{"unparsable read", "PreToolUse", "Bash", `gh issue view "x`, "none"},
		{"powershell view", "PreToolUse", "PowerShell", "gh issue view 1 --json title", "none"},
		{"powershell create", "PreToolUse", "PowerShell", "& gh issue create --title 'T' --body-file f.md", "ask"},
		{"powershell script block", "PreToolUse", "PowerShell", "1,2 | ForEach-Object { gh issue close $_ }", "ask"},
		{"powershell here-string", "PreToolUse", "PowerShell", "$b = @'\ngh issue view\n'@; gh pr edit 2 --body $b", "deny"},
		{"powershell backtick", "PreToolUse", "PowerShell", "gh issue `\n  comment 1 -b x", "ask"},
		{"monitor", "PreToolUse", "Monitor", "gh pr comment 1 -b x", "ask"},
		{"bash -c", "PreToolUse", "Bash", `bash -lc "gh issue close 1"`, "ask"},
		{"bash -c read", "PreToolUse", "Bash", `bash -c "gh issue view 1"`, "none"},
		{"eval", "PreToolUse", "Bash", `eval "gh pr merge 3"`, "ask"},
		{"unquoted heredoc", "PreToolUse", "Bash", "cat <<EOF\n$(gh issue close 1)\nEOF", "ask"},
		{"quoted heredoc", "PreToolUse", "Bash", "cat > f.md <<'EOF'\nRun gh issue close 1 later.\nEOF", "none"},
		{"unquoted heredoc skips a review", "PreToolUse", "Bash", "cat <<EOF\n$(bot-sessions review-gate --skip 4)\nEOF", "ask"},
		{"unquoted heredoc runs the gate", "PreToolUse", "Bash", "cat <<EOF\n$(bot-sessions review-gate --branch)\nEOF", "none"},
		{"cmd /c", "PreToolUse", "Bash", `cmd /c "gh issue close 1"`, "ask"},
		{"pwsh -Command", "PreToolUse", "PowerShell", `pwsh -NoProfile -Command "gh issue close 1"`, "ask"},
		{"pwsh -EncodedCommand", "PreToolUse", "PowerShell", "pwsh -EncodedCommand ZwBoACAAaQBzAHMAdQBlACAAYwBsAG8AcwBlACAAMQA=", "ask"},
		{"pwsh bad encoding", "PreToolUse", "PowerShell", "pwsh -ec !!!", "ask"},
		{"Invoke-Expression", "PreToolUse", "PowerShell", `Invoke-Expression 'gh pr merge 3'`, "ask"},
		{"expandable here-string", "PreToolUse", "PowerShell", "$x = @\"\n$(gh issue close 1)\n\"@", "ask"},
		{"trailing @", "PreToolUse", "PowerShell", "echo hi; @", "none"},
		{"bash reads a heredoc", "PreToolUse", "Bash", "bash <<'EOF'\ngh pr merge 3\nEOF", "ask"},
		{"bash reads a heredoc read", "PreToolUse", "Bash", "bash <<'EOF'\ngh pr view 3\nEOF", "none"},
		{"echo into sh", "PreToolUse", "Bash", "echo 'gh issue close 1' | sh", "ask"},
		{"unknown pipe into sh", "PreToolUse", "Bash", "cat cmds.txt | sh", "ask"},
		{"script written earlier", "PreToolUse", "Bash", "cat > x.sh <<'EOF'\ngh issue close 1\nEOF\nbash x.sh", "ask"},
		{"script file from elsewhere", "PreToolUse", "Bash", "bash build.sh && gh issue view 1", "none"},
		{"bash -s with operands", "PreToolUse", "Bash", "bash -s -- x <<'EOF'\ngh pr merge 3\nEOF", "ask"},
		{"bash -o value", "PreToolUse", "Bash", "bash -euo pipefail <<'EOF'\ngh pr merge 3\nEOF", "ask"},
		{"bash reads a written file", "PreToolUse", "Bash", "cat > x.sh <<'EOF'\ngh issue close 1\nEOF\nbash < x.sh", "ask"},
		{"graphql query", "PreToolUse", "Bash", `gh api --hostname github.com graphql -F owner={owner} -F name={repo} -f query='query($owner: String!, $name: String!) { repository(owner: $owner, name: $name) { nameWithOwner n5: issueOrPullRequest(number: 5) { __typename } } }'`, "none"},
		{"graphql query from a quoted heredoc", "PreToolUse", "Bash", "gh api graphql -f query=\"$(cat <<'EOF'\n{ viewer { login } }\nEOF\n)\"", "none"},
		{"graphql query in PowerShell", "PreToolUse", "PowerShell", `gh api graphql -f 'query={ viewer { login } }'`, "none"},
		{"graphql mutation in a string", "PreToolUse", "Bash", `gh api graphql -f query='{ search(query: "mutation", type: ISSUE, first: 1) { issueCount } } # subscription'`, "none"},
		{"graphql mutation", "PreToolUse", "Bash", `gh api graphql -f query='mutation { addStar(input: {starrableId: "x"}) { clientMutationId } }'`, "ask"},
		{"graphql subscription", "PreToolUse", "Bash", `gh api graphql -f query='subscription { x }'`, "ask"},
		{"graphql shell variable", "PreToolUse", "Bash", `gh api graphql -f query="$Q"`, "deny"},
		{"graphql variable in double quotes", "PreToolUse", "Bash", `gh api graphql -f query="query(\$a: String!) { x(a: $a) }"`, "deny"},
		{"graphql PowerShell variable", "PreToolUse", "PowerShell", `gh api graphql -f "query=$q"`, "deny"},
		{"graphql brace expansion", "PreToolUse", "Bash", `gh api graphql -f 'query={ x }' {-F,'query=mutation { y }'}`, "ask"},
		{"graphql unquoted variable", "PreToolUse", "Bash", `gh api graphql -f 'query={ x }' -F owner=$O`, "ask"},
		{"graphql query from an unquoted heredoc", "PreToolUse", "Bash", "gh api graphql -f query=\"$(cat <<EOF\n{ viewer { login } }\nEOF\n)\"", "deny"},
		{"graphql query from a file", "PreToolUse", "Bash", `gh api graphql -F query=@q.graphql`, "deny"},
		{"graphql input", "PreToolUse", "Bash", `gh api graphql --input q.json`, "deny"},
		{"graphql two queries", "PreToolUse", "Bash", `gh api graphql -f 'query={ x }' -f 'query={ y }'`, "ask"},
		{"graphql without a query", "PreToolUse", "Bash", `gh api graphql -f owner=o`, "ask"},
		{"graphql stop-parsing token", "PreToolUse", "PowerShell", `gh api graphql --% -f query=%Q%`, "ask"},
		{"graphql combined short flags", "PreToolUse", "Bash", `gh api graphql -f 'query={ viewer { login } }' -if 'query=mutation { x }'`, "ask"},
		{"graphql short flag with equals", "PreToolUse", "Bash", `gh api graphql -f 'query={ x }' -f='query=mutation { x }'`, "ask"},
		{"graphql typed short flag with equals", "PreToolUse", "Bash", `gh api graphql -F=query=@m.graphql`, "deny"},
		{"graphql unknown flag", "PreToolUse", "Bash", `gh api graphql -f 'query={ x }' -H 'Accept: x'`, "ask"},
		{"graphql glued method", "PreToolUse", "Bash", `gh api graphql -XPOST --jq .data -fquery='{ x }'`, "none"},
		{"graphql unterminated string", "PreToolUse", "Bash", `gh api graphql -f 'query={ x(a: "y) }'`, "ask"},
		{"bot-sessions issue create", "PreToolUse", "Bash", "bot-sessions issue create --title T --body-file b.md --blocked-by 84", "ask"},
		{"bot-sessions issue create in PowerShell", "PreToolUse", "PowerShell", "& 'C:/bin/bot-sessions.exe' issue create --title T --body-file b.md", "ask"},
		{"bot-sessions issue create help", "PreToolUse", "Bash", "bot-sessions issue create --help", "none"},
		{"bot-sessions issue create help false", "PreToolUse", "Bash", "bot-sessions issue create --title T --body-file b.md --help=false", "ask"},
		{"bot-sessions issue create short help false", "PreToolUse", "Bash", "bot-sessions issue create --title T --body-file b.md -h=false", "ask"},
		{"bot-sessions issue create help after a variable", "PreToolUse", "Bash", "bot-sessions issue create --title $X --help", "ask"},
		{"bot-sessions issue create help in a PowerShell splat", "PreToolUse", "PowerShell", "bot-sessions issue create @a --help", "ask"},
		{"bot-sessions expanded subcommand", "PreToolUse", "Bash", "bot-sessions $C --title T --body-file b.md", "ask"},
		{"bot-sessions issue expanded subcommand", "PreToolUse", "Bash", "bot-sessions issue $X --title T --body-file b.md", "ask"},
		{"bot-sessions expanded issue word", "PreToolUse", "Bash", "bot-sessions $X create --title T --body-file b.md", "ask"},
		{"bot-sessions issue subcommand in a PowerShell splat", "PreToolUse", "PowerShell", "bot-sessions issue @a --title T --body-file b.md", "ask"},
		{"bot-sessions issue without create", "PreToolUse", "Bash", "bot-sessions issue --title T --body-file b.md", "none"},
		{"bot-sessions status", "PreToolUse", "Bash", "bot-sessions status", "none"},
		{"unparsable bot-sessions issue create", "PreToolUse", "Bash", `bot-sessions issue create --title "T`, "ask"},
		{"skill read", "PreSkillShellCommand", "Bash", "gh issue list", "none"},
		{"skill write", "PreSkillShellCommand", "Bash", "gh issue create -t x -b y", "block"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := guardDecision(t, tc.event, tc.tool, tc.command, dir); got != tc.want {
				t.Errorf("decision = %s, want %s", got, tc.want)
			}
		})
	}
}

// guardDecision runs guard on command and returns none, ask or block.
func guardDecision(t *testing.T, event, tool, command, dir string) string {
	t.Helper()
	code, stdout, stderr := runGuardInput(t, hookInput(t, event, tool, command, dir))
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

// unshownReason returns the reason when stdout asks with the unshown draft
// warning, and fails otherwise.
func unshownReason(t *testing.T, stdout string) string {
	t.Helper()
	reason := askReason(t, stdout)
	if !strings.HasPrefix(reason, unshownWarning+"\n\n") {
		t.Errorf("reason = %q, want it to start with the unshown draft warning", reason)
	}
	return reason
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

func TestGuardQuotePrompts(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "body.md"), "Line one.\n\n- item\n")
	ghQuote := `gh issue comment 4 --repo o/r --body 'x" --repo other/r "y'`
	issueQuote := `bot-sessions issue create --repo o/r --title 'a "b" c' --body-file body.md`
	for _, tc := range []struct {
		name, tool, command string
		pwsh                bool
	}{
		{"gh-quote-ps51", "PowerShell", ghQuote, false},
		{"gh-quote-ps73", "PowerShell", ghQuote, true},
		{"bot-sessions-issue-quote-ps51", "PowerShell", issueQuote, false},
		{"bot-sessions-issue-quote-ps73", "PowerShell", issueQuote, true},
		{"gh-quote-legacy-in-line", "PowerShell", "$PSNativeCommandArgumentPassing = 'Legacy'; " + ghQuote, true},
		{"gh-quote-inner-powershell", "Bash", `powershell -Command "gh issue close 4 --repo o/r --comment 'a\"b'"`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubPowerShell(t, tc.pwsh, "Standard\n", nil)
			_, stdout, stderr := runGuardInput(t, hookInput(t, "PreToolUse", tc.tool, tc.command, dir))
			if stderr != "" {
				t.Errorf("stderr = %q", stderr)
			}
			assertGolden(t, "guard-"+tc.name, askReason(t, stdout))
		})
	}
}

func TestGuardGraphqlQuote(t *testing.T) {
	dir := t.TempDir()
	query := `gh api graphql -f 'query={ a } " -F query=@m.graphql -F x="'`
	for _, tc := range []struct {
		name, prefix, out, want string
		pwsh                    bool
	}{
		{"Windows PowerShell", "", "", "ask", false},
		{"pwsh before 7.3", "", "", "ask", true},
		{"pwsh Legacy", "", "Legacy\n", "ask", true},
		{"pwsh Standard", "", "Standard\n", "none", true},
		{"pwsh Windows", "", "Windows\n", "none", true},
		{"line sets Legacy", "$PSNativeCommandArgumentPassing = 'Legacy'; ", "Standard\n", "ask", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubPowerShell(t, tc.pwsh, tc.out, nil)
			if got := guardDecision(t, "PreToolUse", "PowerShell", tc.prefix+query, dir); got != tc.want {
				t.Errorf("decision = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestGuardDeniesIssueCreationOutsideDraftSessions(t *testing.T) {
	dir := t.TempDir()
	for _, mode := range []string{"", "plan", "build"} {
		for _, tc := range []struct{ name, tool, command string }{
			{"gh issue create", "Bash", `gh issue create --title T --body-file f.md`},
			{"bot-sessions issue create", "Bash", "bot-sessions issue create --title T --body-file b.md"},
			{"bot-sessions -C", "Bash", "bot-sessions -C /x -C y issue create --title T --body-file b.md"},
			{"unparsable bot-sessions -C", "Bash", `bot-sessions -C x issue create --title "T`},
			{"unparsable bot-sessions -C with a space", "Bash", `bot-sessions -C "C:/My Projects/app" -C 'b c' issue create --title "T`},
			{"PowerShell", "PowerShell", "& 'C:/bin/bot-sessions.exe' issue create --title T --body-file b.md"},
			{"bash -c", "Bash", `bash -c "gh issue create -t T -b B"`},
			{"after a read", "Bash", "gh issue view 1 && gh issue create -t T -b B"},
			{"gh issue new", "Bash", "gh issue new -t T -b B"},
			{"REST", "Bash", "gh api repos/o/r/issues -f title=T"},
			{"REST with leading slash", "Bash", "gh api -X POST /repos/o/r/issues --input i.json"},
			{"REST full URL", "Bash", "gh api https://api.github.com/repos/o/r/issues -f title=T"},
			{"REST GitHub Enterprise URL", "Bash", "gh api -X POST https://ghe.example.com/api/v3/repos/o/r/issues --input i.json"},
			{"REST after -i", "Bash", "gh api -i -f title=T repos/o/r/issues"},
			{"REST after a grouped -i", "Bash", "gh api -if title=T repos/o/r/issues"},
			{"GraphQL", "Bash", `gh api graphql -f query='mutation { createIssue(input: {repositoryId: "x", title: "T"}) { issue { number } } }'`},
			{"GraphQL with leading slash", "Bash", `gh api /graphql -f query='mutation { createIssue(input: {repositoryId: "x", title: "T"}) { issue { number } } }'`},
			{"GraphQL full URL", "Bash", `gh api https://api.github.com/graphql -f query='mutation { createIssue(input: {repositoryId: "x", title: "T"}) { issue { number } } }'`},
			{"GraphQL GitHub Enterprise URL", "Bash", `gh api https://ghe.example.com/api/graphql -f query='mutation { createIssue(input: {repositoryId: "x", title: "T"}) { issue { number } } }'`},
			{"substitution", "Bash", "x=$(gh issue create -t T -b B)"},
			{"unquoted heredoc", "Bash", "cat <<EOF\n$(gh issue create -t T -b B)\nEOF"},
			{"unparsable", "Bash", `gh issue create --title "x`},
		} {
			t.Run(mode+" "+tc.name, func(t *testing.T) {
				t.Setenv(ModeEnv, mode)
				code, stdout, stderr := runGuardInput(t, hookInput(t, "PreToolUse", tc.tool, tc.command, dir))
				if code != 0 || stderr != "" {
					t.Fatalf("exit code = %d, stderr = %q", code, stderr)
				}
				assertGolden(t, "guard-issue-create-denied", denyReason(t, stdout))
			})
		}
	}
	t.Run("skill", func(t *testing.T) {
		t.Setenv(ModeEnv, "")
		code, stdout, stderr := runGuardInput(t, hookInput(t, "PreSkillShellCommand", "Bash", "gh issue create -t T -b B", dir))
		if code != 2 || stdout != "" || !strings.Contains(stderr, "bot-sessions draft") {
			t.Errorf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
		}
	})
	for _, command := range []string{
		"gh issue edit 1 --title T",
		"gh api repos/o/r/issues/1/comments -f body=B",
		"gh api https://api.github.com/repos/o/r/issues/1/comments -f body=B",
		"gh api -X PATCH repos/o/r/issues/1 -f state=closed",
		"gh pr comment 1 -b \"$(cat <<'EOF'\nRun the issue create step, then file it.\nEOF\n)\"",
		`gh api graphql -f query='mutation($b: String!) { addComment(input: {subjectId: "x", body: $b}) { clientMutationId } }' -f b='Run gh issue new.'`,
		`gh api https://api.github.com/graphql -f query='{ viewer { login } }'`,
		`gh api /graphql -f query='{ viewer { login } }'`,
	} {
		t.Run("other write "+command, func(t *testing.T) {
			t.Setenv(ModeEnv, "build")
			_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", command, dir))
			askReason(t, stdout)
		})
	}
}

func TestGuardLetsIssueDraftRun(t *testing.T) {
	dir := t.TempDir()
	for _, mode := range []string{"", "build", "draft"} {
		for _, command := range []string{
			`bot-sessions issue draft "The README skips install."`,
			"bot-sessions issue draft --file x.md",
			`bot-sessions draft "The README skips install."`,
			"bot-sessions draft --file x.md",
			`bot-sessions draft "Fix the issue in the plan step."`,
		} {
			t.Run(mode+" "+command, func(t *testing.T) {
				t.Setenv(ModeEnv, mode)
				code, stdout, stderr := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", command, dir))
				if code != 0 || stdout != "" || stderr != "" {
					t.Errorf("exit code = %d, stdout = %q, stderr = %q, want no output", code, stdout, stderr)
				}
			})
		}
	}
}

func TestGuardAsksOnBadInput(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"not json", `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"cmd":"x"}}`} {
		code, stdout, _ := runGuardInput(t, input)
		if code != 0 {
			t.Fatalf("exit code = %d", code)
		}
		if reason := askReason(t, stdout); !strings.Contains(reason, "asks") {
			t.Errorf("reason = %q", reason)
		}
	}
}

var commitHash = regexp.MustCompile(`(?m)^[0-9a-f]{7,40} `)

func TestGuardPromptText(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "body.md"), []byte("Line one.\n\n- item\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "input.json"), []byte(`{"title":"T","body":"B"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repo := branchRepo(t, "feat/x")
	mustGit(t, repo, "remote", "add", "origin", "https://example.com/o/r.git")
	mustGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "feat: add x")
	for _, tc := range []struct{ name, tool, command, cwd string }{
		{"issue-create-body-file", "Bash", `gh issue create --title "Fix the thing" --label bug -l docs --body-file body.md`, dir},
		{"pr-create-body", "PowerShell", `gh pr create --title 'feat: x' --body "One.` + "`n" + `Two."`, dir},
		{"heredoc", "Bash", "gh issue comment 4 --body \"$(cat <<'EOF'\nFirst line.\n\nSecond line.\nEOF\n)\"", dir},
		{"stdin-here-string", "PowerShell", "@'\nFrom a here-string.\n'@ | gh issue create -t T -F -", dir},
		{"stdin-here-string-quote-dollar", "PowerShell", "@'\nRun \"$env:X\" first.\n'@ | gh issue create -t T -F -", dir},
		{"set-content-single-quoted-dollar", "PowerShell", "Set-Content -Path body.md -Value 'Costs $5.'; gh issue create -t T -F body.md", dir},
		{"stdin-unknown", "Bash", "cat body.md | gh issue create -t T --body-file -", dir},
		{"missing-body-file", "Bash", "gh issue create -t T -F nope.md", dir},
		{"api-post", "Bash", "cd " + filepath.ToSlash(dir) + " && gh api -X POST repos/o/r/issues --input input.json -f note=hi", ""},
		{"label-create", "Bash", `gh label create blocked --description "Waits on another issue" --color FF0000`, dir},
		{"git-push", "Bash", "git push -u origin feat/x", repo},
		{"pr-create-head", "Bash", "gh pr create -R o/r -H feat/x -t T -b B", dir},
		{"bot-sessions-issue", "Bash", `bot-sessions issue create --repo o/r --title "Fix the thing" --label bug --label docs --body-file body.md --blocked-by 84 --blocked-by a/b#12 --parent 135`, dir},
		{"bot-sessions-issue-expanded", "Bash", `bot-sessions issue create --repo $R --title T --body-file body.md`, dir},
		{"bot-sessions-issue-expanded-help", "Bash", `bot-sessions issue create --title $X --help`, dir},
		{"bot-sessions-issue-expanded-issue-word", "Bash", `bot-sessions $X create --repo o/r --title T --body-file body.md`, dir},
		{"bot-sessions-issue-bad-flags", "Bash", `bot-sessions issue create --title T --body-file body.md --parent x`, dir},
		{"bot-sessions-issue-single-dash", "Bash", `bot-sessions issue create -title x --body-file body.md`, dir},
		{"bot-sessions-issue-short-flags", "Bash", `bot-sessions issue create -R o/r -t "Fix the thing" -F body.md -l bug -l docs -B 84 -B a/b#12 -P 135`, dir},
		{"gh-expanded-body", "Bash", `gh issue comment 4 --repo o/r --body $B`, dir},
		{"gh-expanded-repo", "PowerShell", `gh issue close 4 --repo $R`, dir},
		{"gh-expanded-gh-repo", "Bash", `GH_REPO=$R gh issue close 4`, dir},
		{"gh-expanded-env", "Bash", `env $V gh issue close 4 --repo o/r`, dir},
		{"several-writes", "Bash", `gh issue close 4 --repo o/r --comment "Done in #5." && gh api --method POST repos/o/r/issues/6/dependencies/blocked_by -F issue_id=123 && gh issue close 7 --repo o/r`, dir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := hookInput(t, "PreToolUse", tc.tool, tc.command, tc.cwd)
			// The chat can't show a body that guard can't read.
			if tc.name == "stdin-unknown" || tc.name == "missing-body-file" || tc.name == "gh-expanded-body" {
				input = hookInputWith("PreToolUse", tc.tool, tc.command, tc.cwd, "")
			}
			_, stdout, stderr := runGuardInput(t, input)
			if stderr != "" {
				t.Errorf("stderr = %q", stderr)
			}
			reason := askReason(t, stdout)
			reason = filepath.ToSlash(strings.ReplaceAll(reason, dir, "<dir>"))
			reason = commitHash.ReplaceAllString(reason, "<hash> ")
			assertGolden(t, "guard-"+tc.name, reason)
		})
	}
}

func TestGuardBotSessionsDashC(t *testing.T) {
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
			// guard can't find the body, so the chat can't show it.
			input = hookInputWith("PreToolUse", tool, command, cwd, "")
		}
		_, stdout, stderr := runGuardInput(t, input)
		if stderr != "" {
			t.Errorf("stderr = %q", stderr)
		}
		return askReason(t, stdout)
	}
	control := prompt("Bash", "bot-sessions issue create --title T --body-file body.md", repo)
	assertGolden(t, "guard-bot-sessions-issue-dash-c", control)
	slash := filepath.ToSlash(repo)
	for _, tc := range []struct{ name, tool, command string }{
		{"Bash", "Bash", "bot-sessions -C " + slash + " issue create --title T --body-file body.md"},
		{"PowerShell", "PowerShell", "bot-sessions -C '" + repo + "' issue create --title T --body-file body.md"},
		{"repeated", "Bash", "bot-sessions -C " + filepath.ToSlash(parent) + " -C " + name + " issue create --title T --body-file body.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := prompt(tc.tool, tc.command, other); got != control {
				t.Errorf("prompt from another folder =\n%s\nwant\n%s", got, control)
			}
		})
	}
	t.Run("expanded folder", func(t *testing.T) {
		got := prompt("Bash", "bot-sessions -C $D issue create --title T --body-file body.md", other)
		if !strings.Contains(got, "Warning: the shell expands some of the arguments") {
			t.Errorf("prompt = %q, want the expansion warning", got)
		}
	})
	t.Run("unconverted folder", func(t *testing.T) {
		oldGoos, oldCygpath := goos, cygpath
		t.Cleanup(func() { goos, cygpath = oldGoos, oldCygpath })
		goos = "windows"
		cygpath = func(string) (string, error) { return "", errors.New("no cygpath") }
		got := prompt("Bash", "bot-sessions -C /tmp/x issue create --title T --body-file body.md", other)
		if want := "Warning: guard can't find the folder -C /tmp/x, because cygpath couldn't convert the path"; !strings.Contains(got, want) {
			t.Errorf("prompt = %q, want %q", got, want)
		}
	})
}

func TestGuardPushPromptNamesForkRemote(t *testing.T) {
	t.Parallel()
	repo := branchRepo(t, "feat/x")
	mustGit(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	mustGit(t, repo, "remote", "add", "fork", "https://github.com/me/r.git")
	mustGit(t, repo, "config", "branch.feat/x.remote", "origin")
	mustGit(t, repo, "config", "remote.pushDefault", "fork")
	for _, command := range []string{"git push", "git push -u fork feat/x"} {
		_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", command, repo))
		if reason := askReason(t, stdout); !strings.Contains(reason, "Remote: fork (me/r)\n") {
			t.Errorf("%s: reason = %q, want Remote: fork (me/r)", command, reason)
		}
	}
	mustGit(t, repo, "config", "branch.feat/x.pushRemote", "origin")
	_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", "git push", repo))
	if reason := askReason(t, stdout); !strings.Contains(reason, "Remote: origin (o/r)\n") {
		t.Errorf("reason = %q, want branch.feat/x.pushRemote to win", reason)
	}
}

func TestGuardBodyFileSource(t *testing.T) {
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
	// git rev-parse names the worktree in its long form, which the whole-worktree cases compare with.
	top, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.FromSlash(strings.TrimSpace(string(top)))
	oldGoos, oldCygpath := goos, cygpath
	t.Cleanup(func() { goos, cygpath = oldGoos, oldCygpath })
	goos = "windows"
	cygpath = func(p string) (string, error) { return filepath.Join(dir, strings.TrimPrefix(p, "/tmp/")), nil }
	for _, tc := range []struct{ name, tool, command, want string }{
		{"written by heredoc", "Bash", "cat > body.md <<'EOF'\nnew body\nEOF\ngh issue create -t T -F body.md", "Body (from body.md):\nnew body"},
		{"written by echo", "Bash", "echo fresh > body.md && gh issue create -t T -F body.md", "Body (from body.md):\nfresh"},
		{"appended", "Bash", "echo more >> body.md; gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"Set-Content", "PowerShell", "Set-Content -Path body.md -Value 'ps body'; gh issue create -t T -F body.md", "Body (from body.md):\nps body"},
		{"Set-Content single-quoted dollar", "PowerShell", "Set-Content -Path body.md -Value 'Costs $5.'; gh issue create -t T -F body.md", "Body (from body.md):\nCosts $5."},
		{"Set-Content joined single-quoted dollar", "PowerShell", "Set-Content -Path body.md -Value:'Costs $5.'; gh issue create -t T -F body.md", "Body (from body.md):\nCosts $5."},
		{"Out-File single-quoted dollar", "PowerShell", "Out-File -FilePath body.md -InputObject 'Costs $5.'; gh issue create -t T -F body.md", "Body (from body.md):\nCosts $5."},
		{"Tee-Object single-quoted dollar", "PowerShell", "Tee-Object -FilePath body.md -InputObject 'Costs $5.'; gh issue create -t T -F body.md", "Body (from body.md):\nCosts $5."},
		{"Set-Content double-quoted dollar", "PowerShell", `Set-Content -Path body.md -Value "Costs $5."; gh issue create -t T -F body.md`, "an earlier command in the line writes"},
		{"Out-File double-quoted variable", "PowerShell", `Out-File -FilePath body.md -InputObject "$x"; gh issue create -t T -F body.md`, "an earlier command in the line writes"},
		{"Add-Content after Set-Content", "PowerShell", "Set-Content body.md -Value 'a'; Add-Content body.md -Value 'Costs $5.'; gh issue create -t T -F body.md", "Body (from body.md):\na\nCosts $5."},
		{"Out-File -Append after Set-Content", "PowerShell", "Set-Content body.md -Value 'a'; Out-File body.md -Append -InputObject 'Costs $5.'; gh issue create -t T -F body.md", "Body (from body.md):\na\nCosts $5."},
		{"Add-Content after Set-Content -NoNewline", "PowerShell", "Set-Content body.md -Value 'Costs' -NoNewline; Add-Content body.md -Value ' $5.'; gh issue create -t T -F body.md", "Body (from body.md):\nCosts $5."},
		{"Add-Content alone", "PowerShell", "Add-Content body.md -Value 'Costs $5.'; gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"Add-Content variable after Set-Content", "PowerShell", "Set-Content body.md -Value 'a'; Add-Content body.md -Value $x; gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"cd in a subshell", "Bash", "(cd sub && ls); gh issue create -t T -F body.md", "Body (from body.md):\nold body"},
		{"cd", "Bash", "cd sub && gh issue create -t T -F body.md", "Body (from body.md):\nsub body"},
		{"popd", "Bash", "pushd sub; popd; gh issue create -t T -F body.md", "Body (from body.md):\nold body"},
		{"git bash tmp path", "Bash", "gh issue create -t T -F /tmp/notes.md", "Body (from /tmp/notes.md):\nnotes"},
		{"raw field", "Bash", "gh api repos/o/r/issues -f body=@notes.md", "Field body: @notes.md"},
		{"typed field", "Bash", "gh api repos/o/r/issues -F body=@notes.md", "Field body (from notes.md):\nnotes"},
		{"Out-File with encoding", "PowerShell", "'piped body' | Out-File -Encoding utf8 body.md; gh issue create -t T -F body.md", "Body (from body.md):\npiped body"},
		{"lowercase short parameters", "PowerShell", "set-content -va 'short' -pat body.md; gh issue create -t T -F body.md", "Body (from body.md):\nshort"},
		{"variable value", "PowerShell", "Set-Content -Path body.md -Value $b; gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"piped variable", "PowerShell", `"$body" | Out-File body.md; gh issue create -t T -F body.md`, "an earlier command in the line writes"},
		{"piped quoted heredoc", "Bash", "cat <<'EOF' | tee body.md\ncosts $5\nEOF\ngh issue create -t T -F body.md", "Body (from body.md):\ncosts $5"},
		{"piped single-quoted string", "PowerShell", "'costs $5' | Out-File body.md; gh issue create -t T -F body.md", "Body (from body.md):\ncosts $5"},
		{"here-string with quote and dollar", "PowerShell", "@'\nRun \"$env:X\" first.\n'@ | Set-Content body.md; gh issue create -t T -F body.md", "Body (from body.md):\nRun \"$env:X\" first."},
		{"single-quoted string with quote and dollar", "PowerShell", `'Run "$x" first.' | Out-File body.md; gh issue create -t T -F body.md`, "Body (from body.md):\nRun \"$x\" first."},
		{"piped expandable here-string", "PowerShell", "@\"\nRun $x\n\"@ | Set-Content body.md; gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"single-quoted string joined to a double-quoted one", "PowerShell", `'a'"$x" | Out-File body.md; gh issue create -t T -F body.md`, "an earlier command in the line writes"},
		{"piped unquoted heredoc", "Bash", "cat <<EOF | tee body.md\nC:\\dir\nEOF\ngh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"tee variable", "Bash", `echo "$BODY" | tee body.md; gh issue create -t T -F body.md`, "an earlier command in the line writes"},
		{"echo variable", "Bash", `echo "$BODY" > body.md; gh issue create -t T -F body.md`, "an earlier command in the line writes"},
		{"unquoted heredoc", "Bash", "cat > body.md <<EOF\n$X\nEOF\ngh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"Set-Location in a block", "PowerShell", "if ($true) { Set-Location sub }; gh issue create -t T -F body.md", "Body (from body.md):\nsub body"},
		{"cp", "Bash", "cp /tmp/x body.md && gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"cp -t", "Bash", "cp -t . /tmp/body.md && gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"cp into a folder", "Bash", "cp /tmp/x . && gh issue create -t T -F x", "an earlier command in the line writes"},
		{"mv", "Bash", "mv /tmp/x body.md && gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"install", "Bash", "install -m 644 /tmp/x body.md && gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"ln", "Bash", "ln -sf /tmp/x body.md && gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"Copy-Item", "PowerShell", "Copy-Item x.md -Destination body.md; gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"Move-Item", "PowerShell", "Move-Item -Path x.md -Destination body.md; gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"Set-Content after cp", "PowerShell", "cp x.md body.md; Set-Content body.md -Value 'lit'; gh issue create -t T -F body.md", "Body (from body.md):\nlit"},
		{"cp that reads the body", "Bash", "cp body.md /tmp/x && gh issue create -t T -F body.md", "Body (from body.md):\nold body"},
		{"sed -i", "Bash", "sed -i 's/a/b/' body.md && gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"sed -i with a suffix and -e", "Bash", "sed -i.bak -e s/a/b/ body.md && gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"sed -ni", "Bash", "sed -ni p body.md && gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"sed --in-place", "Bash", "sed --in-place=.bak s/a/b/ body.md && gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"sed -i -f", "Bash", "sed -i -f script.sed body.md && gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"sed that reads the body", "Bash", "sed 's/a/b/' body.md > /tmp/y && gh issue create -t T -F body.md", "Body (from body.md):\nold body"},
		{"git checkout --", "Bash", "git checkout -- body.md && gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"git restore", "Bash", "git restore body.md && gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"git -C restore", "Bash", "git -C sub restore body.md && gh issue create -t T -F sub/body.md", "an earlier command in the line writes"},
		{"git checkout a branch", "Bash", "git checkout main && gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"git switch", "Bash", "git switch main && gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"git switch in a subfolder", "Bash", "git -C sub switch main && gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"git restore glob", "Bash", "git restore '*.md' && gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"git checkout of another file", "Bash", "git checkout -- notes.md && gh issue create -t T -F body.md", "Body (from body.md):\nold body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Some bodies stay unread, and the chat can't show them.
			_, stdout, _ := runGuardInput(t, hookInputWith("PreToolUse", tc.tool, tc.command, dir, ""))
			if reason := askReason(t, stdout); !strings.Contains(reason, tc.want) {
				t.Errorf("reason = %q, want it to contain %q", reason, tc.want)
			}
		})
	}
}

func TestGuardPromptDropsCarriageReturns(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "crlf.md"), "one\r\n\r\ntwo\r\n")
	_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", "gh -R o/r issue create -t T -F crlf.md", dir))
	if got, want := askReason(t, stdout), "Action: gh issue create\nRepository: o/r\nTitle: T\nBody (from crlf.md):\none\n\ntwo"; got != want {
		t.Errorf("reason = %q, want %q", got, want)
	}
}

func TestGuardTarget(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	repo := branchRepo(t, "feat/x")
	mustGit(t, repo, "remote", "add", "origin", "git@github.com:own/app.git")
	for _, tc := range []struct{ name, command, cwd, want string }{
		{"repo flag", "gh --repo o/r issue close 5", dir, "Repository: o/r\nNumber: #5"},
		{"short repo flag", "gh -Ro/r pr merge --squash 3", dir, "Repository: o/r\nNumber: #3"},
		{"repo flag after the subcommand", "gh issue close 5 --repo o/r", repo, "Repository: o/r\nNumber: #5"},
		{"short repo flag after the subcommand", "gh pr merge 3 -R o/r --squash", repo, "Repository: o/r\nNumber: #3"},
		{"repo= flag after the subcommand", "gh issue comment 7 --repo=o/r -b x", repo, "Repository: o/r\nNumber: #7"},
		{"joined short repo flag after the subcommand", "gh issue edit 2 -Ro/r --title y", repo, "Repository: o/r\nNumber: #2"},
		{"last repo flag wins", "gh --repo a/b issue close 5 --repo o/r", repo, "Repository: o/r\nNumber: #5"},
		{"-R= before the subcommand", "gh -R=o/r issue close 5", repo, "Repository: o/r\nNumber: #5"},
		{"-R= after the subcommand", "gh issue close 5 -R=o/r", repo, "Repository: o/r\nNumber: #5"},
		{"repo flag as a body", "gh issue comment 7 -b -Rx", repo, "Repository: unknown; guard can't tell which argument names it\nNumber: #7"},
		{"repo flag as a title", "gh issue edit 2 --title --repo o/r", repo, "Repository: unknown; guard can't tell which argument names it\nNumber: #2"},
		{"repo flag after an on/off flag", "gh issue comment 7 --yes --repo o/r -b x", repo, "Repository: o/r\nNumber: #7"},
		{"repo flag after --", "gh issue close 5 -- --repo o/r", repo, "Repository: own/app (from the origin remote)"},
		{"GH_REPO assignment", "GH_REPO=o/env gh issue comment 7 -b x", dir, "Repository: o/env\nNumber: #7"},
		{"origin remote", "gh issue edit 2 --title y", repo, "Repository: own/app (from the origin remote)\nNumber: #2"},
		{"api endpoint", "gh api --method POST repos/o/r/issues/47/dependencies/blocked_by -F issue_id=1", repo, "Repository: o/r\nNumber: #47"},
		{"api full URL", "gh api https://api.github.com/repos/o/r/issues/12 -X PATCH -f state=closed", repo, "Repository: o/r\nNumber: #12"},
		{"api endpoint after a grouped -i", "gh api -if body=B repos/o/r/issues/5/comments", repo, "Repository: o/r\nNumber: #5"},
		{"api Enterprise URL", "gh api https://ghe.example.com/api/v3/repos/o/r/issues/12 -X PATCH -f state=closed", repo, "Repository: ghe.example.com/o/r\nNumber: #12"},
		{"api placeholder", "gh api -X PATCH repos/{owner}/{repo}/pulls/9 -f state=closed", repo, "Repository: own/app (from the origin remote)\nNumber: #9"},
		{"pr without number", "gh pr comment -b x", dir, "Number: the pull request for the current branch"},
		{"unknown repository", "gh issue create -t T -b x", dir, "Repository: unknown; gh picks it from the folder " + dir},
		{"literal endpoint beats GH_REPO", "GH_REPO=o/x gh api -X POST repos/a/b/issues", dir, "Repository: a/b\n"},
		{"URL argument", "gh --repo o/r pr merge https://github.com/a/b/pull/3 --squash", repo, "Repository: a/b\nNumber: #3"},
		{"number after a flag", "gh pr review --approve 3", dir, "Number: #3"},
		{"number after an unknown flag", "gh pr comment --unknown 3", dir, "Number: unknown; guard can't tell which argument names it"},
		{"URL after an unknown flag", "gh pr edit --unknown https://github.com/a/b/pull/3", repo, "Repository: unknown; guard can't tell which argument names it\nNumber: unknown"},
		{"bare GH_REPO assignment", "GH_REPO=o/x; gh issue close 5", repo, "Repository: unknown; an earlier command in the line sets GH_REPO"},
		{"GH_REPO set in eval", "eval 'export GH_REPO=o/x'; gh issue close 5", repo, "Repository: unknown; an earlier command in the line sets GH_REPO"},
		{"export GH_REPO", "export GH_REPO=o/x; gh issue close 5", repo, "Repository: unknown; an earlier command in the line sets GH_REPO"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", tc.command, tc.cwd))
			if reason := askReason(t, stdout); !strings.Contains(reason, tc.want) {
				t.Errorf("reason = %q, want it to contain %q", reason, tc.want)
			}
		})
	}
	for _, command := range []string{"$env:GH_REPO = 'o/x'; gh issue close 5", "Set-Item Env:GH_REPO o/x; gh issue close 5"} {
		t.Run("PowerShell "+command, func(t *testing.T) {
			_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "PowerShell", command, repo))
			if want := "Repository: unknown; an earlier command in the line sets GH_REPO"; !strings.Contains(askReason(t, stdout), want) {
				t.Errorf("reason = %q, want it to contain %q", askReason(t, stdout), want)
			}
		})
	}
	fork := branchRepo(t, "main")
	mustGit(t, fork, "remote", "add", "origin", "https://github.com/me/app.git")
	mustGit(t, fork, "remote", "add", "upstream", "https://github.com/them/app.git")
	for _, tc := range []struct{ name, setDefault, want string }{
		{"upstream before origin", "", "Repository: them/app (from the upstream remote)"},
		{"gh repo set-default", "origin", "Repository: me/app (set with gh repo set-default)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.setDefault != "" {
				mustGit(t, fork, "config", "remote."+tc.setDefault+".gh-resolved", "base")
			}
			_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", "gh issue close 1", fork))
			if !strings.Contains(askReason(t, stdout), tc.want) {
				t.Errorf("reason = %q, want it to contain %q", askReason(t, stdout), tc.want)
			}
		})
	}
	t.Run("GH_REPO environment variable", func(t *testing.T) {
		t.Setenv("GH_REPO", "o/fromenv")
		_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", "gh issue close 1", repo))
		if want := "Repository: o/fromenv"; !strings.Contains(askReason(t, stdout), want) {
			t.Errorf("reason = %q, want it to contain %q", askReason(t, stdout), want)
		}
	})
}

func TestGuardSubmitPrompt(t *testing.T) {
	repo := branchRepo(t, "main")
	// The draft's path comes from git worktree list, and a write earlier in
	// the line counts only under the same form of the path.
	top, err := exec.Command("git", "-C", repo, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatal(err)
	}
	repo = filepath.FromSlash(strings.TrimSpace(string(top)))
	mustGit(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	mustGit(t, repo, "worktree", "add", "-q", "-b", "feat/x", filepath.Join(repo, ".claude", "worktrees", "issue-3"))
	if err := os.Mkdir(filepath.Join(repo, "plans"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "plans", "3.pr.md"), "feat: add x\r\n\r\nAdds x.\r\n\r\nCloses #3.\r\n")
	// Issue 5's draft outlived its worktree, so submit --all leaves it out.
	writeFile(t, filepath.Join(repo, "plans", "5.pr.md"), "feat: add y\n\nCloses #5.\n")
	shown := "Repository: o/r (from the origin remote)\nArguments: %s\nIssue: #3\nPush: feat/x to origin (o/r)\nTitle: feat: add x\nBody:\nAdds x.\n\nCloses #3."
	for _, tc := range []struct{ name, command, want string }{
		{"number", "bot-sessions submit 3", strings.Replace(shown, "%s", "#3", 1)},
		{"all", "bot-sessions submit --all", strings.Replace(shown, "%s", "--all", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", tc.command, repo))
			reason := askReason(t, stdout)
			if !strings.Contains(reason, "Action: bot-sessions submit\n"+tc.want) {
				t.Errorf("reason = %q, want it to contain %q", reason, tc.want)
			}
			if strings.Contains(reason, "#5") {
				t.Errorf("reason = %q, want it to leave out #5", reason)
			}
		})
	}
	t.Run("draft written earlier in the line", func(t *testing.T) {
		command := "cat > plans/3.pr.md <<'EOF'\nfix: other\n\nOther.\nEOF\nbot-sessions submit 3"
		_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", command, repo))
		if want := "Title: fix: other\nBody:\nOther."; !strings.Contains(askReason(t, stdout), want) {
			t.Errorf("reason = %q, want it to contain %q", askReason(t, stdout), want)
		}
	})
	t.Run("draft missing from the chat", func(t *testing.T) {
		_, stdout, _ := runGuardInput(t, hookInputWith("PreToolUse", "Bash", "bot-sessions submit 3", repo, chatTranscript(t, "Submitting.")))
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
			_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", tc.command, repo))
			if reason := denyReason(t, stdout); !strings.Contains(reason, tc.want) {
				t.Errorf("reason = %q, want it to contain %q", reason, tc.want)
			}
		})
	}
	t.Run("help", func(t *testing.T) {
		if code, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", "bot-sessions submit -h", repo)); code != 0 || stdout != "" {
			t.Errorf("exit code = %d, stdout = %q, want 0 and nothing", code, stdout)
		}
	})
}

func TestGuardSessionCommandPrompt(t *testing.T) {
	repo := branchRepo(t, "main")
	mustGit(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	fork := branchRepo(t, "main")
	mustGit(t, fork, "remote", "add", "origin", "https://github.com/me/r.git")
	mustGit(t, fork, "remote", "add", "upstream", "https://github.com/them/r.git")
	_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", "bot-sessions -C "+filepath.ToSlash(fork)+" build 3", repo))
	assertGolden(t, "guard-bot-sessions-build", askReason(t, stdout))
	for _, sub := range []string{"approve", "build", "continue", "end", "merge", "plan", "prune", "review", "start"} {
		for _, tc := range []struct{ tool, command string }{
			{"Bash", "bot-sessions " + sub + " 3"},
			{"PowerShell", "& 'C:/bin/bot-sessions.exe' " + sub + " 3"},
		} {
			t.Run(tc.tool+" "+sub, func(t *testing.T) {
				_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", tc.tool, tc.command, repo))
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
		{"range", "Bash", "bot-sessions start 380 395:397", repo, "Arguments: #380, issues #395 to #397"},
		{"reversed range", "Bash", "bot-sessions merge 400:395", repo, "Arguments: 400:395"},
		{"mode", "Bash", "bot-sessions start --mode build 3", repo, "Arguments: --mode, build, #3"},
		{"without arguments", "Bash", "bot-sessions prune", repo, "Action: bot-sessions prune\nRepository: o/r (from the origin remote)\nArguments: none"},
		{"upstream remote", "Bash", "bot-sessions merge 3", fork, "Repository: them/r (from the upstream remote)"},
		{"expanded number", "Bash", "bot-sessions merge $N", repo, "Warning: the shell expands some of the arguments"},
		{"expanded help", "Bash", "bot-sessions merge $N --help", repo, "Arguments: $N, --help"},
		{"dash C", "Bash", "bot-sessions -C " + filepath.ToSlash(fork) + " merge 3", repo, "Repository: them/r (from the upstream remote)\nArguments: #3"},
		{"dash C before end", "Bash", "bot-sessions -C " + filepath.ToSlash(fork) + " end 3", repo, "Action: bot-sessions end\nRepository: them/r (from the upstream remote)\nArguments: #3"},
		{"dash C in PowerShell", "PowerShell", "bot-sessions -C '" + fork + "' build 3", repo, "Action: bot-sessions build\nRepository: them/r (from the upstream remote)\nArguments: #3"},
		{"repeated dash C", "Bash", "bot-sessions -C " + filepath.ToSlash(filepath.Dir(fork)) + " -C " + filepath.Base(fork) + " merge 3", repo, "Repository: them/r (from the upstream remote)\nArguments: #3"},
		{"expanded dash C", "Bash", "bot-sessions -C $D merge 3", repo, "Warning: the shell expands some of the arguments"},
		{"unparsed text", "Bash", "cat <<EOF\n$(bot-sessions build 3)\nEOF", repo, "bot-sessions guard doesn't read the commands that the shell expands in this text"},
		{"unparsed text ending in an operator", "Bash", "cat <<EOF\n$(bot-sessions prune&&x)\nEOF", repo, "bot-sessions guard doesn't read the commands that the shell expands in this text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", tc.tool, tc.command, tc.cwd))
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
		_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", "bot-sessions -C /tmp/x merge 3", repo))
		if want := "Warning: guard can't find the folder -C /tmp/x, because cygpath couldn't convert the path"; !strings.Contains(askReason(t, stdout), want) {
			t.Errorf("reason = %q, want it to contain %q", askReason(t, stdout), want)
		}
	})
	for _, command := range []string{
		"bot-sessions merge -h",
		"bot-sessions merge --help",
		"bot-sessions build --help",
		"bot-sessions status",
		"bot-sessions wait 3",
		"bot-sessions review-branch",
		"cat <<EOF\n$(bot-sessions review-branch)\nEOF",
		`bot-sessions issue draft "x"`,
		`bot-sessions draft "x"`,
		"bot-sessions -C " + filepath.ToSlash(fork) + ` draft "x"`,
		"bot-sessions -C " + filepath.ToSlash(fork) + " merge --help",
		"bot-sessions -C " + filepath.ToSlash(fork) + " end -h",
		"bot-sessions -C " + filepath.ToSlash(fork) + " status",
	} {
		t.Run(command, func(t *testing.T) {
			if _, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", command, repo)); stdout != "" {
				t.Errorf("stdout = %q, want no prompt", stdout)
			}
		})
	}
}

func TestGuardHandOffPrompt(t *testing.T) {
	repo := branchRepo(t, "main")
	const line = "Session: when this session's step is done and no other command waits for its tab, the session closes after this turn and the command runs in its tab; otherwise the command runs at once"
	for _, tc := range []struct {
		name, mode, command string
		want                bool
	}{
		{"plan in a session", "draft", "bot-sessions plan 50", true},
		{"restart in a session", "build", "bot-sessions restart --mode review 14", true},
		{"restart that doesn't parse", "build", "bot-sessions restart 14 --mode", false},
		{"approve in a session", "draft", "bot-sessions approve 50", false},
		{"plan outside a session", "", "bot-sessions plan 50", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(ModeEnv, tc.mode)
			_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", tc.command, repo))
			if got := strings.Contains(askReason(t, stdout), line); got != tc.want {
				t.Errorf("reason = %q, want the session line %v", askReason(t, stdout), tc.want)
			}
		})
	}
}

func TestGuardRestartPrompt(t *testing.T) {
	t.Parallel()
	repo := branchRepo(t, "main")
	other := t.TempDir()
	prompt := func(command string) string {
		t.Helper()
		_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", command, repo))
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
	_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "PowerShell", "& 'C:/bin/bot-sessions.exe' restart 14", repo))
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
			if _, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", command, repo)); stdout != "" {
				t.Errorf("stdout = %q, want no prompt", stdout)
			}
		})
	}
}

func TestGuardReviewGatePrompt(t *testing.T) {
	cwd, other := t.TempDir(), t.TempDir()
	var lookedIn string
	old := findJob
	t.Cleanup(func() { findJob = old })
	findJob = func(dir string, id int) (roborev.Job, error) {
		lookedIn = dir
		if id != 4 {
			return roborev.Job{}, errors.New("roborev list: exit status 1: daemon is not running")
		}
		return roborev.Job{ID: 4, Status: "failed", GitRef: "dba83c31e77cf9bd0c8b929ca90e55655523c0a3", Error: "agent: claude exited:\nexit status 1 (stderr: )"}, nil
	}
	prompt := func(command string) string {
		t.Helper()
		_, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", command, cwd))
		return askReason(t, stdout)
	}
	assertGolden(t, "guard-review-gate-skip", prompt("bot-sessions review-gate --skip 4"))
	for _, tc := range []struct{ name, command, want string }{
		{"equals sign", "bot-sessions review-gate --skip=4", "Job: 4\nRef: dba83c31e77cf9bd0c8b929ca90e55655523c0a3"},
		{"expanded id", "bot-sessions review-gate --skip $ID", "Warning: the shell expands some of the arguments"},
		{"lookup error", "bot-sessions review-gate --skip 9", "Job: 9\nProblem: guard can't look the job up (roborev list: exit status 1: daemon is not running)"},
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
			if _, stdout, _ := runGuardInput(t, hookInput(t, "PreToolUse", "Bash", command, cwd)); stdout != "" {
				t.Errorf("stdout = %q, want no prompt", stdout)
			}
		})
	}
}

func TestGuardWithoutCygpath(t *testing.T) {
	oldGoos, oldCygpath := goos, cygpath
	t.Cleanup(func() { goos, cygpath = oldGoos, oldCygpath })
	goos = "windows"
	cygpath = func(string) (string, error) { return "", errors.New("not found") }
	_, stdout, _ := runGuardInput(t, hookInputWith("PreToolUse", "Bash", "gh issue create -t T -F /tmp/body.md", t.TempDir(), ""))
	if want := "Body (from /tmp/body.md):\n(guard can't find /tmp/body.md, because cygpath couldn't convert the path)"; !strings.Contains(askReason(t, stdout), want) {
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

func TestGuardAsksDespiteChatApproval(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	body := "First line.\n\n- item"
	writeFile(t, filepath.Join(dir, "body.md"), body+"\n")
	draft := map[string]any{"type": "assistant", "message": map[string]any{"id": "m1", "role": "assistant", "content": []any{
		map[string]any{"type": "text", "text": "Repository: o/r\nTitle: Fix the guard\n\n```markdown\n" + body + "\n```\n\nRepository: o/r\nTitle: Document the guard\n\n```markdown\n" + body + "\n```"},
	}}}
	approve := map[string]any{"type": "user", "origin": map[string]string{"kind": "human"}, "message": map[string]any{"role": "user", "content": "approve"}}
	transcript := writeJSONL(t, approve, draft)
	for _, tc := range []struct {
		name    string
		command string
		titles  []string
	}{
		{"comment", "gh --repo o/r issue comment 4 --body-file body.md", nil},
		{"two writes", `bot-sessions issue create --repo o/r --title "Fix the guard" --body-file body.md && bot-sessions issue create --repo o/r --title "Document the guard" --body-file body.md`, []string{"Title: Fix the guard", "Title: Document the guard"}},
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
			_, stdout, _ := runGuardInput(t, string(input))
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

func TestGuardRequiresShownDraft(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "body.md"), "Body text.\n")
	writeFile(t, filepath.Join(dir, "crlf.md"), "Line one.\r\n\r\nLine two.\r\n")
	writeFile(t, filepath.Join(dir, "issue.json"), `{"title": "Fix the guard", "body": "Body text.\n"}`)
	writeFile(t, filepath.Join(dir, "top.json"), `{"title":"Fix the guard","body":"Body text.","state":"open"}`)
	writeFile(t, filepath.Join(dir, "review.json"), `{"event":"COMMENT","comments":[{"path":"a.go","body":"Body text."}]}`)
	writeFile(t, filepath.Join(dir, "bad.json"), "Body text.")
	writeFile(t, filepath.Join(dir, "gqlreview.json"), `{"query":"mutation($input: AddPullRequestReviewInput!) { addPullRequestReview(input: $input) { clientMutationId } }","variables":{"input":{"pullRequestId":"X","body":"Body text."}}}`)
	writeFile(t, filepath.Join(dir, "gqlvars.json"), `{"query":"mutation($b: String!) { addComment(input: {subjectId: \"X\", body: $b}) { clientMutationId } }","variables":{"b":"Body text."}}`)
	shown := chatTranscript(t, "Repository: o/r\nTitle: Fix the guard\n\n```markdown\nBody text.\n```\n\n```\nLine one.\n\nLine two.\n```")
	unshownChat := chatTranscript(t, "I drafted the issue and will file it now.")
	decide := func(t *testing.T, event, command, transcript string) (code int, stdout, stderr string) {
		t.Helper()
		return runGuardInput(t, hookInputWith(event, "Bash", command, dir, transcript))
	}
	for _, command := range []string{
		`gh issue create --repo o/r -t "Fix the guard" -F body.md`,
		`gh issue edit 1 --repo o/r --title "Fix the guard"`,
		`gh issue comment 1 --repo o/r -b "Body text."`,
		`gh pr create --repo o/r -t "Fix the guard" -b "Body text."`,
		`gh pr edit 2 --repo o/r --body-file crlf.md`,
		`gh pr comment 2 --repo o/r --body "Body text."`,
		`bot-sessions issue create --repo o/r --title "Fix the guard" --body-file body.md`,
		`gh issue close 1 --repo o/r --comment "Body text."`,
		`gh pr close 2 --repo o/r -c "Body text."`,
		`gh issue reopen 1 --repo o/r -c "Body text."`,
		`gh pr reopen 2 --repo o/r --comment "Body text."`,
		`gh pr merge 2 --repo o/r --squash --subject "Fix the guard" --body-file body.md`,
		`gh pr review 2 --repo o/r --comment -b "Body text."`,
		`gh release create v1 --repo o/r -t "Fix the guard" --notes-file body.md`,
		`gh project item-create 1 --owner o --title "Fix the guard" --body "Body text." --format json -t "{{.id}}"`,
		`gh project item-edit --id I_1 --title "Fix the guard" --body "Body text."`,
		`gh api --method POST repos/o/r/issues/1/comments -f body="Body text."`,
		`gh api repos/o/r/issues -f title="Fix the guard" -F body=@body.md`,
		`gh api repos/o/r/pulls/2/reviews -f event=COMMENT -f "comments[][body]=Body text."`,
		`gh api repos/o/r/issues --input issue.json`,
		`gh api repos/o/r/issues/1/comments -if body="Body text."`,
		`gh api -if body="Body text." repos/o/r/issues/1/comments`,
		`bash -c "gh issue comment 1 --repo o/r -b 'Body text.'"`,
		`pwsh -Command "gh issue comment 1 --repo o/r -b 'Body text.'"`,
		`gh pr review 2 --repo o/r -b "Body text."`,
		`gh pr review 2 --repo o/r -c -b "Body text."`,
		`gh issue close 1 --repo o/r -c "Body text."`,
		`gh pr close 2 --repo o/r --comment "Body text."`,
		`gh pr merge 2 --repo o/r -t "Fix the guard" -F body.md`,
		`gh release create v1 --repo o/r -t "Fix the guard" -n "Body text."`,
		`gh release edit v1 --repo o/r --notes-file body.md`,
		`gh repo edit o/r -d "Body text."`,
		`gh gist create -d "Body text." body.md`,
		`gh pr merge 2 --repo o/r -st "Fix the guard"`,
		`gh pr review 2 --repo o/r -cb "Body text."`,
		`gh pr close 2 --repo o/r -dc "Body text."`,
		`gh ssh-key add key.pub -t "Fix the guard"`,
		`gh repo deploy-key add key.pub --repo o/r -t "Fix the guard"`,
		`gh pr create --repo o/r -dt "Fix the guard" -b "Body text."`,
		`gh release create v1 --repo o/r -dn "Body text."`,
		`gh gist create -pd "Body text." body.md`,
		`gh api repos/o/r/issues/1/comments -f body="Body text."`,
		`gh api repos/o/r/releases -f tag_name=v1 -f body="Body text."`,
		`gh api https://api.github.com/repos/o/r/issues/1/comments -F body=@body.md`,
		`gh api repos/o/r/pulls/2/reviews -f event=COMMENT -f "comments[][path]=a.go" -f "comments[][body]=Body text."`,
		`gh api -X PATCH repos/o/r/issues/1 --input top.json`,
		`gh api repos/o/r/pulls/2/reviews --input review.json`,
		`gh api repos/o/r/markdown/raw --input bad.json`,
	} {
		t.Run(command, func(t *testing.T) {
			_, stdout, _ := decide(t, "PreToolUse", command, unshownChat)
			if reason := unshownReason(t, stdout); !strings.Contains(reason, "\nMissing: ") {
				t.Errorf("reason = %q, want a Missing line", reason)
			}
			_, stdout, _ = decide(t, "PreToolUse", command, shown)
			askReason(t, stdout)
		})
	}
	commentQuery := `mutation { addComment(input: {subjectId: "X", body: "Body text."}) { clientMutationId } }`
	prQuery := `mutation($t: String!, $b: String!) { createPullRequest(input: {repositoryId: "X", baseRefName: "main", headRefName: "x", title: $t, body: $b}) { clientMutationId } }`
	issueQuery := `mutation { updateIssue(input: {id: "X", title: "Fix the guard"}) { clientMutationId } }`
	mergeQuery := `mutation { mergePullRequest(input: {pullRequestId: "X", commitHeadline: "Fix the guard", commitBody: "Body text."}) { clientMutationId } }`
	for _, tc := range []struct {
		command, query string
		// vars is set when the query's variables send a title or body.
		vars bool
	}{
		{`gh api graphql -f query='` + commentQuery + `'`, commentQuery, false},
		{`gh api graphql -f query='` + issueQuery + `'`, issueQuery, false},
		{`gh api graphql -f query='` + mergeQuery + `'`, mergeQuery, false},
		{`gh api graphql -f query='` + prQuery + `' -f t="Fix the guard" -f b="Body text."`, prQuery, true},
		{`gh api graphql --input gqlreview.json`, `mutation($input: AddPullRequestReviewInput!) { addPullRequestReview(input: $input) { clientMutationId } }`, true},
		{`gh api graphql --input gqlvars.json`, `mutation($b: String!) { addComment(input: {subjectId: "X", body: $b}) { clientMutationId } }`, true},
	} {
		t.Run(tc.command, func(t *testing.T) {
			query := "```graphql\n" + tc.query + "\n```"
			_, stdout, _ := decide(t, "PreToolUse", tc.command, chatTranscript(t, query))
			if tc.vars {
				unshownReason(t, stdout)
			} else {
				askReason(t, stdout)
			}
			_, stdout, _ = decide(t, "PreToolUse", tc.command, chatTranscript(t, "Title: Fix the guard\n\n```\nBody text.\n```\n\n"+query))
			askReason(t, stdout)
		})
	}
	t.Run("ask message", func(t *testing.T) {
		_, stdout, _ := decide(t, "PreToolUse", `gh issue create --repo o/r -t "Fix the guard" -F body.md`, chatTranscript(t, "Title: Fix the guard"))
		reason := unshownReason(t, stdout)
		if !strings.Contains(reason, "\nMissing: body\n") || !strings.HasSuffix(reason, "Body (from body.md):\nBody text.") {
			t.Errorf("reason = %q, want Missing: body and the body text", reason)
		}
		assertGolden(t, "guard-draft-unshown-ask", reason)
	})
	t.Run("value that starts with an on/off flag", func(t *testing.T) {
		command := `gh pr review 2 --repo o/r -b "-cBody text."`
		_, stdout, _ := decide(t, "PreToolUse", command, shown)
		if reason := unshownReason(t, stdout); !strings.Contains(reason, "\nMissing: body\n") {
			t.Errorf("reason = %q, want Missing: body", reason)
		}
		_, stdout, _ = decide(t, "PreToolUse", command, chatTranscript(t, "```\n-cBody text.\n```"))
		askReason(t, stdout)
	})
	t.Run("title missing", func(t *testing.T) {
		_, stdout, _ := decide(t, "PreToolUse", `gh issue create --repo o/r -t "Fix it" -F body.md`, shown)
		if reason := unshownReason(t, stdout); !strings.Contains(reason, "\nMissing: title\n") {
			t.Errorf("reason = %q, want Missing: title", reason)
		}
	})
	t.Run("copied body file", func(t *testing.T) {
		const issue = "; bot-sessions issue create --title T --body-file body.md"
		var outs []string
		for _, command := range []string{"cp x.md body.md" + issue, "Set-Content body.md -Value $x" + issue} {
			_, stdout, _ := runGuardInput(t, hookInputWith("PreToolUse", "PowerShell", command, dir, unshownChat))
			denyReason(t, stdout)
			outs = append(outs, stdout)
		}
		if outs[0] != outs[1] {
			t.Errorf("cp stdout = %q, want the Set-Content stdout %q", outs[0], outs[1])
		}
	})
	t.Run("missing body file", func(t *testing.T) {
		_, stdout, _ := decide(t, "PreToolUse", `gh issue create --repo o/r -t "Fix the guard" -F nope.md`, shown)
		if reason := denyReason(t, stdout); !strings.HasSuffix(reason, "Missing: body, which guard can't read") {
			t.Errorf("reason = %q, want Missing: body, which guard can't read", reason)
		}
	})
	for _, tc := range []struct{ tool, command string }{
		{"Bash", `gh issue comment 1 --repo o/r -b "$B"`},
		{"Bash", `gh issue create --repo o/r -t "$(cat t.txt)" -F body.md`},
		{"Bash", `bot-sessions issue create --repo o/r --title "Fix the guard" --body-file "$F"`},
		{"PowerShell", `gh issue comment 1 --repo o/r --body $env:BODY`},
		{"Bash", "cat body.md | gh issue comment 1 --repo o/r -F -"},
		{"Bash", `gh api repos/o/r/issues/1/comments -f body="$B"`},
		{"Bash", `gh api repos/o/r/issues/1/comments -f "body=$B"`},
		{"Bash", `gh api repos/o/r/issues/1/comments -F body=@nope.md`},
		{"Bash", `gh api -X PATCH repos/o/r/issues/1 --input nope.json`},
		{"Bash", `gh api graphql -f "query=$Q"`},
		{"Bash", `gh api graphql -F query=@nope.graphql`},
	} {
		t.Run("unread "+tc.command, func(t *testing.T) {
			chat := chatTranscript(t, "Fix the guard\n$B\n$(cat t.txt)\n$env:BODY\nBody text.")
			_, stdout, _ := runGuardInput(t, hookInputWith("PreToolUse", tc.tool, tc.command, dir, chat))
			if reason := denyReason(t, stdout); !strings.Contains(reason, denyUnread) || !strings.Contains(reason, "which guard can't read") {
				t.Errorf("reason = %q, want the unread deny", reason)
			}
		})
	}
	for _, tc := range []struct{ command, missing string }{
		{"gh pr create --repo o/r --fill", "Missing: title, which gh pr create --fill writes from the commits; pass the title with --title instead; body, which gh pr create --fill writes from the commits; pass the body with --body-file instead"},
		{`gh pr create --repo o/r -t "Fix the guard" --fill-first`, "Missing: body, which gh pr create --fill writes from the commits; pass the body with --body-file instead"},
		{`gh pr create --repo o/r -t "Fix the guard" -df`, "Missing: body, which gh pr create --fill writes from the commits; pass the body with --body-file instead"},
	} {
		t.Run("fill "+tc.command, func(t *testing.T) {
			_, stdout, _ := decide(t, "PreToolUse", tc.command, shown)
			reason := denyReason(t, stdout)
			if !strings.HasSuffix(reason, tc.missing) || strings.Contains(reason, denyUnread) {
				t.Errorf("reason = %q, want it to end with %q", reason, tc.missing)
			}
		})
	}
	t.Run("graphql mutation", func(t *testing.T) {
		query := `mutation { addComment(input: {subjectId: "x", body: "Body text."}) { clientMutationId } }`
		command := `gh api graphql -f query='` + query + `'`
		_, stdout, _ := decide(t, "PreToolUse", command, chatTranscript(t, "Body text."))
		if reason := unshownReason(t, stdout); !strings.Contains(reason, "\nMissing: body\n") {
			t.Errorf("reason = %q, want Missing: body", reason)
		}
		_, stdout, _ = decide(t, "PreToolUse", command, chatTranscript(t, "```graphql\n"+query+"\n```"))
		askReason(t, stdout)
		_, stdout, _ = decide(t, "PreToolUse", `gh api -if query='`+query+`' graphql`, chatTranscript(t, "Body text."))
		if reason := unshownReason(t, stdout); !strings.Contains(reason, "\nMissing: body\n") {
			t.Errorf("reason = %q, want Missing: body", reason)
		}
	})
	t.Run("api write without a title or body", func(t *testing.T) {
		_, stdout, _ := decide(t, "PreToolUse", `gh api --method POST repos/o/r/issues/3/dependencies/blocked_by -F issue_id=5`, unshownChat)
		askReason(t, stdout)
	})
	t.Run("generated release notes", func(t *testing.T) {
		_, stdout, _ := decide(t, "PreToolUse", `gh release create v1 --repo o/r --generate-notes`, shown)
		want := "Missing: body, which gh release create --generate-notes writes; pass the notes with --notes-file instead"
		if reason := denyReason(t, stdout); !strings.HasSuffix(reason, want) {
			t.Errorf("reason = %q, want it to end with %q", reason, want)
		}
	})
	for _, command := range []string{
		`gh pr merge 2 --repo o/r --squash`,
		`gh issue close 1 --repo o/r`,
		`gh issue reopen 1 --repo o/r`,
		`gh secret set TOKEN --repo o/r -b "Body text."`,
	} {
		t.Run("no draft "+command, func(t *testing.T) {
			_, stdout, _ := decide(t, "PreToolUse", command, unshownChat)
			askReason(t, stdout)
		})
	}
	t.Run("fill with title and body", func(t *testing.T) {
		_, stdout, _ := decide(t, "PreToolUse", `gh pr create --repo o/r -f -t "Fix the guard" -b "Body text."`, shown)
		askReason(t, stdout)
	})
	t.Run("title that starts with f", func(t *testing.T) {
		_, stdout, _ := decide(t, "PreToolUse", `gh pr create --repo o/r "-tfix the guard"`, chatTranscript(t, "fix the guard"))
		askReason(t, stdout)
	})
	t.Run("PowerShell double quote", func(t *testing.T) {
		command := `gh issue comment 1 --repo o/r --body 'Use "approve" here.'`
		_, stdout, _ := runGuardInput(t, hookInputWith("PreToolUse", "PowerShell", command, dir, chatTranscript(t, "```\nUse \"approve\" here.\n```")))
		askReason(t, stdout)
		_, stdout, _ = runGuardInput(t, hookInputWith("PreToolUse", "PowerShell", command, dir, unshownChat))
		if reason := unshownReason(t, stdout); !strings.Contains(reason, "\nMissing: body\n") {
			t.Errorf("reason = %q, want an ask for the unshown body", reason)
		}
	})
	fenced := "Run:\n```\nmake\n```"
	for _, tc := range []struct{ name, body, chat string }{
		{"body in a longer fence", fenced, "Fix the guard\n\n````\nRun:\n```\nmake\n```\n````"},
		{"body in a tilde fence", fenced, "Fix the guard\n\n~~~markdown\nRun:\n```\nmake\n```\n~~~"},
		{"body in a list item", fenced, "- Title: Fix the guard\n- Body:\n\n    ````\n    Run:\n    ```\n    make\n    ```\n    ````"},
		{"body after an HTML comment", fenced, "Fix the guard\n\n<!--\nnote\n-->\n\n````\nRun:\n```\nmake\n```\n````"},
		{"body with a line of mixed fence characters", "Run:\n``` ``\nmake", "Fix the guard\n\n```\nRun:\n``` ``\nmake\n```"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeFile(t, filepath.Join(dir, "fenced.md"), tc.body)
			_, stdout, _ := decide(t, "PreToolUse", `gh issue create --repo o/r -t "Fix the guard" -F fenced.md`, chatTranscript(t, tc.chat))
			askReason(t, stdout)
		})
	}
	for _, tc := range []struct{ name, chat string }{
		{"body as prose", "Title: Fix the guard\n\nLine one.\n\nLine two."},
		{"body split across fences", "Fix the guard\n\n```\nLine one.\n```\n\n```\nLine two.\n```"},
		{"body in a fence inside an HTML comment", "Fix the guard\n\n<!--\n```\nLine one.\n\nLine two.\n```\n-->"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, stdout, _ := decide(t, "PreToolUse", `gh issue create --repo o/r -t "Fix the guard" -F crlf.md`, chatTranscript(t, tc.chat))
			if reason := unshownReason(t, stdout); !strings.Contains(reason, "\nMissing: body\n") {
				t.Errorf("reason = %q, want Missing: body", reason)
			}
		})
	}
	t.Run("unread message", func(t *testing.T) {
		_, stdout, _ := decide(t, "PreToolUse", `gh issue comment 1 --repo o/r -b "$B"`, shown)
		assertGolden(t, "guard-draft-unread", denyReason(t, stdout))
	})
	t.Run("fence left open in an earlier message", func(t *testing.T) {
		say := func(text string) map[string]any {
			return map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}}
		}
		prompt := map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "file it"}}
		command := `gh issue comment 1 --repo o/r -b "Body text."`
		_, stdout, _ := decide(t, "PreToolUse", command, writeJSONL(t, prompt, say("Draft:\n```"), say("Body text.")))
		if reason := unshownReason(t, stdout); !strings.Contains(reason, "\nMissing: body\n") {
			t.Errorf("reason = %q, want Missing: body", reason)
		}
		_, stdout, _ = decide(t, "PreToolUse", command, writeJSONL(t, prompt, say("Draft:"), say("```\nBody text.\n```")))
		askReason(t, stdout)
	})
	t.Run("earlier turn", func(t *testing.T) {
		earlier := writeJSONL(t,
			map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "draft it"}},
			map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Body text."}}}},
			map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "file it"}},
			map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Filing it."}}}},
		)
		_, stdout, _ := decide(t, "PreToolUse", `gh issue comment 1 --repo o/r -b "Body text."`, earlier)
		unshownReason(t, stdout)
	})
	t.Run("skill", func(t *testing.T) {
		code, stdout, stderr := decide(t, "PreSkillShellCommand", `gh issue comment 1 --repo o/r -b "Body text."`, unshownChat)
		if code != 2 || stdout != "" || !strings.Contains(stderr, unshownWarning) {
			t.Errorf("exit code = %d, stdout = %q, stderr = %q, want the unshown draft warning", code, stdout, stderr)
		}
	})
	for _, command := range []string{
		"gh issue edit 1 --repo o/r --add-label bug",
		"gh issue close 1 --repo o/r",
		"gh pr review 2 --repo o/r --approve",
		"gh secret set X --repo o/r -b v",
		"gh workflow run w --repo o/r -F a=b",
		"gh issue develop 1 --repo o/r -b main",
		"gh api -X PATCH repos/o/r/issues/1 -f state=closed",
	} {
		t.Run("without text "+command, func(t *testing.T) {
			_, stdout, _ := decide(t, "PreToolUse", command, "")
			if reason := askReason(t, stdout); strings.HasPrefix(reason, noChatWarning) {
				t.Errorf("reason = %q, want it without the transcript warning", reason)
			}
		})
	}
	for name, transcript := range map[string]string{"no transcript path": "", "missing transcript": filepath.Join(dir, "missing.jsonl")} {
		t.Run(name, func(t *testing.T) {
			_, stdout, _ := decide(t, "PreToolUse", `gh issue comment 1 --repo o/r -b "Body text."`, transcript)
			if reason, want := askReason(t, stdout), noChatWarning+"\n\nAction: gh issue comment\n"; !strings.HasPrefix(reason, want) {
				t.Errorf("reason = %q, want it to start with %q", reason, want)
			}
		})
	}
}

func TestChatMissingWaitsForLateText(t *testing.T) {
	t.Parallel()
	drafts := []draft{{
		action: "gh issue create",
		repo:   "o/r",
		titles: []draftText{{text: "Fix the guard", known: true}},
		bodies: []draftText{{text: "Body text.", known: true}},
	}}
	t.Run("late text", func(t *testing.T) {
		path := chatTranscript(t, "Filing it.")
		late, err := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{
			map[string]any{"type": "text", "text": "Title: Fix the guard\n\n```\nBody text.\n```"},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			time.Sleep(200 * time.Millisecond)
			f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err == nil {
				_, err = f.Write(append(late, '\n'))
				f.Close()
			}
			done <- err
		}()
		missing, _, _, err := chatMissing(path, drafts, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if missing != "" {
			t.Errorf("missing = %q, want none", missing)
		}
	})
	t.Run("never shown", func(t *testing.T) {
		missing, _, _, err := chatMissing(chatTranscript(t, "Filing it."), drafts, 300*time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		if want := "Action: gh issue create\nRepository: o/r\nMissing: title; body"; missing != want {
			t.Errorf("missing = %q, want %q", missing, want)
		}
	})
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
