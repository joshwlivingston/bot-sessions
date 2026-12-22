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

func TestHookAsks(t *testing.T) {
	t.Setenv("GH_REPO", "")
	t.Setenv(session.ModeEnv, "draft")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "body.md"), "Body text.\n")
	args := []string{"issue", "--repo", "o/r", "--title", "Fix it", "--body-file", "body.md"}
	shown := chatTranscript(t, "Title: Fix it\n\n```\nBody text.\n```")
	got := runHook(t, dir, shown, nil, args...)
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
	if again := runHook(t, dir, chatTranscript(t, "Title: Fix it\n\n```\nBody text.\nMore.\n```"), nil, args...); again.Input.Approval == got.Input.Approval {
		t.Error("a changed body kept the same approval hash")
	}
	t.Run("unreadable chat", func(t *testing.T) {
		got := runHook(t, dir, "", nil, args...)
		if got.Decision != "ask" || !strings.HasPrefix(got.Reason, chatcheck.NoChatWarning+"\n\nAction: bot-sessions issue\n") {
			t.Errorf("output = %+v, want an ask that starts with the warning", got)
		}
	})
}

func TestHookDenies(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "body.md"), "Body text.\n")
	issue := []string{"issue", "--repo", "o/r", "--title", "Fix it", "--body-file", "body.md"}
	shown := chatTranscript(t, "Title: Fix it\n\n```\nBody text.\n```")
	for _, tc := range []struct {
		name, mode, transcript string
		args                   []string
		want                   string
	}{
		{"issue outside a draft session", "build", shown, issue, session.DenyIssueCreate("build")},
		{"unshown body", "draft", chatTranscript(t, "Filing it now."), issue, chatcheck.DenyUnshown},
		{"unshown body names show", "draft", chatTranscript(t, "Filing it now."), issue, chatcheck.DenyUnshown + "\n\nAction: bot-sessions issue\nRepository: o/r\nMissing: title; body\nNext: bot-sessions show issue --repo o/r --title 'Fix it' --body-file body.md"},
		{"unreadable body", "draft", shown, []string{"issue", "--repo", "o/r", "--title", "Fix it", "--body-file", "missing.md"}, chatcheck.DenyUnknown},
		{"unprotected command", "build", shown, []string{"status"}, "bot-sessions status runs without approval"},
		{"missing arguments", "build", shown, nil, "the run tool needs dir"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(session.ModeEnv, tc.mode)
			if got := runHook(t, dir, tc.transcript, nil, tc.args...); got.Decision != "deny" || !strings.HasPrefix(got.Reason, tc.want) || got.Input.Approval != "" {
				t.Errorf("output = %+v, want a deny that starts with %q", got, tc.want)
			}
		})
	}
}

func TestHookRequiresShownPlan(t *testing.T) {
	t.Setenv(session.ModeEnv, "plan")
	dir := t.TempDir()
	const plan = "# Plan for #14\n\nBranch: `feat/x`\n\n## 1. Change x\n"
	resolve := func(_ string, args []string) (Targets, error) {
		action := "bot-sessions " + args[0]
		if args[0] == "14" {
			action = "bot-sessions build"
		}
		return Targets{Issues: []int{14}, Drafts: []chatcheck.Draft{{Action: action, Repo: "o/r", Plans: []chatcheck.Plan{{Path: "/repo/plans/14.draft.md", Text: plan}}}}}, nil
	}
	unshown := chatTranscript(t, "The plan is ready.")
	shown := chatTranscript(t, "Here is the plan.\n\n"+plan+"\nApproving it now.")
	for _, args := range [][]string{{"build", "14"}, {"approve", "14"}, {"14"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			got := runHook(t, dir, unshown, resolve, args...)
			if args[0] == "build" {
				assertGolden(t, "approval-plan-unshown-deny", got.Reason)
			}
			next := "\nNext: bot-sessions show " + strings.Join(args, " ")
			if got.Decision != "deny" || !strings.HasPrefix(got.Reason, chatcheck.DenyUnshownPlan+"\n\n") || !strings.HasSuffix(got.Reason, "\nMissing: plan in /repo/plans/14.draft.md"+next) {
				t.Errorf("output = %+v, want the unshown plan denial", got)
			}
			if got := runHook(t, dir, shown, resolve, args...); got.Decision != "ask" || got.Input.Approval == "" {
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
	unshown := chatTranscript(t, "The plan is ready.")
	if got := runHook(t, repo, unshown, resolve, "build", "3"); got.Decision != "deny" {
		t.Errorf("before show records the plan: output = %+v, want a deny", got)
	}
	drafts, err := ShowDrafts(repo, []string{"build", "3"}, "plan", testCommands, resolve)
	if err != nil {
		t.Fatal(err)
	}
	if err := RecordShown(repo, drafts[0]); err != nil {
		t.Fatal(err)
	}
	if got := runHook(t, repo, unshown, resolve, "build", "3"); got.Decision != "ask" || got.Input.Approval == "" {
		t.Errorf("after show: output = %+v, want an ask with a hash", got)
	}
	plan = "# Plan for #3\n\n## 1. Change y\n"
	if got := runHook(t, repo, unshown, resolve, "build", "3"); got.Decision != "deny" || !strings.HasPrefix(got.Reason, chatcheck.DenyUnshownPlan) {
		t.Errorf("after the plan changed: output = %+v, want the unshown plan denial", got)
	}
}

func TestHookAllowsAuto(t *testing.T) {
	t.Setenv(session.ModeEnv, "build")
	dir := branchRepo(t, "main")
	resolve := func(_ string, args []string) (Targets, error) { return Targets{Auto: args[0] == "merge"}, nil }
	got := runHook(t, dir, chatTranscript(t, "Merging."), resolve, "merge", "5")
	a, err := Describe(dir, []string{"merge", "5"}, "build", testCommands, resolve)
	if err != nil {
		t.Fatal(err)
	}
	if got.Decision != "allow" || got.Input.Approval != Hash(a) {
		t.Errorf("output = %+v, want an allow with the action's hash", got)
	}
	if got := runHook(t, dir, chatTranscript(t, "Planning."), resolve, "plan", "5"); got.Decision != "ask" || got.Input.Approval == "" {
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
	unshown := chatTranscript(t, "Submitting.")
	got := runHook(t, repo, unshown, auto, "submit", "3")
	if got.Decision != "deny" || !strings.HasPrefix(got.Reason, chatcheck.DenyUnshown+"\n\n") || !strings.HasSuffix(got.Reason, "\nMissing: title; body\nNext: bot-sessions show submit 3") || got.Input.Approval != "" {
		t.Errorf("unshown: output = %+v, want a deny that names what is missing", got)
	}
	a, err := Describe(repo, []string{"submit", "3"}, "build", testCommands, auto)
	if err != nil {
		t.Fatal(err)
	}
	shown := chatTranscript(t, "Title: feat: add x\n\n```\nAdds x.\n```")
	if got := runHook(t, repo, shown, auto, "submit", "3"); got.Decision != "allow" || got.Input.Approval != Hash(a) {
		t.Errorf("shown: output = %+v, want an allow with the action's hash", got)
	}
	if got := runHook(t, repo, unshown, nil, "submit", "3"); got.Decision != "ask" || !strings.HasPrefix(got.Reason, chatcheck.UnshownWarning+"\n\n") {
		t.Errorf("not auto: output = %+v, want an ask that starts with the warning", got)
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
	unshown := chatTranscript(t, "Submitting.")
	got := runHook(t, repo, unshown, auto, "show", "submit", "3")
	a, err := Describe(repo, []string{"show", "submit", "3"}, "build", testCommands, auto)
	if err != nil {
		t.Fatal(err)
	}
	want := "Action: bot-sessions submit\nRepository: o/r (from the origin remote)\nIssue: #3\nBase: main\nTitle: feat: add x\n\n```\nAdds x.\n```\n"
	if got.Decision != "allow" || got.Message != want || got.Input.Approval != Hash(a) {
		t.Errorf("show: output = %+v, want an allow with the draft as its message", got)
	}
	if got := runHook(t, repo, unshown, auto, "submit", "3"); got.Decision != "deny" || got.Message != "" {
		t.Errorf("before show records the draft: output = %+v, want a deny", got)
	}
	drafts, err := ShowDrafts(repo, []string{"submit", "3"}, "build", testCommands, auto)
	if err != nil {
		t.Fatal(err)
	}
	if err := RecordShown(repo, drafts[0]); err != nil {
		t.Fatal(err)
	}
	if got := runHook(t, repo, unshown, auto, "submit", "3"); got.Decision != "allow" || got.Input.Approval == "" {
		t.Errorf("after show: output = %+v, want an allow with a hash", got)
	}
	writeFile(t, filepath.Join(repo, "plans", "3.pr.md"), "feat: add x\n\nAdds x and y.\n")
	if got := runHook(t, repo, unshown, auto, "submit", "3"); got.Decision != "deny" || !strings.HasPrefix(got.Reason, chatcheck.DenyUnshown) {
		t.Errorf("after the body changed: output = %+v, want a deny", got)
	}
	if got := runHook(t, repo, unshown, auto, "show", "build", "3"); got.Decision != "deny" || !strings.Contains(got.Reason, "sends no title, body or plan") {
		t.Errorf("show without a draft: output = %+v, want a deny", got)
	}
}
