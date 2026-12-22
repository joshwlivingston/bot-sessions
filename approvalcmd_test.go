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

func TestApprovalDeclarations(t *testing.T) {
	t.Parallel()
	want := approval.Commands{
		"approval":      {NoApproval: true},
		"completion":    {NoApproval: true},
		"doctor":        {NoApproval: true},
		"draft":         {NoApproval: true},
		"help":          {NoApproval: true},
		"interrupt":     {NoApproval: true},
		"opt-in":        {NoApproval: true},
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
	d := approval.Evaluate("bot-sessions newcmd 5", "", dir, "build", "", commands, nil)
	if d.Denial != "" || len(d.Actions) != 1 || !strings.Contains(d.Request, "Action: bot-sessions newcmd\n") {
		t.Errorf("newcmd: %+v, want an ask for bot-sessions newcmd", d)
	}
	if !commands["newcmd"].Protected("newcmd", []string{"newcmd", "5"}, "build", false) {
		t.Error("newcmd is unprotected")
	}
	if d := approval.Evaluate("bot-sessions status", "", dir, "build", "", commands, nil); d.Request != "" || d.Denial != "" || len(d.Actions) != 0 {
		t.Errorf("status: %+v, want no prompt", d)
	}
}

func TestApprovalQueue(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	d := approval.Evaluate("bot-sessions queue 5", "", e.dir, "build", "", approvalCommands(), e.approvalTargets)
	if d.Denial != "" || len(d.Actions) != 1 || !strings.Contains(d.Request, "Action: bot-sessions queue\n") {
		t.Fatalf("queue: %+v, want an ask without a denial", d)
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

func TestApprovalHandOffLine(t *testing.T) {
	t.Parallel()
	const line = "Session: when this session's step is done"
	dir := t.TempDir()
	if d := approval.Evaluate("bot-sessions build 5", "", dir, "build", "", approvalCommands(), nil); !strings.Contains(d.Request, line) {
		t.Errorf("build: %q, want the hand-off line", d.Request)
	}
	if d := approval.Evaluate("bot-sessions merge 5", "", dir, "build", "", approvalCommands(), nil); d.Request == "" || strings.Contains(d.Request, line) {
		t.Errorf("merge: %q, want an ask without the hand-off line", d.Request)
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
	got := approval.Evaluate("bot-sessions 14", "", e.dir, "build", "", approvalCommands(), e.approvalTargets)
	if got.Denial != "" || !strings.Contains(got.Request, "bot-sessions 14") || len(recordedNext(t, e)) == 0 {
		t.Fatalf("hand-off changed or missing: %+v", got)
	}
}

func TestApprovalFlagBeforeSubcommand(t *testing.T) {
	t.Parallel()
	e, _ := handOffPlan(t, false)
	for _, command := range []string{"bot-sessions --agent codex queue 14", "bot-sessions --agent codex plan 14"} {
		if d := approval.Evaluate(command, "", e.dir, "build", "", approvalCommands(), e.approvalTargets); len(d.Actions) != 0 || strings.Contains(d.Request, "next workflow step") {
			t.Errorf("%s: %+v, want no bot-sessions N action", command, d)
		}
	}
	d := approval.Evaluate("bot-sessions --agent claude 14", "", e.dir, "build", "", approvalCommands(), e.approvalTargets)
	if d.Denial != "" || len(d.Actions) != 1 || !slices.Equal(d.Actions[0].Args, []string{"--agent", "claude", "14"}) {
		t.Fatalf("bot-sessions --agent claude 14: %+v", d)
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
	d := approval.Evaluate("bot-sessions 14 16", "", e.dir, "build", "", approvalCommands(), e.approvalTargets)
	if d.Denial != "" || strings.Count(d.Request, "bot-sessions end 14") != 1 || !strings.Contains(d.Request, "bot-sessions 16 14") {
		t.Fatalf("hand-offs: %+v", d)
	}
}

func TestApprovalLookupFailure(t *testing.T) {
	t.Parallel()
	e, _ := handOffPlan(t, false)
	e.fetchNumbers = func(*env, string, string, []int) (map[int][]int, error) { return nil, errors.New("offline") }
	got := approval.Evaluate("bot-sessions end 14 15", "", e.dir, "build", "", approvalCommands(), e.approvalTargets)
	if got.Denial != "" || !strings.Contains(got.Request, "offline") || !strings.Contains(got.Request, "Issues: #14") {
		t.Fatalf("recorded issue: %+v", got)
	}
	got = approval.Evaluate("bot-sessions plan 15", "", e.dir, "build", "", approvalCommands(), e.approvalTargets)
	if !strings.Contains(got.Denial, "offline") || got.Request != "" {
		t.Fatalf("unresolved selection: %+v", got)
	}
}

func TestApprovalChangedTargets(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	issue := 3
	e.fetchNumbers = func(*env, string, string, []int) (map[int][]int, error) {
		return map[int][]int{7: {issue}}, nil
	}
	d := approval.Evaluate("bot-sessions plan 7", "", e.dir, "build", "", approvalCommands(), e.approvalTargets)
	if len(d.Actions) != 1 {
		t.Fatal(d)
	}
	a := d.Actions[0]
	if !approval.Matches(a, "", approvalCommands(), e.dir, a.Args, "build", e.approvalTargets) {
		t.Fatal("unchanged pull request was rejected")
	}
	issue = 4
	if approval.Matches(a, "", approvalCommands(), e.dir, a.Args, "build", e.approvalTargets) {
		t.Fatal("a different issue was accepted")
	}
}

func TestChangedApprovalEffects(t *testing.T) {
	t.Parallel()
	t.Run("prune", func(t *testing.T) {
		e := testEnv(t, newStartRepo(t))
		setSessionsDir(t, e)
		d := approval.Evaluate("bot-sessions prune", "", e.dir, "build", "", approvalCommands(), e.approvalTargets)
		if len(d.Actions) != 1 {
			t.Fatal(d)
		}
		e.approved = &d.Actions[0]
		if err := e.prune(io.Discard); err != nil {
			t.Fatal(err)
		}
		addRecord(t, e, session.Session{Worktree: t.TempDir()})
		if err := e.prune(io.Discard); err == nil || !strings.Contains(err.Error(), "fresh maintainer approval") {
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
		d := approval.Evaluate("bot-sessions prune", "", e.dir, "build", "", approvalCommands(), e.approvalTargets)
		if len(d.Actions) != 1 {
			t.Fatal(d)
		}
		e.approved = &d.Actions[0]
		gone := deletedWorktree(t, e, dir)
		if err := e.prune(io.Discard); err == nil || !strings.Contains(err.Error(), "fresh maintainer approval") {
			t.Fatalf("changed entries: %v", err)
		}
		if entries, err := e.git.PrunableWorktrees(dir); err != nil || len(entries) != 1 || !e.samePath(filepath.FromSlash(entries[0]), gone) {
			t.Fatalf("git's entries = %q, %v, want %s kept", entries, err, gone)
		}
		d = approval.Evaluate("bot-sessions prune", "", e.dir, "build", "", approvalCommands(), e.approvalTargets)
		if len(d.Actions) != 1 {
			t.Fatal(d)
		}
		e.approved = &d.Actions[0]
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
		d := approval.Evaluate("bot-sessions merge 3", "", e.dir, "build", "", approvalCommands(), e.approvalTargets)
		if len(d.Actions) != 1 {
			t.Fatal(d)
		}
		e.approved = &d.Actions[0]
		targets[3] = gh.MergeTarget{OpenPRs: []int{6}}
		var stderr bytes.Buffer
		if e.merge([]int{3}, nil, io.Discard, &stderr) != 1 || len(*merged) != 0 || !strings.Contains(stderr.String(), "fresh maintainer approval") {
			t.Fatalf("merged %v, stderr %s", *merged, stderr.String())
		}
	})
	t.Run("bot-sessions N", func(t *testing.T) {
		e, _ := handOffPlan(t, false)
		d := approval.Evaluate("bot-sessions 14", "", e.dir, "build", "", approvalCommands(), e.approvalTargets)
		if len(d.Actions) != 1 {
			t.Fatal(d)
		}
		e.approved = &d.Actions[0]
		ran := recordCommands(t, e)
		var stderr bytes.Buffer
		if e.runSteps([]step{{issue: 14, args: []string{"plan", "14"}}}, false, false, io.Discard, &stderr) != 1 || len(*ran) != 0 || !strings.Contains(stderr.String(), "fresh maintainer approval") {
			t.Fatalf("ran %v, stderr %s", *ran, stderr.String())
		}
	})
	t.Run("drafts", func(t *testing.T) {
		e, f, root := submitRepo(t)
		writePRDraft(t, root, 12, "feat: add a\n\nAdds a.\n")
		d := approval.Evaluate("bot-sessions submit 12", "", root, "build", "", approvalCommands(), e.approvalTargets)
		if len(d.Actions) != 1 {
			t.Fatal(d)
		}
		e.approved = &d.Actions[0]
		writePRDraft(t, root, 12, "feat: add b\n\nAdds b.\n")
		if err := e.submit(root, 12, io.Discard, io.Discard); err == nil || len(f.calls) != 0 || remoteHead(t, root, "feat/x") != "" {
			t.Fatalf("published changed PR: %v %v", err, f.calls)
		}
		draft := filepath.Join(root, draftFile(12))
		writeFile(t, draft, "first")
		writeFile(t, filepath.Join(root, approvalFile(12)), blobHashBytes([]byte("first")))
		d = approval.Evaluate("bot-sessions build 12", "", root, "build", "", approvalCommands(), e.approvalTargets)
		if len(d.Actions) != 1 {
			t.Fatal(d)
		}
		e.approved = &d.Actions[0]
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
	d := approval.Evaluate("bot-sessions issue --repo o/r --title T --body-file body.md", "", dir, "draft", "", approvalCommands(), nil)
	if len(d.Actions) != 1 || !approval.Matches(d.Actions[0], "", approvalCommands(), dir, d.Actions[0].Args, "draft", nil) {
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
	if approval.Matches(*e.approved, "", approvalCommands(), dir, e.approved.Args, "draft", nil) || e.runIssue(req, io.Discard, &stderr) != 1 || !strings.Contains(stderr.String(), "fresh maintainer approval") || len(*calls) != 0 {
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
	writeAuto(t, filepath.Join(e.dir, filepath.FromSlash(autoFile(7))), "plan", "nope")
	if auto("plan", "7") {
		t.Error("plan 7 runs automatically with an error in its auto file")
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
		d := approval.Evaluate("bot-sessions 14", "", e.dir, "build", "", approvalCommands(), e.approvalTargets)
		if d.Denial != "" || len(d.Actions) != 1 || len(d.Actions[0].Targets.Steps) != 1 || d.Auto != tt.want {
			t.Errorf("bot-sessions 14 with %q: %+v, want Auto %v", tt.names, d, tt.want)
		}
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
	if got := drafts("build", "14"); len(got) != 0 {
		t.Errorf("build 14 in the auto file: %+v, want none", got)
	}
	if got := drafts("14"); len(got) != 0 {
		t.Errorf("14 with build in the auto file: %+v, want none", got)
	}
}
