package approvalserver

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/codex"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMain(m *testing.M) {
	chatcheck.Wait = 0
	os.Exit(m.Run())
}

// testCommands lets status run without a prompt, and asks before the rest.
var testCommands = approval.Commands{"status": {NoApproval: true}, "merge": {}, "plan": {HandOff: true}, "issue": {}, "submit": {}}

// fixture is a server whose broker and program the test records.
type fixture struct {
	server *Server
	// grants holds each grant with actions, and drops the reference of
	// each grant that the server drops.
	grants []broker.Grant
	drops  []string
	// ran holds each command that the server ran.
	ran [][]string
	// reply answers each form: accept, decline or forged.
	reply string
	forms []string
}

func newFixture(t *testing.T, mode string) *fixture {
	t.Helper()
	f := &fixture{reply: "accept"}
	f.server = &Server{
		Mode:     mode,
		Commands: testCommands,
		Ask:      Elicit,
		ReadTurn: codex.Codex{}.ReadTurn,
		Authorize: func(g broker.Grant) (string, error) {
			if len(g.Actions) == 0 {
				f.drops = append(f.drops, g.Ref)
				return "", nil
			}
			f.grants = append(f.grants, g)
			return "ref", nil
		},
		Run: func(_ context.Context, dir string, args []string) (int, string, error) {
			f.ran = append(f.ran, append([]string{dir}, args...))
			return 3, "printed\n", nil
		},
	}
	return f
}

// connect connects a client that answers forms as f.reply says.
func (f *fixture) connect(t *testing.T) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "1"}, &mcp.ClientOptions{ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		f.forms = append(f.forms, req.Params.Message)
		_, tail, _ := strings.Cut(req.Params.Message, "Type ")
		confirmation, _, _ := strings.Cut(tail, " to run")
		switch f.reply {
		case "decline":
			return &mcp.ElicitResult{Action: "decline"}, nil
		case "forged":
			confirmation = "approve another call"
		case "fail":
			return nil, errors.New("disconnected")
		}
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": confirmation}}, nil
	}})
	a, b := mcp.NewInMemoryTransports()
	ss, err := f.server.MCP().Connect(t.Context(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := client.Connect(t.Context(), b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// call calls tool with args and returns its text and whether it failed.
func call(t *testing.T, cs *mcp.ClientSession, tool string, args any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "body.md"), []byte("Body text.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRunTool(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		reply  string
		ran    int
		failed bool
		want   string
	}{
		{"accept", 1, true, "bot-sessions merge 4 exited with code 3.\n\nprinted\n"},
		{"decline", 0, true, "The maintainer didn't confirm this command"},
		{"forged", 0, true, "The maintainer didn't confirm this command"},
		{"fail", 0, true, "The maintainer didn't confirm this command"},
	} {
		t.Run(tt.reply, func(t *testing.T) {
			dir := repo(t)
			f := newFixture(t, "build")
			f.reply = tt.reply
			got, failed := call(t, f.connect(t), RunTool, approval.Call{Dir: dir, Command: "bot-sessions merge 4"})
			if !strings.HasPrefix(got, tt.want) || failed != tt.failed || len(f.ran) != tt.ran || len(f.forms) != 1 {
				t.Fatalf("%q, failed %v, ran %v, %d forms", got, failed, f.ran, len(f.forms))
			}
			if form := f.forms[0]; !strings.HasPrefix(form, "Directory: "+dir+"\nCommand: bot-sessions merge 4\n\nAction: bot-sessions merge\n") {
				t.Errorf("form = %q", form)
			}
			if tt.ran == 0 {
				if len(f.grants) != 0 {
					t.Errorf("grants = %+v, want none", f.grants)
				}
				return
			}
			if !slices.Equal(f.ran[0], []string{dir, "merge", "4"}) || len(f.grants) != 1 || !slices.Equal(f.grants[0].Actions[0].Args, []string{"merge", "4"}) || !slices.Equal(f.drops, []string{"ref"}) {
				t.Errorf("ran %v, grants %+v, drops %v; want one grant for merge 4, dropped after the command", f.ran, f.grants, f.drops)
			}
		})
	}
}

func TestRunToolDashC(t *testing.T) {
	t.Parallel()
	dir, other := repo(t), t.TempDir()
	f := newFixture(t, "build")
	call(t, f.connect(t), RunTool, approval.Call{Dir: dir, Command: "bot-sessions -C '" + other + "' merge 4"})
	if len(f.ran) != 1 || !slices.Equal(f.ran[0], []string{filepath.Clean(other), "merge", "4"}) {
		t.Errorf("ran %v, want merge 4 in %s", f.ran, other)
	}
}

func TestRunToolRefuses(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	for _, tt := range []struct {
		name, mode string
		in         any
		want       string
	}{
		{"unprotected", "build", approval.Call{Dir: dir, Command: "bot-sessions status"}, "runs without approval"},
		{"relative folder", "build", approval.Call{Dir: "x", Command: "bot-sessions merge 4"}, "the run tool needs dir"},
		{"no arguments", "build", approval.Call{Dir: dir}, "the run tool needs dir"},
		{"issue outside a draft session", "", approval.Call{Dir: dir, Command: "bot-sessions issue --repo o/r -t T -F body.md"}, session.DenyIssueCreate("")},
		{"unreadable body", "draft", approval.Call{Dir: dir, Command: "bot-sessions issue --repo o/r -t T -F missing.md"}, chatcheck.DenyUnknown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, tt.mode)
			got, failed := call(t, f.connect(t), RunTool, tt.in)
			if !failed || !strings.Contains(got, tt.want) || len(f.forms) != 0 || len(f.ran) != 0 {
				t.Errorf("%q, failed %v, %d forms, ran %v; want %q without a form", got, failed, len(f.forms), f.ran, tt.want)
			}
		})
	}
	t.Run("without a broker", func(t *testing.T) {
		f := newFixture(t, "build")
		f.server.Authorize = nil
		if got, failed := call(t, f.connect(t), RunTool, approval.Call{Dir: dir, Command: "bot-sessions merge 4"}); !failed || got != NoBroker || len(f.forms) != 0 {
			t.Errorf("%q, failed %v, %d forms; want the no-broker error without a form", got, failed, len(f.forms))
		}
	})
}

func TestRunToolAuto(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	for _, auto := range []bool{true, false} {
		f := newFixture(t, "build")
		f.reply = "decline"
		f.server.Resolve = func(string, []string) (approval.Targets, error) { return approval.Targets{Auto: auto}, nil }
		call(t, f.connect(t), RunTool, approval.Call{Dir: dir, Command: "bot-sessions merge 4"})
		if forms, ran := len(f.forms), len(f.ran); auto && (forms != 0 || ran != 1) || !auto && (forms != 1 || ran != 0) {
			t.Errorf("auto %v: %d forms, ran %v", auto, forms, f.ran)
		}
	}
}

func TestCheckTool(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	item := func(typ, text string) string {
		data, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "turn_id": "t", "item": map[string]any{"type": typ, "content": []map[string]string{{"type": "Text", "text": text}}}}})
		return string(data) + "\n"
	}
	rollout := func(lines ...string) string {
		path := filepath.Join(t.TempDir(), "rollout.jsonl")
		if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	shown := rollout(item("UserMessage", "file it"), item("AgentMessage", "Title: Fix it\n\n```\nBody text.\n```"))
	unshown := rollout(item("UserMessage", "file it"), item("AgentMessage", "Filing."))
	issue := approval.Call{Dir: dir, Command: "bot-sessions issue --repo o/r --title 'Fix it' --body-file body.md"}
	check := func(t *testing.T, f *fixture, cs *mcp.ClientSession, in approval.Call, transcript string, asText bool) (decision, reason string) {
		t.Helper()
		var input any = in
		if asText {
			data, _ := json.Marshal(in)
			input = string(data)
		}
		got, failed := call(t, cs, "check", map[string]any{"input": input, "transcript": transcript})
		if failed {
			t.Fatalf("check failed: %s", got)
		}
		var out struct {
			HookSpecificOutput struct{ PermissionDecision, PermissionDecisionReason string }
		}
		_ = json.Unmarshal([]byte(got), &out)
		return out.HookSpecificOutput.PermissionDecision, out.HookSpecificOutput.PermissionDecisionReason
	}
	for _, asText := range []bool{false, true} {
		f := newFixture(t, "draft")
		cs := f.connect(t)
		if d, reason := check(t, f, cs, issue, unshown, asText); d != "deny" || !strings.HasPrefix(reason, chatcheck.DenyUnshown) {
			t.Errorf("unshown draft: %s %q, want the unshown denial", d, reason)
		}
		if d, reason := check(t, f, cs, issue, shown, asText); d != "" {
			t.Errorf("shown draft: %s %q, want no decision", d, reason)
		}
	}
	t.Run("warning", func(t *testing.T) {
		f := newFixture(t, "draft")
		cs := f.connect(t)
		in := approval.Call{Dir: dir, Command: "bot-sessions issue --repo o/r -t T -F body.md"}
		if d, _ := check(t, f, cs, in, "", false); d != "" {
			t.Fatalf("unreadable chat: %s, want no decision", d)
		}
		call(t, cs, RunTool, in)
		if len(f.forms) != 1 || !strings.Contains(f.forms[0], "\n\n"+chatcheck.NoChatWarning+"\n\nAction: bot-sessions issue\n") {
			t.Errorf("forms = %q, want the warning before the prompt", f.forms)
		}
		call(t, cs, RunTool, in)
		if len(f.forms) != 2 || strings.Contains(f.forms[1], chatcheck.NoChatWarning) {
			t.Errorf("second form = %q, want it without the used warning", f.forms)
		}
	})
	t.Run("automatic submit", func(t *testing.T) {
		root := t.TempDir()
		for _, args := range [][]string{
			{"init", "-q", "-b", "main"},
			{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
			{"remote", "add", "origin", "https://github.com/o/r.git"},
			{"worktree", "add", "-q", "-b", "feat/x", session.IssueDir(root, 3)},
		} {
			if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		top, err := exec.Command("git", "-C", root, "rev-parse", "--show-toplevel").Output()
		if err != nil {
			t.Fatal(err)
		}
		root = filepath.FromSlash(strings.TrimSpace(string(top)))
		if err := os.MkdirAll(filepath.Join(root, "plans"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "plans", "3.pr.md"), []byte("feat: add x\n\nAdds x.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		f := newFixture(t, "build")
		f.server.Resolve = func(string, []string) (approval.Targets, error) { return approval.Targets{Auto: true}, nil }
		cs := f.connect(t)
		submit := approval.Call{Dir: root, Args: []string{"submit", "3"}}
		if d, reason := check(t, f, cs, submit, unshown, false); d != "deny" || !strings.HasPrefix(reason, chatcheck.DenyUnshown) {
			t.Errorf("unshown draft: %s %q, want the unshown denial", d, reason)
		}
		shownPR := rollout(item("UserMessage", "submit"), item("AgentMessage", "Title: feat: add x\n\n```\nAdds x.\n```"))
		if d, reason := check(t, f, cs, submit, shownPR, false); d != "" {
			t.Errorf("shown draft: %s %q, want no decision", d, reason)
		}
		show := approval.Call{Dir: root, Command: "bot-sessions show submit 3"}
		got, failed := call(t, cs, "check", map[string]any{"input": show, "transcript": unshown})
		var out struct{ SystemMessage string }
		if err := json.Unmarshal([]byte(got), &out); err != nil || failed || !strings.Contains(out.SystemMessage, "Title: feat: add x\n\n```\nAdds x.\n```\n") {
			t.Errorf("show: check = %s, want the draft as its systemMessage", got)
		}
	})
	t.Run("denied command", func(t *testing.T) {
		f := newFixture(t, "build")
		if d, reason := check(t, f, f.connect(t), issue, shown, false); d != "deny" || reason != session.DenyIssueCreate("build") {
			t.Errorf("issue in a build session: %s %q", d, reason)
		}
	})
}

func TestRulesTool(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f := newFixture(t, "draft")
	f.server.Rules = func(cwd, call string) (string, error) {
		if cwd != dir {
			t.Errorf("rules(%q, %q)", cwd, call)
		}
		switch call {
		case "rules shared-rules":
			return "# Shared rules", nil
		case "rules tests":
			return "## Tests", nil
		}
		return "", errors.New("unknown rule call")
	}
	cs := f.connect(t)
	both := []string{"rules shared-rules", "rules tests"}
	launch := codex.RuleHash("# Shared rules\n\n## Tests")
	for _, tt := range []struct {
		cwd     string
		calls   []string
		hash    string
		want    string
		isError bool
	}{
		{dir, both, launch, `{"hookSpecificOutput":{"additionalContext":"# Shared rules\n\n## Tests","hookEventName":"SessionStart"}}`, false},
		{dir, both[:1], codex.RuleHash("# Shared rules"), `{"hookSpecificOutput":{"additionalContext":"# Shared rules","hookEventName":"SessionStart"}}`, false},
		{dir, both, codex.RuleHash("# Shared rules\n\n## Older tests"), "session rules changed during startup, restart the session", true},
		{dir, []string{"rules shared-rules", "rules other"}, launch, "unknown rule call", true},
		{dir, nil, codex.RuleHash(""), "the rules hook lacks its rule calls", true},
		{"relative", both, launch, "the rules hook lacks the session's absolute directory", true},
	} {
		got, isError := call(t, cs, "rules", map[string]any{"cwd": tt.cwd, "calls": tt.calls, "hash": tt.hash})
		if got != tt.want || isError != tt.isError {
			t.Errorf("calls %q, hash %q, cwd %q: %s, error %v", tt.calls, tt.hash, tt.cwd, got, isError)
		}
	}
}

func TestRunDescription(t *testing.T) {
	t.Parallel()
	got := RunDescription(approval.Commands{"": {HandOff: true}, "merge": {}, "status": {NoApproval: true}, "review-gate": {NoApproval: true}})
	if want := "never from a shell: bot-sessions N, merge, review-gate --skip, draft in a setup session. "; !strings.Contains(got, want) {
		t.Errorf("description = %q, want it to contain %q", got, want)
	}
}

func TestApprovedHash(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	f := newFixture(t, "build")
	f.server.Ask = Approved
	cs := f.connect(t)
	in := approval.Call{Dir: dir, Command: "bot-sessions merge 4"}
	a, err := approval.DescribeCall(in, "build", testCommands, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, given := range []string{"", "forged"} {
		in.Approval = given
		if got, failed := call(t, cs, RunTool, in); !failed || !strings.Contains(got, "fresh approval") || len(f.ran) != 0 {
			t.Errorf("approval %q: %q, ran %v; want a refusal", given, got, f.ran)
		}
	}
	in.Approval = approval.Hash(a)
	if got, _ := call(t, cs, RunTool, in); len(f.ran) != 1 || len(f.forms) != 0 {
		t.Errorf("matching approval: %q, ran %v, %d forms; want the command once without a form", got, f.ran, len(f.forms))
	}
}

func TestRunSchema(t *testing.T) {
	t.Parallel()
	res, err := newFixture(t, "build").connect(t).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(res.Tools, func(tool *mcp.Tool) bool { return tool.Name == RunTool })
	if i < 0 {
		t.Fatalf("tools = %v, want %s", res.Tools, RunTool)
	}
	data, _ := json.Marshal(res.Tools[i].InputSchema)
	var schema struct {
		Properties map[string]struct{ Type string }
		Required   []string
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	types := map[string]string{}
	for name, p := range schema.Properties {
		types[name] = p.Type
	}
	if want := map[string]string{"dir": "string", "command": "string", "approval": "string"}; !maps.Equal(types, want) || !slices.Equal(schema.Required, []string{"dir", "command"}) {
		t.Errorf("schema = %s, want properties %v and required dir and command", data, want)
	}
}
