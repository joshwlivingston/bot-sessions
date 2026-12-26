package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/issueflags"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

func runApprovalCommand(t *testing.T, e *env, command string) (int, string) {
	t.Helper()
	return runApprovalCommandWith(t, e, command, "")
}

// runApprovalCommandWith runs bot-sessions approval with the transcript whose
// current turn shows chat. A command that starts with bot-sessions is a call
// of the run tool, and any other command is a call of the Bash tool.
func runApprovalCommandWith(t *testing.T, e *env, command, chat string) (int, string) {
	t.Helper()
	transcript := filepath.Join(t.TempDir(), "session.jsonl")
	text, _ := json.Marshal(chat)
	lines := `{"type":"user","message":{"content":"go"}}` + "\n" +
		`{"type":"assistant","message":{"content":[{"type":"text","text":` + string(text) + `}]}}` + "\n"
	if err := os.WriteFile(transcript, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	tool, toolInput := "Bash", any(map[string]string{"command": command})
	if strings.HasPrefix(command, "bot-sessions ") {
		tool, toolInput = claude.RunTool, approval.Call{Dir: e.dir, Command: command}
	}
	input, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       tool,
		"tool_input":      toolInput,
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
	for _, command := range []string{
		"gh issue list",
		"gh issue close 1 --repo o/r",
		"git push origin feat/x",
		"gh pr checks 12 --repo joshwlivingston/bot-sessions --watch",
		"gh run view 99 --repo joshwlivingston/bot-sessions --log-failed",
		"gh issue view 84 --repo joshwlivingston/bot-sessions --comments",
		"gh --repo joshwlivingston/bot-sessions issue comment 84 --body-file c.md",
		`Get-ChildItem C:\projects\bot-sessions -Recurse`,
		"git -C C:/projects/bot-sessions log --oneline -3",
		"git clone https://github.com/joshwlivingston/bot-sessions x",
		"grep -rn foo internal/bot-sessions plan",
		"bash build.sh",
	} {
		code, out = runApprovalCommand(t, e, command)
		if code != 0 || out != "" {
			t.Errorf("%s: code %d, stdout %q, want exit 0 and nothing", command, code, out)
		}
	}
}

func TestApprovalDeclarations(t *testing.T) {
	t.Parallel()
	want := approval.Commands{
		"approval":      {NoApproval: true},
		"attach":        {NoApproval: true},
		"completion":    {NoApproval: true},
		"doctor":        {NoApproval: true},
		"draft":         {NoApproval: true},
		"gh":            {NoApproval: true},
		"help":          {NoApproval: true},
		"opt-in":        {NoApproval: true},
		"project-hook":  {NoApproval: true},
		"refresh":       {NoApproval: true},
		"render-plan":   {NoApproval: true},
		"review-branch": {NoApproval: true},
		"review-gate":   {NoApproval: true},
		"rules":         {NoApproval: true},
		"session":       {NoApproval: true},
		"session-hook":  {NoApproval: true},
		"sessions":      {NoApproval: true},
		"setup":         {NoApproval: true},
		"status":        {NoApproval: true},
		"test":          {NoApproval: true},
		"tui":           {NoApproval: true},
		"wait":          {NoApproval: true},
		"build":         {HandOff: true},
		"":              {HandOff: true},
		"end":           {HandOff: true},
		"plan":          {HandOff: true},
		"restart":       {HandOff: true},
		"resume":        {},
		"replan":        {HandOff: true},
		"review":        {HandOff: true},
		"approve":       {},
		"defaults":      {},
		"issue":         {},
		"merge":         {},
		"prune":         {},
		"queue":         {HandOff: true},
		"ready":         {},
		"release":       {},
		"show":          {},
		"submit":        {},
	}
	got := approvalCommands()
	for name, c := range want {
		if g, ok := got[name]; !ok || g != c {
			t.Errorf("%q: declaration %+v (found %v), want %+v", name, g, ok, c)
		}
	}
	for name, c := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("%q: unexpected declaration %+v", name, c)
		}
	}
}

func TestUndeclaredCommandAsks(t *testing.T) {
	t.Parallel()
	root := newRootCmd(&env{}, io.Discard, io.Discard)
	root.AddCommand(&cobra.Command{Use: "newcmd", Run: func(*cobra.Command, []string) {}})
	commands := declaredCommands(root)
	dir := t.TempDir()
	a, err := approval.Describe(dir, []string{"newcmd", "5"}, "build", commands, nil)
	if err != nil || !strings.Contains(a.Prompt, "Action: bot-sessions newcmd\n") {
		t.Errorf("newcmd: %+v, %v, want a prompt for bot-sessions newcmd", a, err)
	}
	if !commands["newcmd"].Protected("newcmd", []string{"newcmd", "5"}, "build", false) {
		t.Error("newcmd is unprotected")
	}
	if a, err := approval.Describe(dir, []string{"status"}, "build", commands, nil); err == nil {
		t.Errorf("status: %+v, want no prompt", a)
	}
}

func TestApprovalQueue(t *testing.T) {
	t.Parallel()
	e := newQueueEnv(t)
	a, err := approval.Describe(e.dir, []string{"queue", "40", "61"}, "build", approvalCommands(), e.approvalTargets)
	if want := "Issues: " + refs([]int{40, 61}); err != nil || !strings.Contains(a.Prompt, want) {
		t.Fatalf("queue 40 61: %q, %v, want %q", a.Prompt, err, want)
	}
	a, err = approval.Describe(e.dir, []string{"queue", "--all", "--yes"}, "build", approvalCommands(), e.approvalTargets)
	if want := "Issues: " + refs([]int{40, 41}); err != nil || !strings.Contains(a.Prompt, want) {
		t.Fatalf("queue --all --yes: %q, %v, want %q", a.Prompt, err, want)
	}
	for _, args := range [][]string{{"queue"}, {"queue", "--refresh"}, {"queue", "--remove", "40"}} {
		if _, err := approval.Describe(e.dir, args, "build", approvalCommands(), e.approvalTargets); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestQueuePollerSkipsBroker(t *testing.T) {
	// A session's endpoint without a reachable broker refuses each command
	// that asks.
	t.Setenv(runner.AgentEnv, "missing")
	e := testEnv(t, t.TempDir())
	for _, tc := range []struct {
		args []string
		want error
	}{
		{[]string{"queue", "--poll"}, nil},
		{[]string{"queue"}, broker.ErrApproval},
	} {
		cmd, rest, err := newRootCmd(e, io.Discard, io.Discard).Find(tc.args)
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.ParseFlags(rest); err != nil {
			t.Fatal(err)
		}
		e.runArgs = tc.args
		if err := e.checkApproval(cmd); !errors.Is(err, tc.want) {
			t.Errorf("%v: error %v, want %v", tc.args, err, tc.want)
		}
	}
}

func TestAutoListNeedsRunTool(t *testing.T) {
	// A session's endpoint without a reachable broker refuses each command
	// that asks.
	t.Setenv(runner.AgentEnv, "missing")
	e := testEnv(t, t.TempDir())
	for _, tc := range []struct {
		args []string
		want error
	}{
		{[]string{"test", "--draft", "--draft-auto", "merge"}, broker.ErrApproval},
		{[]string{"test", "--draft"}, nil},
		{[]string{"draft", "--auto=merge", "x"}, broker.ErrApproval},
		// draft is protected in a setup session, and only a reachable broker
		// reports the session's mode.
		{[]string{"draft", "x"}, broker.ErrApproval},
	} {
		cmd, rest, err := newRootCmd(e, io.Discard, io.Discard).Find(tc.args)
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.ParseFlags(rest); err != nil {
			t.Fatal(err)
		}
		e.runArgs = tc.args
		if err := e.checkApproval(cmd); !errors.Is(err, tc.want) {
			t.Errorf("%v: error %v, want %v", tc.args, err, tc.want)
		}
	}
}

func TestGhWriteNeedsRunTool(t *testing.T) {
	// A session's endpoint without a reachable broker refuses each command
	// that asks.
	t.Setenv(runner.AgentEnv, "missing")
	e := testEnv(t, t.TempDir())
	calls := stubGhCommand(e, "done", false)
	code, _, stderr := runGhArgs(e, "issue close 12")
	if want := "run bot-sessions gh issue close 12 with the run tool of the bot-sessions MCP server"; code == 0 || !strings.Contains(stderr, broker.ErrApproval.Error()) || !strings.Contains(stderr, want) {
		t.Errorf("gh issue close 12: exit code = %d, stderr = %q, want a refusal that names %q", code, stderr, want)
	}
	if len(*calls) != 0 {
		t.Errorf("gh issue close 12: gh ran %q, want no run", *calls)
	}
	var stderr2 bytes.Buffer
	if code := e.run([]string{"gh", "issue", "comment", "12", "--body", "two words"}, io.Discard, &stderr2); code == 0 || !strings.Contains(stderr2.String(), "run bot-sessions gh issue comment 12 --body \"two words\" with the run tool") {
		t.Errorf("gh issue comment with a quoted body: exit code = %d, stderr = %q, want the command line quoted", code, stderr2.String())
	}
	if code, stdout, stderr := runGhArgs(e, "issue view 12"); code != 0 || stdout != "done\n" || len(*calls) != 1 {
		t.Errorf("gh issue view 12: exit code = %d, stdout = %q, stderr = %q, want gh's output", code, stdout, stderr)
	}
}

func TestReadyNeedsRunTool(t *testing.T) {
	t.Setenv(runner.AgentEnv, "missing")
	e := testEnv(t, newStartRepo(t))
	stubGhRepo(t, e)
	calls := fakeGh(t, e, nil, nil)
	var stderr bytes.Buffer
	if code := e.run([]string{"ready", "12"}, io.Discard, &stderr); code == 0 || !strings.Contains(stderr.String(), broker.ErrApproval.Error()) {
		t.Errorf("ready 12: exit code = %d, stderr = %q, want a refusal that names %q", code, stderr.String(), broker.ErrApproval)
	}
	if len(*calls) != 0 {
		t.Errorf("ready 12: gh ran %q, want no run", *calls)
	}
}

// TestDraftWithoutMCPServer runs copies of the test binary as Claude Code
// and as bot-sessions in a session that bot-sessions didn't start, and so
// lacks the bot-sessions MCP server.
func TestDraftWithoutMCPServer(t *testing.T) {
	t.Setenv(runner.AgentEnv, "")
	t.Setenv("BOT_SESSIONS_HELPER", "shell")
	code, self := copyTestBinary(t, claude.Program), copyTestBinary(t, "bot-sessions")
	finding := filepath.Join(t.TempDir(), "finding.md")
	if err := os.WriteFile(finding, []byte("A finding"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		paths  []string
		args   []string
		refuse bool
	}{
		{"draft", []string{code, self}, []string{"draft", "A finding"}, false},
		{"test --draft", []string{code, self, self}, []string{"draft", "--file", finding}, false},
		{"merge", []string{code, self}, []string{"merge", "5"}, true},
		{"session", []string{code, self}, []string{"session", "--issue", "5", "--mode", "build", "--", "claude"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(tc.paths[0], tc.args...)
			cmd.Dir = t.TempDir()
			cmd.Env = append(os.Environ(), "BOT_SESSIONS_RELAY="+strings.Join(tc.paths[1:], string(os.PathListSeparator)))
			out, err := cmd.CombinedOutput()
			if refused := strings.Contains(string(out), broker.ErrApproval.Error()); refused != tc.refuse || (err != nil) != tc.refuse {
				t.Fatalf("error %v, output %s", err, out)
			}
		})
	}
}

func TestApprovalHandOffLine(t *testing.T) {
	t.Parallel()
	const line = "Session: when this session's step is done"
	dir := t.TempDir()
	if a, _ := approval.Describe(dir, []string{"build", "5"}, "build", approvalCommands(), nil); !strings.Contains(a.Prompt, line) {
		t.Errorf("build: %q, want the hand-off line", a.Prompt)
	}
	if a, _ := approval.Describe(dir, []string{"merge", "5"}, "build", approvalCommands(), nil); a.Prompt == "" || strings.Contains(a.Prompt, line) {
		t.Errorf("merge: %q, want a prompt without the hand-off line", a.Prompt)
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

func TestApprovalStoppedNextStep(t *testing.T) {
	t.Parallel()
	e, wt := handOffPlan(t, false)
	if _, err := e.updateRecord(wt, func(r *session.Session) {
		r.TakeNext()
		r.RecordNext([]string{"14"})
	}); err != nil {
		t.Fatal(err)
	}
	got, err := approval.Describe(e.dir, []string{"14"}, "build", approvalCommands(), e.approvalTargets)
	if err != nil || !strings.Contains(got.Prompt, "bot-sessions 14") || len(recordedNext(t, e)) == 0 {
		t.Fatalf("hand-off changed or missing: %+v, %v", got, err)
	}
}

func TestApprovalFlagBeforeSubcommand(t *testing.T) {
	t.Parallel()
	e, _ := handOffPlan(t, false)
	for _, args := range [][]string{{"--agent", "codex", "queue", "14"}, {"--agent", "codex", "plan", "14"}} {
		if a, err := approval.Describe(e.dir, args, "build", approvalCommands(), e.approvalTargets); err == nil {
			t.Errorf("%q: %+v, want no bot-sessions N action", args, a)
		}
	}
	a, err := approval.Describe(e.dir, []string{"--agent", "claude", "14"}, "build", approvalCommands(), e.approvalTargets)
	if err != nil || !slices.Equal(a.Args, []string{"--agent", "claude", "14"}) {
		t.Fatalf("bot-sessions --agent claude 14: %+v, %v", a, err)
	}
}

func TestApprovalSequentialHandOffs(t *testing.T) {
	t.Parallel()
	e, _, _, _ := buildPlans(t, []int{14, 16}, []int{14, 16})
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue, 16: openIssue}, []gh.Issue{issue(14), issue(16)})
	for n, next := range map[int][]string{14: {"end", "14"}, 16: {"16", "14"}} {
		if _, err := e.updateRecord(worktreeOf(t, e, n), func(r *session.Session) {
			r.WrapperPID, r.Started = 0, time.Now().Add(-time.Hour)
			r.RecordNext(next)
		}); err != nil {
			t.Fatal(err)
		}
	}
	a, err := approval.Describe(e.dir, []string{"14", "16"}, "build", approvalCommands(), e.approvalTargets)
	if err != nil || strings.Count(a.Prompt, "bot-sessions end 14") != 1 || !strings.Contains(a.Prompt, "bot-sessions 16 14") {
		t.Fatalf("hand-offs: %+v, %v", a, err)
	}
}

func TestApprovalLookupFailure(t *testing.T) {
	t.Parallel()
	e, _ := handOffPlan(t, false)
	e.fetchNumbers = func(*env, string, string, []int) (map[int][]int, error) { return nil, errors.New("offline") }
	got, err := approval.Describe(e.dir, []string{"end", "14", "15"}, "build", approvalCommands(), e.approvalTargets)
	if err != nil || !strings.Contains(got.Prompt, "offline") || !strings.Contains(got.Prompt, "Issues: #14") {
		t.Fatalf("recorded issue: %+v, %v", got, err)
	}
	if _, err = approval.Describe(e.dir, []string{"plan", "15"}, "build", approvalCommands(), e.approvalTargets); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("unresolved selection: %v", err)
	}
}

func TestApprovalChangedTargets(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	issue := 3
	e.fetchNumbers = func(*env, string, string, []int) (map[int][]int, error) {
		return map[int][]int{7: {issue}}, nil
	}
	a, err := approval.Describe(e.dir, []string{"plan", "7"}, "build", approvalCommands(), e.approvalTargets)
	if err != nil {
		t.Fatal(err)
	}
	if !approval.Matches(a, approvalCommands(), e.dir, a.Args, "build", e.approvalTargets) {
		t.Fatal("unchanged pull request was rejected")
	}
	issue = 4
	if approval.Matches(a, approvalCommands(), e.dir, a.Args, "build", e.approvalTargets) {
		t.Fatal("a different issue was accepted")
	}
}

func TestChangedApprovalEffects(t *testing.T) {
	t.Parallel()
	t.Run("prune", func(t *testing.T) {
		e := testEnv(t, newStartRepo(t))
		setSessionsDir(t, e)
		a, err := approval.Describe(e.dir, []string{"prune"}, "build", approvalCommands(), e.approvalTargets)
		if err != nil {
			t.Fatal(err)
		}
		e.approved = &a
		if err := e.prune(io.Discard); err != nil {
			t.Fatal(err)
		}
		addRecord(t, e, session.Session{Worktree: t.TempDir()})
		if err := e.prune(io.Discard); err == nil || !strings.Contains(err.Error(), "changed after the maintainer approved it") {
			t.Fatalf("changed selection: %v", err)
		}
		if records, err := e.loadSessions(); err != nil || len(records) != 1 {
			t.Fatalf("lost session: %v, %v", records, err)
		}
	})
	t.Run("prune deleted worktree", func(t *testing.T) {
		dir := newStartRepo(t)
		e := testEnv(t, dir)
		setSessionsDir(t, e)
		a, err := approval.Describe(e.dir, []string{"prune"}, "build", approvalCommands(), e.approvalTargets)
		if err != nil {
			t.Fatal(err)
		}
		e.approved = &a
		gone := deletedWorktree(t, e, dir)
		if err := e.prune(io.Discard); err == nil || !strings.Contains(err.Error(), "changed after the maintainer approved it") {
			t.Fatalf("changed entries: %v", err)
		}
		if entries, err := e.git.PrunableWorktrees(dir); err != nil || len(entries) != 1 || !e.samePath(filepath.FromSlash(entries[0]), gone) {
			t.Fatalf("git's entries = %q, %v, want %s kept", entries, err, gone)
		}
		a, err = approval.Describe(e.dir, []string{"prune"}, "build", approvalCommands(), e.approvalTargets)
		if err != nil {
			t.Fatal(err)
		}
		e.approved = &a
		if err := e.prune(io.Discard); err != nil {
			t.Fatalf("prune after a fresh approval: %v", err)
		}
		if entries, err := e.git.PrunableWorktrees(dir); err != nil || entries != nil {
			t.Fatalf("git's entries after prune = %q, %v, want none", entries, err)
		}
	})
	t.Run("merge", func(t *testing.T) {
		targets := map[int]gh.MergeTarget{3: {OpenPRs: []int{5}}}
		e, merged := setMerge(t, targets)
		a, err := approval.Describe(e.dir, []string{"merge", "3"}, "build", approvalCommands(), e.approvalTargets)
		if err != nil {
			t.Fatal(err)
		}
		e.approved = &a
		targets[3] = gh.MergeTarget{OpenPRs: []int{6}}
		var stderr bytes.Buffer
		if e.merge([]int{3}, nil, io.Discard, &stderr) != 1 || len(*merged) != 0 || !strings.Contains(stderr.String(), "changed after the maintainer approved it") {
			t.Fatalf("merged %v, stderr %s", *merged, stderr.String())
		}
	})
	t.Run("bot-sessions N", func(t *testing.T) {
		e, _ := handOffPlan(t, false)
		a, err := approval.Describe(e.dir, []string{"14"}, "build", approvalCommands(), e.approvalTargets)
		if err != nil {
			t.Fatal(err)
		}
		e.approved = &a
		ran := recordCommands(t, e)
		var stderr bytes.Buffer
		if e.runSteps([]step{{issue: 14, args: []string{"plan", "14"}}}, false, false, io.Discard, &stderr) != 1 || len(*ran) != 0 || !strings.Contains(stderr.String(), "changed after the maintainer approved it") {
			t.Fatalf("ran %v, stderr %s", *ran, stderr.String())
		}
	})
	t.Run("drafts", func(t *testing.T) {
		e, f, root := submitRepo(t)
		writePRDraft(t, root, 12, "feat: add a\n\nAdds a.\n")
		a, err := approval.Describe(root, []string{"submit", "12"}, "build", approvalCommands(), e.approvalTargets)
		if err != nil {
			t.Fatal(err)
		}
		e.approved = &a
		writePRDraft(t, root, 12, "feat: add b\n\nAdds b.\n")
		if err := e.submit(root, 12, io.Discard, io.Discard); err == nil || len(f.calls) != 0 || remoteHead(t, root, "feat/x") != "" {
			t.Fatalf("published changed PR: %v %v", err, f.calls)
		}
		draft := filepath.Join(root, draftFile(12))
		writeFile(t, draft, "first")
		writeFile(t, filepath.Join(root, approvalFile(12)), blobHashBytes([]byte("first")))
		a, err = approval.Describe(root, []string{"build", "12"}, "build", approvalCommands(), e.approvalTargets)
		if err != nil {
			t.Fatal(err)
		}
		e.approved = &a
		writeFile(t, draft, "changed")
		if err := e.saveApproved(root, 12, io.Discard); err == nil {
			t.Fatal("accepted a changed plan")
		}
		if _, err := os.Stat(filepath.Join(root, planFile(12))); !os.IsNotExist(err) {
			t.Fatalf("saved plan: %v", err)
		}
	})
}

func TestChangedDraftAndSessionMode(t *testing.T) {
	t.Setenv(modeEnv, "draft")
	dir := t.TempDir()
	e := testEnv(t, dir)
	calls := fakeGh(t, e, nil, nil)
	writeFile(t, filepath.Join(dir, "body.md"), "first")
	a, err := approval.Describe(dir, []string{"issue", "--repo", "o/r", "--title", "T", "--body-file", "body.md"}, "draft", approvalCommands(), nil)
	if err != nil || !approval.Matches(a, approvalCommands(), dir, a.Args, "draft", nil) {
		t.Fatalf("unchanged: %+v, %v", a, err)
	}
	req := issueflags.Request{Repo: "o/r", Title: "T", BodyFile: "body.md"}
	e.liveSession, e.liveMode = true, "build"
	var stderr bytes.Buffer
	if code := e.runIssue(req, io.Discard, &stderr); code != 1 || !strings.Contains(stderr.String(), "bot-sessions draft") || len(*calls) != 0 {
		t.Fatalf("forged mode: %s %v", stderr.String(), *calls)
	}
	e.liveMode, e.approved = "draft", &a
	writeFile(t, filepath.Join(dir, "body.md"), "second")
	stderr.Reset()
	if approval.Matches(*e.approved, approvalCommands(), dir, e.approved.Args, "draft", nil) || e.runIssue(req, io.Discard, &stderr) != 1 || !strings.Contains(stderr.String(), "changed after the maintainer approved it") || len(*calls) != 0 {
		t.Fatalf("changed draft: %s %v", stderr.String(), *calls)
	}
	writeFile(t, filepath.Join(dir, "body.md"), "first")
	e.gh.Command = func(_ context.Context, _ string, args ...string) *exec.Cmd {
		if !strings.Contains(strings.Join(args, " "), "--body-file -") {
			t.Fatalf("reopened a file: %v", args)
		}
		writeFile(t, filepath.Join(dir, "body.md"), "changed before gh")
		return helperCommand("issue-stdin", "first")
	}
	stderr.Reset()
	if code := e.runIssue(req, io.Discard, &stderr); code != 0 {
		t.Fatalf("approved body: %s", stderr.String())
	}
}

// writeAuto writes names, one per line, to the auto file at path.
func writeAuto(t *testing.T, path string, names ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	text := ""
	for _, n := range names {
		text += n + "\n"
	}
	writeFile(t, path, text)
}

func TestApprovalTargetsAuto(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	user := filepath.Join(t.TempDir(), "auto")
	e.userAutoFile = func() (string, error) { return user, nil }
	auto := func(args ...string) bool {
		t.Helper()
		targets, err := e.approvalTargets(e.dir, args)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return targets.Auto
	}
	if auto("plan", "7") {
		t.Error("plan 7 without any file runs automatically")
	}
	writeAuto(t, user, "plan")
	if !auto("plan", "7") {
		t.Error("plan 7 with the user level: asks, want automatic")
	}
	if auto("plan", "7", "--auto", "plan") || auto("plan", "7", "--auto=plan") {
		t.Error("plan 7 --auto plan runs automatically, want it to ask")
	}
	writeAuto(t, filepath.Join(e.dir, ".bot-sessions", "auto"), "review")
	if auto("plan", "7") || !auto("review", "7") {
		t.Error("the repo level didn't replace the user level")
	}
	writeAuto(t, filepath.Join(e.dir, filepath.FromSlash(autoFile(7))), "plan")
	if !auto("plan", "7") || auto("review", "7") || !auto("review", "8") {
		t.Error("the issue level didn't replace the repo level for issue 7 only")
	}
	if auto("plan", "7", "8") {
		t.Error("plan 7 8 runs automatically, but issue 8 asks before plan")
	}
	targets, err := e.approvalTargets(e.dir, []string{"plan", "7"})
	if err != nil || targets.AutoProblem != "" {
		t.Errorf("plan 7 with a valid file: AutoProblem = %q, %v, want empty", targets.AutoProblem, err)
	}
	issueFile := filepath.Join(e.dir, filepath.FromSlash(autoFile(7)))
	writeAuto(t, issueFile, "plan", "nope")
	if auto("plan", "7") {
		t.Error("plan 7 runs automatically with an error in its auto file")
	}
	targets, err = e.approvalTargets(e.dir, []string{"plan", "7"})
	want := issueFile + ` line 2: "nope" isn't a command that approval asks about`
	if err != nil || !strings.HasPrefix(targets.AutoProblem, want) {
		t.Errorf("plan 7 with nope on line 2: AutoProblem = %q, %v, want a prefix %q", targets.AutoProblem, err, want)
	}
}

func TestApprovalTargetsAutoRestart(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	e.userAutoFile = func() (string, error) { return filepath.Join(t.TempDir(), "auto"), nil }
	addRecord(t, e, session.Session{Issue: 7, Mode: "review", Worktree: worktreeOf(t, e, 7)})
	repo := filepath.Join(e.dir, ".bot-sessions", "auto")
	for _, tt := range []struct {
		names []string
		args  []string
		want  bool
	}{
		{[]string{"plan"}, []string{"restart", "7", "--mode", "plan"}, true},
		{[]string{"plan"}, []string{"restart", "7", "--mode", "build"}, false},
		{[]string{"plan"}, []string{"restart", "7"}, false},
		{[]string{"review"}, []string{"restart", "7"}, true},
		{[]string{"restart"}, []string{"restart", "7", "--mode", "build"}, true},
		{nil, []string{"restart", "7", "--mode", "plan"}, false},
		{[]string{"plan"}, []string{"restart", "7", "--mode", "plan", "--auto", "plan"}, false},
	} {
		writeAuto(t, repo, tt.names...)
		targets, err := e.approvalTargets(e.dir, tt.args)
		if err != nil || targets.Auto != tt.want {
			t.Errorf("%q with %q: Auto = %v, %v, want %v", tt.args, tt.names, targets.Auto, err, tt.want)
		}
	}
	writeAuto(t, repo, "plan")
	writeAuto(t, filepath.Join(e.dir, filepath.FromSlash(autoFile(7))), "build")
	if targets, err := e.approvalTargets(e.dir, []string{"restart", "7", "--mode", "build"}); err != nil || !targets.Auto {
		t.Errorf("restart 7 --mode build with plans/7.auto listing build: Auto = %v, %v, want true", targets.Auto, err)
	}
}

func TestApprovalTargetsAutoReplan(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	e.userAutoFile = func() (string, error) { return filepath.Join(t.TempDir(), "auto"), nil }
	addRecord(t, e, session.Session{Issue: 7, Mode: "build", Worktree: worktreeOf(t, e, 7)})
	file := filepath.Join(e.dir, filepath.FromSlash(autoFile(7)))
	for _, tt := range []struct {
		names []string
		want  bool
	}{
		{[]string{"replan"}, true},
		{[]string{"restart", "plan"}, false},
		{nil, false},
	} {
		writeAuto(t, file, tt.names...)
		targets, err := e.approvalTargets(e.dir, []string{"replan", "7", "--reason", "x"})
		if err != nil || targets.Auto != tt.want {
			t.Errorf("replan with %q: Auto = %v, %v, want %v", tt.names, targets.Auto, err, tt.want)
		}
	}
}

func TestApprovalTargetsSkipCheckAsks(t *testing.T) {
	t.Parallel()
	e, _ := setMerge(t, map[int]gh.MergeTarget{7: {OpenPRs: []int{9}}})
	writeAuto(t, filepath.Join(e.dir, ".bot-sessions", "auto"), "merge")
	for _, tt := range []struct {
		args []string
		want bool
	}{
		{[]string{"merge", "7"}, true},
		{[]string{"merge", "7", "--skip-check", "x"}, false},
		{[]string{"merge", "7", "--skip-check=x"}, false},
	} {
		targets, err := e.approvalTargets(e.dir, tt.args)
		if err != nil || targets.Auto != tt.want {
			t.Errorf("%q: Auto = %v, %v, want %v", tt.args, targets.Auto, err, tt.want)
		}
	}
}

func TestApprovalTargetsAutoNextStep(t *testing.T) {
	t.Parallel()
	e, _ := handOffPlan(t, false)
	repo := filepath.Join(e.dir, ".bot-sessions", "auto")
	for _, tt := range []struct {
		names []string
		want  bool
	}{
		{[]string{"end"}, true},
		{[]string{"plan"}, false},
	} {
		writeAuto(t, repo, tt.names...)
		a, err := approval.Describe(e.dir, []string{"14"}, "build", approvalCommands(), e.approvalTargets)
		if err != nil || len(a.Targets.Steps) != 1 || a.Targets.Auto != tt.want {
			t.Errorf("bot-sessions 14 with %q: %+v, %v, want Auto %v", tt.names, a, err, tt.want)
		}
	}
}

func TestAutomaticNextStepKeepsTheLastAgent(t *testing.T) {
	t.Parallel()
	e, _, _, tabs := buildPlans(t, []int{14}, []int{14})
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14)})
	if _, err := e.updateRecord(worktreeOf(t, e, 14), func(r *session.Session) {
		r.Agent, r.Started = "codex", time.Now().Add(-time.Hour)
	}); err != nil {
		t.Fatal(err)
	}
	writeAuto(t, filepath.Join(e.dir, ".bot-sessions", "auto"), "build")
	a, err := approval.Describe(e.dir, []string{"14"}, "build", approvalCommands(), e.approvalTargets)
	if err != nil || !a.Targets.Auto || len(a.Targets.Steps) != 1 || !strings.Contains(a.Targets.Steps[0].Prompt, "--agent codex") {
		t.Fatalf("bot-sessions 14: %+v, %v, want an automatic build step with codex", a, err)
	}
	e.approved, e.autoRun = &a, true
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"14"}, &stdout, &stderr); code != 0 || len(*tabs) != 1 || !slices.Contains((*tabs)[0], "codex") {
		t.Fatalf("exit code = %d, tabs %q, stderr:\n%s", code, *tabs, stderr.String())
	}
}

func TestApprovalShowsRenderedDraft(t *testing.T) {
	t.Parallel()
	dir := approveRepo(t, 14)
	e := testEnv(t, dir)
	writeRendered(t, dir, 14, draftFile(14), "Plan")
	targets, err := e.approvalTargets(dir, []string{"approve", "14"})
	if err != nil {
		t.Fatal(err)
	}
	assertGolden(t, "approval-rendered-draft", targets.Details)
	writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan, edited\n")
	targets, err = e.approvalTargets(dir, []string{"build", "14"})
	if err != nil {
		t.Fatal(err)
	}
	assertGolden(t, "approval-edited-draft", targets.Details)
}

func TestApprovalPlanDrafts(t *testing.T) {
	t.Parallel()
	e, wt := handOffPlan(t, false)
	if _, err := e.updateRecord(wt, func(r *session.Session) {
		r.TakeNext()
		r.RecordNext([]string{"build", "14"})
	}); err != nil {
		t.Fatal(err)
	}
	drafts := func(args ...string) []chatcheck.Draft {
		t.Helper()
		targets, err := e.approvalTargets(e.dir, args)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return targets.Drafts
	}
	commands := map[string][]string{"bot-sessions build": {"build", "14"}, "bot-sessions approve": {"approve", "14"}, "bot-sessions 14": {"14"}}
	for _, args := range commands {
		if got := drafts(args...); len(got) != 0 {
			t.Errorf("%v without a draft: %+v, want none", args, got)
		}
	}
	root, err := e.startRoot()
	if err != nil {
		t.Fatal(err)
	}
	want := []chatcheck.Plan{{Path: filepath.Join(root, "plans", "14.draft.md"), Text: writeRendered(t, e.dir, 14, draftFile(14), "Plan")}}
	for name, args := range commands {
		action := name
		if action == "bot-sessions 14" {
			action = "bot-sessions build"
		}
		if got := drafts(args...); len(got) != 1 || got[0].Action != action || !reflect.DeepEqual(got[0].Plans, want) {
			t.Errorf("%v: %+v, want %s with %+v", args, got, action, want)
		}
	}
	writeAuto(t, filepath.Join(e.dir, filepath.FromSlash(autoFile(14))), "build")
	for _, args := range [][]string{{"build", "14"}, {"14"}} {
		if got := drafts(args...); len(got) != 1 || got[0].Action != "bot-sessions build" || !reflect.DeepEqual(got[0].Plans, want) {
			t.Errorf("%v with build in the auto file: %+v, want bot-sessions build with %+v", args, got, want)
		}
	}
}
