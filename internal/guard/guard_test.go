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

func git(t *testing.T, dir string, args ...string) {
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
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init")
	if branch != "main" {
		git(t, dir, "checkout", "-q", "-b", branch)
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

// allowReason returns the reason when stdout allows, and fails otherwise.
func allowReason(t *testing.T, stdout string) string {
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
	if h.HookEventName != "PreToolUse" || h.PermissionDecision != "allow" {
		t.Fatalf("output = %+v, want a PreToolUse allow", h)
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
		{"bash -c", "PreToolUse", "Bash", `bash -lc "gh issue close 1"`, "ask"},
		{"bash -c read", "PreToolUse", "Bash", `bash -c "gh issue view 1"`, "none"},
		{"eval", "PreToolUse", "Bash", `eval "gh pr merge 3"`, "ask"},
		{"unquoted heredoc", "PreToolUse", "Bash", "cat <<EOF\n$(gh issue close 1)\nEOF", "ask"},
		{"quoted heredoc", "PreToolUse", "Bash", "cat > f.md <<'EOF'\nRun gh issue close 1 later.\nEOF", "none"},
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
		{"graphql shell variable", "PreToolUse", "Bash", `gh api graphql -f query="$Q"`, "ask"},
		{"graphql variable in double quotes", "PreToolUse", "Bash", `gh api graphql -f query="query(\$a: String!) { x(a: $a) }"`, "ask"},
		{"graphql PowerShell variable", "PreToolUse", "PowerShell", `gh api graphql -f "query=$q"`, "ask"},
		{"graphql brace expansion", "PreToolUse", "Bash", `gh api graphql -f 'query={ x }' {-F,'query=mutation { y }'}`, "ask"},
		{"graphql unquoted variable", "PreToolUse", "Bash", `gh api graphql -f 'query={ x }' -F owner=$O`, "ask"},
		{"graphql query from an unquoted heredoc", "PreToolUse", "Bash", "gh api graphql -f query=\"$(cat <<EOF\n{ viewer { login } }\nEOF\n)\"", "ask"},
		{"graphql query from a file", "PreToolUse", "Bash", `gh api graphql -F query=@q.graphql`, "ask"},
		{"graphql input", "PreToolUse", "Bash", `gh api graphql --input q.json`, "ask"},
		{"graphql two queries", "PreToolUse", "Bash", `gh api graphql -f 'query={ x }' -f 'query={ y }'`, "ask"},
		{"graphql without a query", "PreToolUse", "Bash", `gh api graphql -f owner=o`, "ask"},
		{"graphql quote in PowerShell", "PreToolUse", "PowerShell", `gh api graphql -f 'query={ a } " -F query=@m.graphql -F x="'`, "ask"},
		{"graphql stop-parsing token", "PreToolUse", "PowerShell", `gh api graphql --% -f query=%Q%`, "ask"},
		{"graphql combined short flags", "PreToolUse", "Bash", `gh api graphql -f 'query={ viewer { login } }' -if 'query=mutation { x }'`, "ask"},
		{"graphql short flag with equals", "PreToolUse", "Bash", `gh api graphql -f 'query={ x }' -f='query=mutation { x }'`, "ask"},
		{"graphql typed short flag with equals", "PreToolUse", "Bash", `gh api graphql -F=query=@m.graphql`, "ask"},
		{"graphql unknown flag", "PreToolUse", "Bash", `gh api graphql -f 'query={ x }' -H 'Accept: x'`, "ask"},
		{"graphql glued method", "PreToolUse", "Bash", `gh api graphql -XPOST --jq .data -fquery='{ x }'`, "none"},
		{"graphql unterminated string", "PreToolUse", "Bash", `gh api graphql -f 'query={ x(a: "y) }'`, "ask"},
		{"bot-sessions issue", "PreToolUse", "Bash", "bot-sessions issue -title T -body-file b.md -blocked-by 84", "ask"},
		{"bot-sessions issue in PowerShell", "PreToolUse", "PowerShell", "& 'C:/bin/bot-sessions.exe' issue -title T -body-file b.md", "ask"},
		{"bot-sessions issue help", "PreToolUse", "Bash", "bot-sessions issue -help", "none"},
		{"bot-sessions issue help after a variable", "PreToolUse", "Bash", "bot-sessions issue -title $X -help", "ask"},
		{"bot-sessions issue help in a PowerShell splat", "PreToolUse", "PowerShell", "bot-sessions issue @a -help", "ask"},
		{"bot-sessions expanded subcommand", "PreToolUse", "Bash", "bot-sessions $C -title T -body-file b.md", "ask"},
		{"bot-sessions status", "PreToolUse", "Bash", "bot-sessions status", "none"},
		{"unparsable bot-sessions issue", "PreToolUse", "Bash", `bot-sessions issue -title "T`, "ask"},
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
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "body.md"), []byte("Line one.\n\n- item\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "input.json"), []byte(`{"title":"T","body":"B"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repo := branchRepo(t, "feat/x")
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
		{"pr-create-head", "Bash", "gh pr create -R o/r -H feat/x -t T -b B", dir},
		{"bot-sessions-issue", "Bash", `bot-sessions issue -repo o/r -title "Fix the thing" -label bug -label docs -body-file body.md -blocked-by 84 -blocked-by a/b#12 -parent 135`, dir},
		{"bot-sessions-issue-expanded", "Bash", `bot-sessions issue -repo $R -title T -body-file body.md`, dir},
		{"bot-sessions-issue-expanded-help", "Bash", `bot-sessions issue -title $X -help`, dir},
		{"bot-sessions-issue-bad-flags", "Bash", `bot-sessions issue -title T -body-file body.md -parent x`, dir},
		{"several-writes", "Bash", `gh issue close 4 --repo o/r --comment "Done in #5." && gh api --method POST repos/o/r/issues/6/dependencies/blocked_by -F issue_id=123 && gh issue close 7 --repo o/r`, dir},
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

func TestGuardPushPromptNamesForkRemote(t *testing.T) {
	repo := branchRepo(t, "feat/x")
	git(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	git(t, repo, "remote", "add", "fork", "https://github.com/me/r.git")
	git(t, repo, "config", "branch.feat/x.remote", "origin")
	git(t, repo, "config", "remote.pushDefault", "fork")
	for _, command := range []string{"git push", "git push -u fork feat/x"} {
		_, stdout, _ := runGuardInput(t, hookInput("PreToolUse", "Bash", command, repo))
		if reason := askReason(t, stdout); !strings.Contains(reason, "Remote: fork (me/r)\n") {
			t.Errorf("%s: reason = %q, want Remote: fork (me/r)", command, reason)
		}
	}
	git(t, repo, "config", "branch.feat/x.pushRemote", "origin")
	_, stdout, _ := runGuardInput(t, hookInput("PreToolUse", "Bash", "git push", repo))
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
	oldGoos, oldCygpath := goos, cygpath
	t.Cleanup(func() { goos, cygpath = oldGoos, oldCygpath })
	goos = "windows"
	cygpath = func(p string) (string, error) { return filepath.Join(dir, strings.TrimPrefix(p, "/tmp/")), nil }
	for _, tc := range []struct{ name, tool, command, want string }{
		{"written by heredoc", "Bash", "cat > body.md <<'EOF'\nnew body\nEOF\ngh issue create -t T -F body.md", "Body (from body.md):\nnew body"},
		{"written by echo", "Bash", "echo fresh > body.md && gh issue create -t T -F body.md", "Body (from body.md):\nfresh"},
		{"appended", "Bash", "echo more >> body.md; gh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"Set-Content", "PowerShell", "Set-Content -Path body.md -Value 'ps body'; gh issue create -t T -F body.md", "Body (from body.md):\nps body"},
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
		{"piped unquoted heredoc", "Bash", "cat <<EOF | tee body.md\nC:\\dir\nEOF\ngh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"tee variable", "Bash", `echo "$BODY" | tee body.md; gh issue create -t T -F body.md`, "an earlier command in the line writes"},
		{"echo variable", "Bash", `echo "$BODY" > body.md; gh issue create -t T -F body.md`, "an earlier command in the line writes"},
		{"unquoted heredoc", "Bash", "cat > body.md <<EOF\n$X\nEOF\ngh issue create -t T -F body.md", "an earlier command in the line writes"},
		{"Set-Location in a block", "PowerShell", "if ($true) { Set-Location sub }; gh issue create -t T -F body.md", "Body (from body.md):\nsub body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, stdout, _ := runGuardInput(t, hookInput("PreToolUse", tc.tool, tc.command, dir))
			if reason := askReason(t, stdout); !strings.Contains(reason, tc.want) {
				t.Errorf("reason = %q, want it to contain %q", reason, tc.want)
			}
		})
	}
}

func TestGuardPromptDropsCarriageReturns(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "crlf.md"), "one\r\n\r\ntwo\r\n")
	_, stdout, _ := runGuardInput(t, hookInput("PreToolUse", "Bash", "gh -R o/r issue create -t T -F crlf.md", dir))
	if got, want := askReason(t, stdout), "Action: gh issue create\nRepository: o/r\nTitle: T\nBody (from crlf.md):\none\n\ntwo"; got != want {
		t.Errorf("reason = %q, want %q", got, want)
	}
}

func TestGuardTarget(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	repo := branchRepo(t, "feat/x")
	git(t, repo, "remote", "add", "origin", "git@github.com:own/app.git")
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
			_, stdout, _ := runGuardInput(t, hookInput("PreToolUse", "Bash", tc.command, tc.cwd))
			if reason := askReason(t, stdout); !strings.Contains(reason, tc.want) {
				t.Errorf("reason = %q, want it to contain %q", reason, tc.want)
			}
		})
	}
	for _, command := range []string{"$env:GH_REPO = 'o/x'; gh issue close 5", "Set-Item Env:GH_REPO o/x; gh issue close 5"} {
		t.Run("PowerShell "+command, func(t *testing.T) {
			_, stdout, _ := runGuardInput(t, hookInput("PreToolUse", "PowerShell", command, repo))
			if want := "Repository: unknown; an earlier command in the line sets GH_REPO"; !strings.Contains(askReason(t, stdout), want) {
				t.Errorf("reason = %q, want it to contain %q", askReason(t, stdout), want)
			}
		})
	}
	fork := branchRepo(t, "main")
	git(t, fork, "remote", "add", "origin", "https://github.com/me/app.git")
	git(t, fork, "remote", "add", "upstream", "https://github.com/them/app.git")
	for _, tc := range []struct{ name, setDefault, want string }{
		{"upstream before origin", "", "Repository: them/app (from the upstream remote)"},
		{"gh repo set-default", "origin", "Repository: me/app (set with gh repo set-default)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.setDefault != "" {
				git(t, fork, "config", "remote."+tc.setDefault+".gh-resolved", "base")
			}
			_, stdout, _ := runGuardInput(t, hookInput("PreToolUse", "Bash", "gh issue close 1", fork))
			if !strings.Contains(askReason(t, stdout), tc.want) {
				t.Errorf("reason = %q, want it to contain %q", askReason(t, stdout), tc.want)
			}
		})
	}
	t.Run("GH_REPO environment variable", func(t *testing.T) {
		t.Setenv("GH_REPO", "o/fromenv")
		_, stdout, _ := runGuardInput(t, hookInput("PreToolUse", "Bash", "gh issue close 1", repo))
		if want := "Repository: o/fromenv"; !strings.Contains(askReason(t, stdout), want) {
			t.Errorf("reason = %q, want it to contain %q", askReason(t, stdout), want)
		}
	})
}

func TestGuardWithoutCygpath(t *testing.T) {
	oldGoos, oldCygpath := goos, cygpath
	t.Cleanup(func() { goos, cygpath = oldGoos, oldCygpath })
	goos = "windows"
	cygpath = func(string) (string, error) { return "", errors.New("not found") }
	_, stdout, _ := runGuardInput(t, hookInput("PreToolUse", "Bash", "gh issue create -t T -F /tmp/body.md", t.TempDir()))
	if want := "Body (from /tmp/body.md):\n(guard can't find /tmp/body.md, because cygpath couldn't convert the path)"; !strings.Contains(askReason(t, stdout), want) {
		t.Errorf("reason = %q, want it to contain %q", askReason(t, stdout), want)
	}
}

func TestSplitCommands(t *testing.T) {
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

func TestGuardBodyMatchesDraft(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	body := "First line.\n\n- item"
	writeFile(t, filepath.Join(dir, "body.md"), body+"\n")
	user := func(origin any, content any) map[string]any {
		m := map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content}}
		if origin != nil {
			m["origin"] = origin
		}
		return m
	}
	typed := user(map[string]string{"kind": "human"}, "looks good")
	notification := user(map[string]string{"kind": "task-notification"}, "<task-notification>done</task-notification>")
	interrupted := user(nil, []any{map[string]any{"type": "text", "text": "[Request interrupted by user]"}})
	toolResult := user(nil, []any{map[string]any{"type": "tool_result", "content": "ok"}})
	assistant := func(parts ...map[string]any) map[string]any {
		return map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": parts}}
	}
	text := func(s string) map[string]any { return map[string]any{"type": "text", "text": s} }
	fenced := func(s string) map[string]any { return text("Draft:\n\n```markdown\n" + s + "\n```\n\nApprove?") }
	draft := assistant(fenced(body))
	short := "Body (from body.md): matches the draft shown in chat before your last message"
	full := "Body (from body.md):\n" + body
	for _, tc := range []struct {
		name     string
		messages []map[string]any
		want     string
	}{
		{"draft before a typed message", []map[string]any{draft, typed, toolResult}, short},
		{"four-backtick fence", []map[string]any{assistant(text("````\n" + body + "\n````")), typed}, short},
		{"draft in the same turn", []map[string]any{typed, draft, toolResult}, full},
		{"tool result after the draft", []map[string]any{typed, draft, toolResult, toolResult}, full},
		{"notification after the draft", []map[string]any{typed, draft, notification}, full},
		{"interruption after the draft", []map[string]any{typed, draft, interrupted}, full},
		{"typed message without an origin", []map[string]any{draft, user(nil, "looks good")}, full},
		{"only in a thinking block", []map[string]any{assistant(map[string]any{"type": "thinking", "thinking": "```\n" + body + "\n```"}), typed}, full},
		{"only in a tool input", []map[string]any{assistant(map[string]any{"type": "tool_use", "input": map[string]string{"command": "```\n" + body + "\n```"}}), typed}, full},
		{"outside a code block", []map[string]any{assistant(text(body)), typed}, full},
		{"one character differs", []map[string]any{assistant(fenced(strings.Replace(body, "First", "Frist", 1))), typed}, full},
		{"indented fence inside a code block", []map[string]any{assistant(fenced(body + "\n    ```\nMore text.")), typed}, full},
		{"part of a code block", []map[string]any{assistant(fenced(body + "\n\nMore text.")), typed}, full},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeJSONL(t, tc.messages...)
			if got := draftReason(t, path, dir, "gh issue comment 4 --body-file body.md"); !strings.Contains(got, tc.want) {
				t.Errorf("reason = %q, want it to contain %q", got, tc.want)
			}
		})
	}
	t.Run("golden", func(t *testing.T) {
		got := draftReason(t, writeJSONL(t, draft, typed), dir, "gh issue comment 4 --body-file body.md")
		assertGolden(t, "guard-draft-match", strings.ReplaceAll(filepath.ToSlash(got), filepath.ToSlash(dir), "<dir>"))
	})
	t.Run("placeholder text", func(t *testing.T) {
		missing := "(" + filepath.Join(dir, "nope.md") + " is missing)"
		got := draftReason(t, writeJSONL(t, assistant(fenced(missing)), typed), dir, "gh issue comment 4 --body-file nope.md")
		if want := "Body (from nope.md):\n" + missing; !strings.Contains(got, want) {
			t.Errorf("reason = %q, want it to contain %q", got, want)
		}
	})
	t.Run("unquoted heredoc", func(t *testing.T) {
		got := draftReason(t, writeJSONL(t, assistant(fenced("costs $X")), typed), dir, "gh issue comment 4 -F - <<EOF\ncosts $X\nEOF")
		if want := "Body (from -):\ncosts $X"; !strings.Contains(got, want) {
			t.Errorf("reason = %q, want it to contain %q", got, want)
		}
	})
	for name, content := range map[string]string{"missing": "", "malformed": "{not json\n"} {
		t.Run(name+" transcript", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.jsonl")
			if content != "" {
				writeFile(t, path, content)
			}
			if got := draftReason(t, path, dir, "gh issue comment 4 --body-file body.md"); !strings.Contains(got, full) {
				t.Errorf("reason = %q, want it to contain %q", got, full)
			}
		})
	}
}

func TestGuardApprovedInChat(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	body := "First line.\n\n- item"
	writeFile(t, filepath.Join(dir, "body.md"), body+"\n")
	const comment = "gh --repo o/r issue comment 4 --body-file body.md"
	bugBody := "Fixes a bug on main."
	writeFile(t, filepath.Join(dir, "bug.md"), bugBody+"\n")
	const prCreate = `gh --repo o/r pr create --base main --title "feat: approve in chat" --body-file body.md`
	const issue = `bot-sessions issue -repo o/r -title "Fix the guard" -label bug -blocked-by 3 -parent 2 -body-file body.md`
	user := func(origin any, s string) map[string]any {
		m := map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": s}}
		if origin != nil {
			m["origin"] = origin
		}
		return m
	}
	typed := func(s string) map[string]any { return user(map[string]string{"kind": "human"}, s) }
	assistant := func(id string, parts ...map[string]any) map[string]any {
		return map[string]any{"type": "assistant", "message": map[string]any{"id": id, "role": "assistant", "content": parts}}
	}
	text := func(s string) map[string]any { return map[string]any{"type": "text", "text": s} }
	toolUse := func(id, command string) map[string]any {
		return map[string]any{"type": "tool_use", "id": id, "name": "Bash", "input": map[string]string{"command": command}}
	}
	draftOf := func(head, b string) map[string]any {
		return assistant("m1", text(head+"\n\n```markdown\n"+b+"\n```"))
	}
	draft := draftOf("Comment on o/r#4:", body)
	prDraft := draftOf("Repository: o/r\nBase: main\nTitle: **feat: approve in chat**", body)
	headDraft := draftOf("Repository: o/r\nBase: main\nHead: feat/x\nTitle: **feat: approve in chat**", body)
	issueDraft := draftOf("Repository: o/r\nTitle: Fix the guard\nLabels: bug\nBlocked by: #3\nParent: #2", body)
	const issueA = `bot-sessions issue -repo o/r -title "Fix the guard" -label bug -body-file body.md`
	const issueB = `bot-sessions issue -repo o/r -title "Document the guard" -label docs -body-file bug.md`
	twoDraft := assistant("m1", text("Repository: o/r\nTitle: Fix the guard\nLabels: bug\n\n```markdown\n"+body+"\n```\n\nRepository: o/r\nTitle: Document the guard\nLabels: docs\n\n```markdown\n"+bugBody+"\n```"))
	for _, tc := range []struct {
		name     string
		messages []map[string]any
		command  string
		want     string
	}{
		{"approve after the draft", []map[string]any{draft, typed("approve")}, comment, "allow"},
		{"approve with spaces and capitals", []map[string]any{draft, typed("  Approve ")}, comment, "allow"},
		{"the current call in the transcript", []map[string]any{draft, typed("approve"), assistant("m2", toolUse("current", comment))}, comment, "allow"},
		{"draft split over lines of one message", []map[string]any{assistant("m1", text("Comment on o/r#4:")), assistant("m1", text("```\n"+body+"\n```")), typed("approve")}, comment, "allow"},
		{"bot-sessions issue", []map[string]any{issueDraft, typed("approve")}, issue, "allow"},
		{"another reply", []map[string]any{draft, typed("looks good")}, comment, "ask"},
		{"approve in an assistant message", []map[string]any{draft, assistant("m2", text("approve"))}, comment, "ask"},
		{"approve without human origin", []map[string]any{draft, user(nil, "approve")}, comment, "ask"},
		{"a typed message after approve", []map[string]any{draft, typed("approve"), typed("wait")}, comment, "ask"},
		{"draft in an earlier message", []map[string]any{draft, assistant("m2", text("Ready.")), typed("approve")}, comment, "ask"},
		{"one character of the body differs", []map[string]any{draftOf("Comment on o/r#4:", strings.Replace(body, "First", "Frist", 1)), typed("approve")}, comment, "ask"},
		{"draft names another number", []map[string]any{draftOf("Comment on o/r#45:", body), typed("approve")}, comment, "ask"},
		{"unknown repository", []map[string]any{draft, typed("approve")}, "gh issue comment 4 --body-file body.md", "ask"},
		{"close with a comment", []map[string]any{draft, typed("approve")}, "gh --repo o/r issue close 4 --comment '" + body + "'", "ask"},
		{"label missing from the draft", []map[string]any{draftOf("Repository: o/r\nTitle: Fix the guard\nBlocked by: #3\nParent: #2", body), typed("approve")}, issue, "ask"},
		{"already ran after the approval", []map[string]any{draft, typed("approve"), assistant("m2", toolUse("earlier", comment))}, comment, "ask"},
		{"pr create", []map[string]any{prDraft, typed("approve")}, prCreate, "allow"},
		{"--repo after the subcommand", []map[string]any{draft, typed("approve")}, "gh issue comment 4 --repo o/r --body-file body.md", "allow"},
		{"-R after the subcommand", []map[string]any{draft, typed("approve")}, "gh issue comment 4 -R o/r --body-file body.md", "allow"},
		{"--repo= after the subcommand", []map[string]any{draft, typed("approve")}, "gh issue comment 4 --repo=o/r --body-file body.md", "allow"},
		{"-R glued after the subcommand", []map[string]any{draft, typed("approve")}, "gh issue comment 4 -Ro/r --body-file body.md", "allow"},
		{"pr create with --head", []map[string]any{headDraft, typed("approve")}, prCreate + " --head feat/x", "allow"},
		{"head missing from the draft", []map[string]any{prDraft, typed("approve")}, prCreate + " --head feat/x", "ask"},
		{"pr edit with --head", []map[string]any{headDraft, typed("approve")}, "gh --repo o/r pr edit 4 --head feat/x --body-file body.md", "ask"},
		{"another repository after the subcommand", []map[string]any{draft, typed("approve")}, "gh issue comment 4 --repo o/other --body-file body.md", "ask"},
		{"pr create with --repo after the subcommand", []map[string]any{prDraft, typed("approve")}, `gh pr create --repo o/r --base main --title "feat: approve in chat" --body-file body.md`, "allow"},
		{"another repository", []map[string]any{draft, typed("approve")}, strings.Replace(comment, "o/r", "o/other", 1), "ask"},
		{"part of the title", []map[string]any{prDraft, typed("approve")}, strings.Replace(prCreate, "approve in chat", "approve", 1), "ask"},
		{"label inside another word", []map[string]any{draftOf("Repository: o/r\nTitle: Fix the guard\nLabels: debug\nBlocked by: #3\nParent: #2", body), typed("approve")}, issue, "ask"},
		{"pr create with --fill", []map[string]any{prDraft, typed("approve")}, "gh --repo o/r pr create --base main --fill", "ask"},
		{"pr edit adds a reviewer", []map[string]any{draft, typed("approve")}, "gh --repo o/r pr edit 4 --add-reviewer x --body-file body.md", "ask"},
		{"comment without a body", []map[string]any{draft, typed("approve")}, "gh --repo o/r issue comment 4 --delete-last --yes", "ask"},
		{"the write twice in one command", []map[string]any{draft, typed("approve")}, comment + " && " + comment, "ask"},
		{"a retry with other spacing", []map[string]any{draft, typed("approve"), assistant("m2", toolUse("earlier", comment))}, strings.Replace(comment, " 4", "  4", 1), "ask"},
		{"the body inline", []map[string]any{draft, typed("approve")}, "gh --repo o/r issue comment 4 --body '" + body + "'", "allow"},
		{"a retry with another path to the body file", []map[string]any{draft, typed("approve"), assistant("m2", toolUse("earlier", comment))}, strings.Replace(comment, "body.md", "./body.md", 1), "ask"},
		{"a retry with the body inline", []map[string]any{draft, typed("approve"), assistant("m2", toolUse("earlier", comment))}, "gh --repo o/r issue comment 4 --body '" + body + "'", "ask"},
		{"a retry after the body file is deleted", []map[string]any{draft, typed("approve"), assistant("m2", toolUse("earlier", strings.Replace(comment, "body.md", "gone.md", 1)))}, comment, "ask"},
		{"a retry after the body file changes", []map[string]any{draft, typed("approve"), assistant("m2", toolUse("earlier", strings.Replace(comment, "body.md", "bug.md", 1)))}, comment, "ask"},
		{"a read before the write", []map[string]any{draft, typed("approve"), assistant("m2", toolUse("earlier", "gh api --method GET repos/o/r/issues/4"))}, comment, "allow"},
		{"label only in the body", []map[string]any{draftOf("Repository: o/r\nTitle: Fix the guard\nBlocked by: #3\nParent: #2", bugBody), typed("approve")}, strings.Replace(issue, "body.md", "bug.md", 1), "ask"},
		{"base only in the body", []map[string]any{draftOf("Repository: o/r\nTitle: **feat: approve in chat**", bugBody), typed("approve")}, strings.Replace(prCreate, "body.md", "bug.md", 1), "ask"},
		{"followed by a push", []map[string]any{draft, typed("approve")}, comment + " && git -C " + dir + " push origin x", "ask"},
		{"the first of two writes with the second in the same message", []map[string]any{twoDraft, typed("approve"), assistant("m2", toolUse("current", issueA), toolUse("next", issueB))}, issueA, "allow"},
		{"the second of two writes after the first", []map[string]any{twoDraft, typed("approve"), assistant("m2", toolUse("earlier", issueA), toolUse("current", issueB))}, issueB, "allow"},
		{"two writes in one command", []map[string]any{twoDraft, typed("approve")}, issueA + " && " + issueB, "allow"},
		{"one write's title with another write's body", []map[string]any{twoDraft, typed("approve")}, strings.Replace(issueA, "body.md", "bug.md", 1), "ask"},
		{"one of two writes again in a later message", []map[string]any{twoDraft, typed("approve"), assistant("m2", toolUse("earlier", issueA), toolUse("e2", issueB)), assistant("m3", toolUse("current", issueA))}, issueA, "ask"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, stdout, _ := runGuardInput(t, approvalInput(t, "PreToolUse", writeJSONL(t, tc.messages...), dir, tc.command))
			if tc.want == "allow" {
				if got, want := allowReason(t, stdout), "bot-sessions guard: the maintainer approved this write in chat."; got != want {
					t.Errorf("reason = %q, want %q", got, want)
				}
				return
			}
			askReason(t, stdout)
		})
	}
	for name, content := range map[string]string{"missing": "", "malformed": "{not json\n"} {
		t.Run(name+" transcript", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.jsonl")
			if content != "" {
				writeFile(t, path, content)
			}
			_, stdout, _ := runGuardInput(t, approvalInput(t, "PreToolUse", path, dir, comment))
			askReason(t, stdout)
		})
	}
	t.Run("skill shell command", func(t *testing.T) {
		code, stdout, stderr := runGuardInput(t, approvalInput(t, "PreSkillShellCommand", writeJSONL(t, draft, typed("approve")), dir, comment))
		if code != 2 || stdout != "" || !strings.Contains(stderr, "blocked it") {
			t.Errorf("code = %d, stdout = %q, stderr = %q, want a block", code, stdout, stderr)
		}
	})
}

// approvalInput is the hook input for command in dir, with the transcript
// at path and the tool call id current.
func approvalInput(t *testing.T, event, path, dir, command string) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"hook_event_name": event,
		"tool_name":       "Bash",
		"tool_input":      map[string]string{"command": command},
		"cwd":             dir,
		"transcript_path": path,
		"tool_use_id":     "current",
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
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

// draftReason runs guard on command in dir, with the transcript at path.
func draftReason(t *testing.T, path, dir, command string) string {
	t.Helper()
	data, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]string{"command": command},
		"cwd":             dir,
		"transcript_path": path,
	})
	_, stdout, _ := runGuardInput(t, string(data))
	return askReason(t, stdout)
}
