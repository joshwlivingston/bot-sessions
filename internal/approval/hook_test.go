package approval

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// hookOutput is the approval hook's output for Claude Code.
type hookOutput struct {
	Decision, Reason string
	// Message is the hook's systemMessage.
	Message string
	Input   Call
	// Fields are the updated input's JSON fields.
	Fields map[string]any
}

// runHook runs the approval hook on a call of the run tool with args in
// dir, with transcript as the session's transcript, and returns its output.
func runHook(t *testing.T, dir, transcript string, resolve Resolver, args ...string) hookOutput {
	t.Helper()
	input, err := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       claude.RunTool,
		"tool_input":      Call{Dir: dir, Command: commandLine(args)},
		"cwd":             dir,
		"transcript_path": transcript,
	})
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run(claude.Claude{}, testCommands, bytes.NewReader(input), &stdout, &stderr, resolve); code != 0 || stderr.Len() != 0 {
		t.Fatalf("exit code %d, stderr %q", code, stderr.String())
	}
	var out struct {
		SystemMessage      string
		HookSpecificOutput struct {
			HookEventName, PermissionDecision, PermissionDecisionReason string
			UpdatedInput                                                json.RawMessage
		}
	}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || out.HookSpecificOutput.HookEventName != "PreToolUse" {
		t.Fatalf("stdout %q: %v", stdout.String(), err)
	}
	h := out.HookSpecificOutput
	got := hookOutput{Decision: h.PermissionDecision, Reason: h.PermissionDecisionReason, Message: out.SystemMessage}
	if len(h.UpdatedInput) > 0 {
		if err := json.Unmarshal(h.UpdatedInput, &got.Input); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(h.UpdatedInput, &got.Fields); err != nil {
			t.Fatal(err)
		}
	}
	return got
}

// commandLine is the command line that runs bot-sessions with args.
func commandLine(args []string) string {
	line := "bot-sessions"
	for _, a := range args {
		if a == "" || strings.ContainsAny(a, " \t'\"") {
			a = "'" + a + "'"
		}
		line += " " + a
	}
	return line
}

// recordShown records each draft of the command args in dir as shown, as
// bot-sessions show does.
func recordShown(t *testing.T, dir, mode string, resolve Resolver, args ...string) {
	t.Helper()
	drafts, err := ShowDrafts(dir, args, mode, testCommands, resolve)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range drafts {
		if err := RecordShown(dir, d); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHookAsks(t *testing.T) {
	t.Setenv("GH_REPO", "")
	t.Setenv(session.ModeEnv, "draft")
	dir := branchRepo(t, "main")
	writeFile(t, filepath.Join(dir, "body.md"), "Body text.\n")
	args := []string{"issue", "--repo", "o/r", "--title", "Fix it", "--body-file", "body.md"}
	pasted := chatTranscript(t, "Title: Fix it\n\n```\nBody text.\n```")
	if got := runHook(t, dir, pasted, nil, args...); got.Decision != "deny" || !strings.HasPrefix(got.Reason, chatcheck.DenyUnshown+"\n\n") {
		t.Errorf("pasted without show: output = %+v, want the unshown denial", got)
	}
	recordShown(t, dir, "draft", nil, args...)
	got := runHook(t, dir, "", nil, args...)
	a, err := Describe(dir, args, "draft", testCommands, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Decision != "ask" || got.Reason != "Action: bot-sessions issue\nRepository: o/r\nTitle: Fix it\nLabels: bot-sessions\nBody (from body.md):\nBody text." {
		t.Errorf("output = %+v, want an ask with the issue's prompt", got)
	}
	if want := map[string]any{"dir": dir, "command": "bot-sessions issue --repo o/r --title 'Fix it' --body-file body.md", "approval": Hash(a)}; !maps.Equal(got.Fields, want) {
		t.Errorf("updated input = %v, want %v", got.Fields, want)
	}
	writeFile(t, filepath.Join(dir, "body.md"), "Body text.\nMore.\n")
	if again := runHook(t, dir, "", nil, args...); again.Decision != "deny" {
		t.Errorf("changed body before show: output = %+v, want a deny", again)
	}
	recordShown(t, dir, "draft", nil, args...)
	if again := runHook(t, dir, "", nil, args...); again.Decision != "ask" || again.Input.Approval == got.Input.Approval {
		t.Errorf("changed body after show: output = %+v, want an ask with another approval hash", again)
	}
}

func TestHookGh(t *testing.T) {
	t.Setenv("GH_REPO", "")
	t.Setenv(session.ModeEnv, "build")
	dir := branchRepo(t, "main")
	writeFile(t, filepath.Join(dir, "c.md"), "Comment text.\n")
	args := []string{"gh", "issue", "comment", "12", "--repo", "o/r", "--body-file", "c.md"}
	if got := runHook(t, dir, "", nil, args...); got.Decision != "deny" || !strings.HasPrefix(got.Reason, chatcheck.DenyUnshown+"\n\n") {
		t.Errorf("before show: output = %+v, want the unshown denial", got)
	}
	recordShown(t, dir, "build", nil, args...)
	want := "Action: bot-sessions gh\nRepository: o/r\nCommand: gh issue comment 12 --repo o/r --body-file c.md\nTouches: #12\nBody (from c.md):\nComment text."
	if got := runHook(t, dir, "", nil, args...); got.Decision != "ask" || got.Reason != want || got.Input.Approval == "" {
		t.Errorf("after show: output = %+v, want an ask with the prompt %q", got, want)
	}
	auto := func(_ string, args []string) (Targets, error) { return Targets{Auto: args[0] == "gh"}, nil }
	if got := runHook(t, dir, "", auto, args...); got.Decision != "allow" || got.Input.Approval == "" {
		t.Errorf("auto file lists gh: output = %+v, want an allow with a hash", got)
	}
}

func TestHookDenies(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "body.md"), "Body text.\n")
	issue := []string{"issue", "--repo", "o/r", "--title", "Fix it", "--body-file", "body.md"}
	for _, tc := range []struct {
		name, mode string
		args       []string
		want       string
	}{
		{"issue outside a draft session", "build", issue, session.DenyIssueCreate("build")},
		{"unshown body names show", "draft", issue, chatcheck.DenyUnshown + "\n\nAction: bot-sessions issue\nRepository: o/r\nNext: bot-sessions show issue --repo o/r --title 'Fix it' --body-file body.md"},
		{"unreadable body", "draft", []string{"issue", "--repo", "o/r", "--title", "Fix it", "--body-file", "missing.md"}, chatcheck.DenyUnknown},
		{"unprotected command", "build", []string{"status"}, "bot-sessions status runs without approval"},
		{"missing arguments", "build", nil, "the run tool needs dir"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(session.ModeEnv, tc.mode)
			if got := runHook(t, dir, "", nil, tc.args...); got.Decision != "deny" || !strings.HasPrefix(got.Reason, tc.want) || got.Input.Approval != "" {
				t.Errorf("output = %+v, want a deny that starts with %q", got, tc.want)
			}
		})
	}
}

func TestHookRequiresShownPlan(t *testing.T) {
	t.Setenv(session.ModeEnv, "plan")
	const plan = "# Plan for #14\n\nBranch: `feat/x`\n\n## 1. Change x\n"
	resolve := func(_ string, args []string) (Targets, error) {
		action := "bot-sessions " + args[0]
		if args[0] == "14" {
			action = "bot-sessions build"
		}
		return Targets{Issues: []int{14}, Drafts: []chatcheck.Draft{{Action: action, Repo: "o/r", Plans: []chatcheck.Plan{{Path: "/repo/plans/14.draft.md", Text: plan}}}}}, nil
	}
	pasted := chatTranscript(t, "Here is the plan.\n\n"+plan+"\nApproving it now.")
	for _, args := range [][]string{{"build", "14"}, {"approve", "14"}, {"14"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			dir := branchRepo(t, "main")
			got := runHook(t, dir, pasted, resolve, args...)
			if args[0] == "build" {
				assertGolden(t, "approval-plan-unshown-deny", got.Reason)
			}
			next := "\nNext: bot-sessions show " + strings.Join(args, " ")
			if got.Decision != "deny" || !strings.HasPrefix(got.Reason, chatcheck.DenyUnshown+"\n\n") || !strings.HasSuffix(got.Reason, "\nRepository: o/r"+next) {
				t.Errorf("pasted without show: output = %+v, want the unshown denial", got)
			}
			recordShown(t, dir, "plan", resolve, args...)
			if got := runHook(t, dir, "", resolve, args...); got.Decision != "ask" || got.Input.Approval == "" {
				t.Errorf("shown plan: output = %+v, want an ask with a hash", got)
			}
		})
	}
}

func TestHookShownPlan(t *testing.T) {
	t.Setenv(session.ModeEnv, "plan")
	repo := branchRepo(t, "main")
	plan := "# Plan for #3\n\n## 1. Change x\n"
	resolve := func(_ string, args []string) (Targets, error) {
		return Targets{Issues: []int{3}, Drafts: []chatcheck.Draft{{Action: "bot-sessions build", Repo: "o/r", Plans: []chatcheck.Plan{{Path: "/repo/plans/3.draft.md", Text: plan}}}}}, nil
	}
	if got := runHook(t, repo, "", resolve, "build", "3"); got.Decision != "deny" {
		t.Errorf("before show records the plan: output = %+v, want a deny", got)
	}
	drafts, err := ShowDrafts(repo, []string{"build", "3"}, "plan", testCommands, resolve)
	if err != nil {
		t.Fatal(err)
	}
	if err := RecordShown(repo, drafts[0]); err != nil {
		t.Fatal(err)
	}
	if got := runHook(t, repo, "", resolve, "build", "3"); got.Decision != "ask" || got.Input.Approval == "" {
		t.Errorf("after show: output = %+v, want an ask with a hash", got)
	}
	plan = "# Plan for #3\n\n## 1. Change y\n"
	if got := runHook(t, repo, "", resolve, "build", "3"); got.Decision != "deny" || !strings.HasPrefix(got.Reason, chatcheck.DenyUnshown) {
		t.Errorf("after the plan changed: output = %+v, want the unshown denial", got)
	}
}

func TestHookAllowsAuto(t *testing.T) {
	t.Setenv(session.ModeEnv, "build")
	dir := branchRepo(t, "main")
	resolve := func(_ string, args []string) (Targets, error) { return Targets{Auto: args[0] == "merge"}, nil }
	got := runHook(t, dir, "", resolve, "merge", "5")
	a, err := Describe(dir, []string{"merge", "5"}, "build", testCommands, resolve)
	if err != nil {
		t.Fatal(err)
	}
	if got.Decision != "allow" || got.Input.Approval != Hash(a) {
		t.Errorf("output = %+v, want an allow with the action's hash", got)
	}
	if got := runHook(t, dir, "", resolve, "plan", "5"); got.Decision != "ask" || got.Input.Approval == "" {
		t.Errorf("plan: output = %+v, want an ask with a hash", got)
	}
}

// submitRepo is a repository with issue 3's worktree on feat/x and its pull
// request draft, and an origin on GitHub. It returns the main worktree.
func submitRepo(t *testing.T) string {
	t.Helper()
	repo := branchRepo(t, "main")
	top, err := exec.Command("git", "-C", repo, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatal(err)
	}
	repo = filepath.FromSlash(strings.TrimSpace(string(top)))
	mustGit(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	mustGit(t, repo, "worktree", "add", "-q", "-b", "feat/x", session.IssueDir(repo, 3))
	if err := os.Mkdir(filepath.Join(repo, "plans"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "plans", "3.pr.md"), "feat: add x\n\nAdds x.\n")
	return repo
}

func TestHookDeniesAutoUnshown(t *testing.T) {
	t.Setenv(session.ModeEnv, "build")
	repo := submitRepo(t)
	auto := func(_ string, _ []string) (Targets, error) { return Targets{Auto: true}, nil }
	pasted := chatTranscript(t, "Title: feat: add x\n\n```\nAdds x.\n```")
	for name, resolve := range map[string]Resolver{"auto": auto, "not auto": nil} {
		got := runHook(t, repo, pasted, resolve, "submit", "3")
		if got.Decision != "deny" || !strings.HasPrefix(got.Reason, chatcheck.DenyUnshown+"\n\nAction: bot-sessions submit\n") || !strings.HasSuffix(got.Reason, "\nNext: bot-sessions show submit 3") || got.Input.Approval != "" {
			t.Errorf("%s: output = %+v, want a deny that names show", name, got)
		}
	}
	recordShown(t, repo, "build", nil, "submit", "3")
	if got := runHook(t, repo, "", nil, "submit", "3"); got.Decision != "ask" || got.Input.Approval == "" {
		t.Errorf("not auto after show: output = %+v, want an ask with a hash", got)
	}
}

func TestHookDeniesUnusableDraft(t *testing.T) {
	t.Setenv(session.ModeEnv, "build")
	repo := submitRepo(t)
	path := filepath.Join(repo, "plans", "3.pr.md")
	writeFile(t, path, "feat: add x\nAdds x.\n")
	want := chatcheck.DenyUnknown + " Its title or body comes from " + path + ", which bot-sessions can't parse (a blank line must follow the title)."
	if got := runHook(t, repo, "", nil, "submit", "3"); got.Decision != "deny" || got.Reason != want {
		t.Errorf("unparsable draft: output = %+v, want a deny with reason %q", got, want)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	want = chatcheck.DenyUnknown + " Its title or body comes from " + path + ", which bot-sessions can't read."
	if got := runHook(t, repo, "", nil, "submit", "3"); got.Decision != "deny" || got.Reason != want {
		t.Errorf("missing draft: output = %+v, want a deny with reason %q", got, want)
	}
}

func TestHookPassesOtherTools(t *testing.T) {
	t.Parallel()
	input := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"bot-sessions merge 3"},"cwd":"/r"}`
	var stdout, stderr bytes.Buffer
	if code := Run(claude.Claude{}, testCommands, strings.NewReader(input), &stdout, &stderr, nil); code != 0 || stdout.Len() != 0 || stderr.Len() != 0 {
		t.Errorf("Bash: exit code %d, stdout %q, stderr %q; want 0 and no output", code, stdout.String(), stderr.String())
	}
	if got := runHook(t, t.TempDir(), "", nil, "status"); got.Decision != "deny" {
		t.Errorf("run tool control: output = %+v, want a deny", got)
	}
}

func TestHookShow(t *testing.T) {
	t.Setenv(session.ModeEnv, "build")
	repo := submitRepo(t)
	auto := func(_ string, _ []string) (Targets, error) { return Targets{Auto: true}, nil }
	got := runHook(t, repo, "", auto, "show", "submit", "3")
	a, err := Describe(repo, []string{"show", "submit", "3"}, "build", testCommands, auto)
	if err != nil {
		t.Fatal(err)
	}
	if got.Decision != "allow" || got.Message != "" || got.Input.Approval != Hash(a) {
		t.Errorf("show: output = %+v, want an allow without a message", got)
	}
	if got := runHook(t, repo, "", auto, "submit", "3"); got.Decision != "deny" || got.Message != "" {
		t.Errorf("before show records the draft: output = %+v, want a deny", got)
	}
	drafts, err := ShowDrafts(repo, []string{"submit", "3"}, "build", testCommands, auto)
	if err != nil {
		t.Fatal(err)
	}
	if err := RecordShown(repo, drafts[0]); err != nil {
		t.Fatal(err)
	}
	if got := runHook(t, repo, "", auto, "submit", "3"); got.Decision != "allow" || got.Input.Approval == "" {
		t.Errorf("after show: output = %+v, want an allow with a hash", got)
	}
	writeFile(t, filepath.Join(repo, "plans", "3.pr.md"), "feat: add x\n\nAdds x and y.\n")
	if got := runHook(t, repo, "", auto, "submit", "3"); got.Decision != "deny" || !strings.HasPrefix(got.Reason, chatcheck.DenyUnshown) {
		t.Errorf("after the body changed: output = %+v, want a deny", got)
	}
	if got := runHook(t, repo, "", auto, "show", "build", "3"); got.Decision != "deny" || !strings.Contains(got.Reason, "sends no title, body or plan") {
		t.Errorf("show without a draft: output = %+v, want a deny", got)
	}
}
