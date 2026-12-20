package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/issueflags"
)

func runApprovalCommand(t *testing.T, e *env, command string) (int, string) {
	t.Helper()
	return runApprovalCommandWith(t, e, command, "")
}

// runApprovalCommandWith runs bot-sessions approval with the transcript whose
// current turn shows chat.
func runApprovalCommandWith(t *testing.T, e *env, command, chat string) (int, string) {
	t.Helper()
	transcript := filepath.Join(t.TempDir(), "session.jsonl")
	text, _ := json.Marshal(chat)
	lines := `{"type":"user","message":{"content":"go"}}` + "\n" +
		`{"type":"assistant","message":{"content":[{"type":"text","text":` + string(text) + `}]}}` + "\n"
	if err := os.WriteFile(transcript, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	input, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]string{"command": command},
		"cwd":             e.dir,
		"transcript_path": transcript,
	})
	e.stdin = bytes.NewReader(input)
	var stdout, stderr bytes.Buffer
	code := e.run([]string{"approval"}, &stdout, &stderr)
	return code, stdout.String()
}

// hookDecision returns the permission decision and its reason from the approval hook's
// stdout.
func hookDecision(t *testing.T, stdout string) (decision, reason string) {
	t.Helper()
	var out struct {
		HookSpecificOutput struct {
			PermissionDecision       string `json:"permissionDecision"`
			PermissionDecisionReason string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("stdout %q: %v", stdout, err)
	}
	return out.HookSpecificOutput.PermissionDecision, out.HookSpecificOutput.PermissionDecisionReason
}

func TestApprovalCommand(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	mustGit(t, e.dir, "init", "-q")
	e.fetchMergeTargets = func(*env, string, string, []int) (map[int]gh.MergeTarget, error) {
		return map[int]gh.MergeTarget{3: {OpenPRs: []int{5}}}, nil
	}
	code, out := runApprovalCommand(t, e, "bot-sessions merge 3")
	if code != 0 || !strings.Contains(out, "Pull requests: #5") || !strings.Contains(out, `"permissionDecision":"ask"`) || !strings.Contains(out, `"hookEventName":"PreToolUse"`) {
		t.Errorf("merge: code %d, stdout %q, want a PreToolUse ask", code, out)
	}
	// Tests run outside a draft session, where the approval hook denies filing an issue.
	code, out = runApprovalCommand(t, e, "bot-sessions issue --repo o/r --title T --body-file b.md")
	if decision, reason := hookDecision(t, out); code != 0 || decision != "deny" || !strings.Contains(reason, "bot-sessions draft") {
		t.Errorf("issue: code %d, stdout %q, want a deny that names bot-sessions draft", code, out)
	}
	for _, command := range []string{"gh issue list", "gh issue close 1 --repo o/r", "git push origin feat/x"} {
		code, out = runApprovalCommand(t, e, command)
		if code != 0 || out != "" {
			t.Errorf("%s: code %d, stdout %q, want exit 0 and nothing", command, code, out)
		}
	}
}

func TestApprovalSelectedIssues(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	mustGit(t, e.dir, "init", "-q")
	e.rangeIssues = func(*env, int, int) ([]int, error) { return []int{12}, nil }
	e.rangePRs = func(*env, int, int) ([]int, error) { return []int{13}, nil }
	e.fetchNumbers = func(*env, string, string, []int) (map[int][]int, error) { return map[int][]int{13: {14}}, nil }
	code, out := runApprovalCommand(t, e, "bot-sessions plan 12:13")
	decision, reason := hookDecision(t, out)
	if code != 0 || decision != "ask" || !strings.Contains(reason, "PR #13 closes #14") || !strings.Contains(reason, "Issues: "+refs([]int{12, 14})) {
		t.Fatalf("code %d, output %s", code, out)
	}
}

func TestApprovalChangedTargets(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	issue := 3
	e.fetchNumbers = func(*env, string, string, []int) (map[int][]int, error) {
		return map[int][]int{7: {issue}}, nil
	}
	d := approval.Evaluate("bot-sessions plan 7", "", e.dir, "build", e.approvalTargets)
	if len(d.Actions) != 1 {
		t.Fatal(d)
	}
	a := d.Actions[0]
	if !approval.Matches(a, e.dir, a.Args, "build", e.approvalTargets) {
		t.Fatal("unchanged pull request was rejected")
	}
	issue = 4
	if approval.Matches(a, e.dir, a.Args, "build", e.approvalTargets) {
		t.Fatal("a different issue was accepted")
	}
}

func TestChangedDraftAndSessionMode(t *testing.T) {
	t.Setenv(modeEnv, "draft")
	dir := t.TempDir()
	e := testEnv(t, dir)
	calls := fakeGh(t, e, nil, nil)
	writeFile(t, filepath.Join(dir, "body.md"), "first")
	d := approval.Evaluate("bot-sessions issue --repo o/r --title T --body-file body.md", "", dir, "draft", nil)
	if len(d.Actions) != 1 || !approval.Matches(d.Actions[0], dir, d.Actions[0].Args, "draft", nil) {
		t.Fatalf("unchanged: %+v", d)
	}
	req := issueflags.Request{Repo: "o/r", Title: "T", BodyFile: "body.md"}
	e.liveSession, e.liveMode = true, "build"
	var stderr bytes.Buffer
	if code := e.runIssue(req, io.Discard, &stderr); code != 1 || !strings.Contains(stderr.String(), "bot-sessions draft") || len(*calls) != 0 {
		t.Fatalf("forged mode: %s %v", stderr.String(), *calls)
	}
	e.liveMode, e.approved = "draft", &d.Actions[0]
	writeFile(t, filepath.Join(dir, "body.md"), "second")
	stderr.Reset()
	if approval.Matches(*e.approved, dir, e.approved.Args, "draft", nil) || e.runIssue(req, io.Discard, &stderr) != 1 || !strings.Contains(stderr.String(), "fresh maintainer approval") || len(*calls) != 0 {
		t.Fatalf("changed draft: %s %v", stderr.String(), *calls)
	}
}
