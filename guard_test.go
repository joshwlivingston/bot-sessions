package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// runGuardInput runs guard with input on stdin and returns its exit code,
// stdout and stderr.
func runGuardInput(t *testing.T, input string) (int, string, string) {
	t.Helper()
	old := stdin
	t.Cleanup(func() { stdin = old })
	stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	code := run([]string{"guard"}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func hookInput(event, tool, command, cwd string) string {
	data, _ := json.Marshal(map[string]any{
		"hook_event_name": event,
		"tool_name":       tool,
		"tool_input":      map[string]string{"command": command},
		"cwd":             cwd,
	})
	return string(data)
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
	dir := t.TempDir()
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
		{"api input", "PreToolUse", "Bash", "gh api repos/o/r/issues --input f.json", "ask"},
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
		{"powershell here-string", "PreToolUse", "PowerShell", "$b = @'\ngh issue view\n'@; gh pr edit 2 --body $b", "ask"},
		{"powershell backtick", "PreToolUse", "PowerShell", "gh issue `\n  comment 1 -b x", "ask"},
		{"monitor", "PreToolUse", "Monitor", "gh pr comment 1 -b x", "ask"},
		{"skill read", "PreSkillShellCommand", "Bash", "gh issue list", "none"},
		{"skill write", "PreSkillShellCommand", "Bash", "gh issue create -t x -b y", "block"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runGuardInput(t, hookInput(tc.event, tc.tool, tc.command, dir))
			got := "none"
			switch {
			case code == 2 && stdout == "" && strings.Contains(stderr, "blocked"):
				got = "block"
			case code == 0 && stdout != "":
				askReason(t, stdout)
				got = "ask"
			case code != 0 || stdout != "" || stderr != "":
				t.Fatalf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			if got != tc.want {
				t.Errorf("decision = %s, want %s; stdout = %q, stderr = %q", got, tc.want, stdout, stderr)
			}
		})
	}
}

func TestGuardAsksOnBadInput(t *testing.T) {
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
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "body.md"), []byte("Line one.\n\n- item\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "input.json"), []byte(`{"title":"T","body":"B"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repo := gateRepo(t, "feat/x")
	git(t, repo, "remote", "add", "origin", "https://example.com/o/r.git")
	git(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "feat: add x")
	for _, tc := range []struct{ name, tool, command, cwd string }{
		{"issue-create-body-file", "Bash", `gh issue create --title "Fix the thing" --label bug -l docs --body-file body.md`, dir},
		{"pr-create-body", "PowerShell", `gh pr create --title 'feat: x' --body "One.` + "`n" + `Two."`, dir},
		{"heredoc", "Bash", "gh issue comment 4 --body \"$(cat <<'EOF'\nFirst line.\n\nSecond line.\nEOF\n)\"", dir},
		{"stdin-here-string", "PowerShell", "@'\nFrom a here-string.\n'@ | gh issue create -t T -F -", dir},
		{"stdin-unknown", "Bash", "cat body.md | gh issue create -t T --body-file -", dir},
		{"missing-body-file", "Bash", "gh issue create -t T -F nope.md", dir},
		{"api-post", "Bash", "cd " + filepath.ToSlash(dir) + " && gh api -X POST repos/o/r/issues --input input.json -f note=hi", ""},
		{"label-create", "Bash", `gh label create blocked --description "Waits on another issue" --color FF0000`, dir},
		{"git-push", "Bash", "git push -u origin feat/x", repo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, stdout, stderr := runGuardInput(t, hookInput("PreToolUse", tc.tool, tc.command, tc.cwd))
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

func TestSplitCommands(t *testing.T) {
	cmds, err := splitCommands(`A=1 gh issue view 1 2>&1 | grep x; echo 'a;b' "c\"d" && (cd x) || f > out.txt`, false)
	if err != nil {
		t.Fatal(err)
	}
	var got [][]string
	for _, c := range cmds {
		got = append(got, c.words)
	}
	want := [][]string{{"A=1", "gh", "issue", "view", "1"}, {"grep", "x"}, {"echo", "a;b", `c"d`}, {"cd", "x"}, {"f"}}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("words = %q, want %q", got, want)
	}
}
