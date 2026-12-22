package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// testCommands lets status run without a prompt, and asks before plan,
// build and review. The hook skips a command that it lacks.
var testCommands = approval.Commands{"status": {NoApproval: true}, "plan": {HandOff: true}, "build": {HandOff: true}, "review": {HandOff: true}}

func TestCancelledApproval(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	call := broker.Call{Session: "s", Turn: "t", ID: "call", Event: "PreToolUse", Command: "bot-sessions plan 4", Cwd: t.TempDir(), Shell: "bash"}
	g := broker.Grant{Call: call, Actions: []approval.Action{{Dir: call.Cwd, Args: []string{"plan", "4"}}}}
	var events []string
	result, run := authorizeOnce(ctx, g, func(g broker.Grant) (string, error) {
		events = append(events, g.Call.Event)
		if g.Call.Event == "PreToolUse" {
			cancel()
			return "bot-sessions approval run ref", nil
		}
		return "", nil
	})
	if out := result.Content[0].(*mcp.TextContent).Text; !strings.Contains(out, "deny") || strings.Contains(out, "approval run") || run != "" || !slices.Equal(events, []string{"PreToolUse", "PostToolUse"}) {
		t.Fatalf("late approval: %s, grants %v, want a denial that withdraws the ticket", out, events)
	}
}

func TestRulesTool(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	server := approvalServer("draft", "bash", "", testCommands, nil, nil, func(cwd, call string) (string, error) {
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
	})
	a, b := mcp.NewInMemoryTransports()
	ss, err := server.Connect(t.Context(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ss.Close() }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "1"}, nil).Connect(t.Context(), b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	both := []string{"rules shared-rules", "rules tests"}
	launch := ruleHash("# Shared rules\n\n## Tests")
	for _, tt := range []struct {
		cwd     string
		calls   []string
		hash    string
		want    string
		isError bool
	}{
		{dir, both, launch, `{"hookSpecificOutput":{"additionalContext":"# Shared rules\n\n## Tests","hookEventName":"SessionStart"}}`, false},
		{dir, both[:1], ruleHash("# Shared rules"), `{"hookSpecificOutput":{"additionalContext":"# Shared rules","hookEventName":"SessionStart"}}`, false},
		{dir, both, ruleHash("# Shared rules\n\n## Older tests"), "session rules changed during startup, restart the session", true},
		{dir, []string{"rules shared-rules", "rules other"}, launch, "unknown rule call", true},
		{dir, nil, ruleHash(""), "the rules hook lacks its rule calls", true},
		{"relative", both, launch, "the rules hook lacks the session's absolute directory", true},
	} {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "rules", Arguments: map[string]any{"cwd": tt.cwd, "calls": tt.calls, "hash": tt.hash}})
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Content[0].(*mcp.TextContent).Text; got != tt.want || res.IsError != tt.isError {
			t.Errorf("calls %q, hash %q, cwd %q: %s, error %v", tt.calls, tt.hash, tt.cwd, got, res.IsError)
		}
	}
}

func TestApprovalForm(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const both = "bot-sessions plan 2 && bot-sessions review 3"
	for _, tt := range []struct {
		reply, command, want string
		forms, grants        int
	}{
		{"read", "bot-sessions status", "{}", 0, 0},
		{"PostToolUse", "", "{}", 0, 1},
		{"Stop", "", "{}", 0, 1},
		{"Interrupt", "", "{}", 0, 1},
		{"accept", both, "allow", 1, 1},
		{"cancel", both, "deny", 1, 0},
		{"decline", both, "deny", 1, 0},
		{"empty", both, "deny", 1, 0},
		{"forged", both, "deny", 1, 0},
		{"disconnect", both, "deny", 1, 0},
		{"timeout", both, "deny", 1, 0},
		{"unreadable", "bot-sessions issue --repo o/r --title T --body-file missing", "deny", 0, 0},
	} {
		t.Run(tt.reply, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			forms, grants := 0, 0
			server := approvalServer("draft", "bash", "", testCommands, nil, func(g broker.Grant) (string, error) {
				grants++
				if tt.command == "" {
					if g.Call.ID != "call" || g.Call.Event != tt.reply || len(g.Actions) != 0 {
						t.Errorf("cleanup: %+v", g)
					}
					return "", nil
				}
				if g.Call.Command != both || len(g.Actions) != 2 {
					t.Errorf("unexpected grant: %+v", g)
				}
				return "runner", nil
			}, nil)
			client := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "1"}, &mcp.ClientOptions{ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
				forms++
				msg := req.Params.Message
				if !strings.Contains(msg, dir) || !strings.Contains(msg, both) || strings.Count(msg, "Action:") != 2 {
					t.Errorf("form: %s", msg)
				}
				switch tt.reply {
				case "disconnect":
					return nil, errors.New("disconnected")
				case "timeout":
					return nil, context.DeadlineExceeded
				case "cancel", "decline":
					return &mcp.ElicitResult{Action: tt.reply}, nil
				case "empty":
					return &mcp.ElicitResult{Action: "accept"}, nil
				}
				_, tail, _ := strings.Cut(msg, "Type ")
				confirmation, _, _ := strings.Cut(tail, " to run")
				if tt.reply == "forged" {
					confirmation = "approve another call"
				}
				return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": confirmation}}, nil
			}})
			a, b := mcp.NewInMemoryTransports()
			ss, err := server.Connect(ctx, a, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ss.Close() }()
			cs, err := client.Connect(ctx, b, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cs.Close() }()
			event := "PreToolUse"
			if tt.command == "" {
				event = tt.reply
			}
			res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "check", Arguments: broker.Call{Event: event, Session: "s", Turn: "t", ID: "call", Cwd: dir, Command: tt.command}})
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(got, tt.want) || forms != tt.forms || grants != tt.grants {
				t.Fatalf("%s, %d forms, %d grants", got, forms, grants)
			}
		})
	}
}

func TestPermissionRequest(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	forms := 0
	server := approvalServer("build", "bash", "", testCommands, nil, func(broker.Grant) (string, error) {
		return "bot-sessions approval run ref1", nil
	}, nil)
	client := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "1"}, &mcp.ClientOptions{ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		forms++
		_, tail, _ := strings.Cut(req.Params.Message, "Type ")
		confirmation, _, _ := strings.Cut(tail, " to run")
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": confirmation}}, nil
	}})
	a, b := mcp.NewInMemoryTransports()
	ss, err := server.Connect(t.Context(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ss.Close() }()
	cs, err := client.Connect(t.Context(), b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	check := func(event, turn, command string) string {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "check", Arguments: broker.Call{Event: event, Session: "s", Turn: turn, ID: "call", Cwd: dir, Command: command}})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	const run = "bot-sessions approval run ref1"
	for _, command := range []string{"gh pr list", "bot-sessions plan 4", run} {
		if got := check("PermissionRequest", "t", command); got != "{}" {
			t.Errorf("%q before approval: %s", command, got)
		}
	}
	if forms != 0 {
		t.Errorf("%d forms before approval, want none", forms)
	}
	const allow = `{"hookSpecificOutput":{"decision":{"behavior":"allow"},"hookEventName":"PermissionRequest"}}`
	for _, tt := range []struct{ end, turn, command, want string }{
		{"", "t", "bot-sessions approval run ref2", "{}"},
		{"", "other", run, "{}"},
		{"", "t", run, allow},
		{"PermissionRequest", "t", run, "{}"},
		{"PostToolUse", "t", run, "{}"},
		{"Stop", "t", run, "{}"},
		{"Interrupt", "t", run, "{}"},
	} {
		if got := check("PreToolUse", "t", "bot-sessions plan 4"); !strings.Contains(got, `"command":"`+run+`"`) {
			t.Fatalf("approval: %s", got)
		}
		if tt.end != "" {
			check(tt.end, "t", run)
		}
		if got := check("PermissionRequest", tt.turn, tt.command); got != tt.want {
			t.Errorf("%q in turn %q after %q: %s, want %s", tt.command, tt.turn, tt.end, got, tt.want)
		}
	}
}

func TestDirectApproval(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	forms := 0
	const run = "bot-sessions approval run ref"
	server := approvalServer("", "bash", "", testCommands, nil, func(g broker.Grant) (string, error) {
		if len(g.Actions) == 0 {
			return "", nil
		}
		return run, nil
	}, nil)
	client := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "1"}, &mcp.ClientOptions{ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		forms++
		_, tail, _ := strings.Cut(req.Params.Message, "Type ")
		confirmation, _, _ := strings.Cut(tail, " to run")
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": confirmation}}, nil
	}})
	connect := func(server *mcp.Server) func(event, command string) string {
		a, b := mcp.NewInMemoryTransports()
		ss, err := server.Connect(t.Context(), a, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ss.Close() })
		cs, err := client.Connect(t.Context(), b, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		return func(event, command string) string {
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "check", Arguments: broker.Call{Event: event, Session: "s", Turn: "t", ID: "call", Cwd: dir, Command: command}})
			if err != nil {
				t.Fatal(err)
			}
			return res.Content[0].(*mcp.TextContent).Text
		}
	}
	check := connect(server)
	if got := check("PreToolUse", "gh pr list"); got != "{}" || forms != 0 {
		t.Errorf("unprotected command: %s, %d forms, want {} and none", got, forms)
	}
	const plan = "bot-sessions plan 4"
	if got := check("PermissionRequest", plan); got != "{}" {
		t.Errorf("PermissionRequest before approval: %s, want {}", got)
	}
	allow := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow","updatedInput":{"command":"` + run + `"}}}`
	if got := check("PreToolUse", plan); got != allow || forms != 1 {
		t.Errorf("confirmed command: %s, %d forms, want %s after one form", got, forms, allow)
	}
	if got := check("PermissionRequest", plan); got != "{}" {
		t.Errorf("PermissionRequest for the original command: %s, want {}", got)
	}
	if got, want := check("PermissionRequest", run), `{"hookSpecificOutput":{"decision":{"behavior":"allow"},"hookEventName":"PermissionRequest"}}`; got != want {
		t.Errorf("PermissionRequest after approval: %s, want %s", got, want)
	}
	var out struct {
		HookSpecificOutput struct{ PermissionDecision, PermissionDecisionReason string }
	}
	got := check("PreToolUse", "bot-sessions issue --repo o/r --title T --body-file "+filepath.Join(dir, "body.md"))
	if err := json.Unmarshal([]byte(got), &out); err != nil {
		t.Fatalf("issue: %s: %v", got, err)
	}
	if o := out.HookSpecificOutput; o.PermissionDecision != "deny" || o.PermissionDecisionReason != session.DenyIssueCreate("") || forms != 1 {
		t.Errorf("issue: %s, %d forms, want the denial for a session without a mode and no form", got, forms)
	}
	// Without its broker, the server refuses each protected command.
	check = connect(approvalServer("", "bash", "", testCommands, nil, nil, nil))
	if got := check("Stop", ""); got != "{}" {
		t.Errorf("Stop without a broker: %s, want {}", got)
	}
	got = check("PreToolUse", plan)
	if err := json.Unmarshal([]byte(got), &out); err != nil {
		t.Fatalf("plan without a broker: %s: %v", got, err)
	}
	if o := out.HookSpecificOutput; o.PermissionDecision != "deny" || o.PermissionDecisionReason != NoBroker || forms != 1 {
		t.Errorf("plan without a broker: %s, %d forms, want the denial without a form", got, forms)
	}
}

func TestAutoApproval(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, tt := range []struct {
		name          string
		auto          bool
		forms, grants int
	}{
		{"auto", true, 0, 1},
		{"asks", false, 1, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			forms, grants := 0, 0
			resolve := func(string, []string) (approval.Targets, error) { return approval.Targets{Auto: tt.auto}, nil }
			server := approvalServer("build", "bash", "", testCommands, resolve, func(g broker.Grant) (string, error) {
				grants++
				if len(g.Actions) != 1 || !g.Actions[0].Targets.Auto {
					t.Errorf("grant: %+v", g)
				}
				return "bot-sessions approval run ref", nil
			}, nil)
			client := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "1"}, &mcp.ClientOptions{ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
				forms++
				return &mcp.ElicitResult{Action: "decline"}, nil
			}})
			a, b := mcp.NewInMemoryTransports()
			ss, err := server.Connect(t.Context(), a, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ss.Close() }()
			cs, err := client.Connect(t.Context(), b, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cs.Close() }()
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "check", Arguments: broker.Call{Event: "PreToolUse", Session: "s", Turn: "t", ID: "call", Cwd: dir, Command: "bot-sessions merge 4"}})
			if err != nil {
				t.Fatal(err)
			}
			got := res.Content[0].(*mcp.TextContent).Text
			want := "deny"
			if tt.auto {
				want = "bot-sessions approval run ref"
			}
			if !strings.Contains(got, want) || forms != tt.forms || grants != tt.grants {
				t.Errorf("%s, %d forms, %d grants; want %q, %d forms, %d grants", got, forms, grants, want, tt.forms, tt.grants)
			}
		})
	}
}

func TestApprovalChatCheck(t *testing.T) {
	old := chatcheck.Wait
	chatcheck.Wait = 0
	t.Cleanup(func() { chatcheck.Wait = old })
	dir := t.TempDir()
	for name, text := range map[string]string{"body.md": "Body text.\n", "other.md": "Other body.\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	item := func(typ, text string) string {
		data, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "turn_id": "t", "item": map[string]any{"type": typ, "content": []map[string]string{{"type": "Text", "text": text}}}}})
		return string(data) + "\n"
	}
	output := func(text string) string {
		data, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]string{"type": "function_call_output", "call_id": "c", "output": text}})
		return string(data) + "\n"
	}
	rollout := func(lines ...string) string {
		path := filepath.Join(t.TempDir(), "rollout.jsonl")
		if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	const draft = "Title: Fix it\n\n```\nBody text.\n```"
	const issue = "bot-sessions issue --repo o/r --title \"Fix it\" --body-file body.md"
	const full = issue + " --label bug --blocked-by 4 --parent 2"
	var resolve approval.Resolver
	check := func(t *testing.T, transcript, command string) (reply, form string, forms, grants int) {
		t.Helper()
		server := approvalServer("draft", "bash", "", testCommands, resolve, func(broker.Grant) (string, error) {
			grants++
			return "runner", nil
		}, nil)
		client := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "1"}, &mcp.ClientOptions{ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			forms++
			form = req.Params.Message
			_, tail, _ := strings.Cut(form, "Type ")
			confirmation, _, _ := strings.Cut(tail, " to run")
			return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": confirmation}}, nil
		}})
		a, b := mcp.NewInMemoryTransports()
		ss, err := server.Connect(t.Context(), a, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ss.Close() }()
		cs, err := client.Connect(t.Context(), b, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = cs.Close() }()
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "check", Arguments: broker.Call{Event: "PreToolUse", Session: "s", Turn: "t", ID: "call", Cwd: dir, Command: command, Transcript: transcript}})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(*mcp.TextContent).Text, form, forms, grants
	}
	denied := func(t *testing.T, transcript, command, want string) string {
		t.Helper()
		reply, _, forms, grants := check(t, transcript, command)
		var out struct {
			HookSpecificOutput struct{ PermissionDecision, PermissionDecisionReason string }
		}
		if err := json.Unmarshal([]byte(reply), &out); err != nil || out.HookSpecificOutput.PermissionDecision != "deny" || !strings.HasPrefix(out.HookSpecificOutput.PermissionDecisionReason, want) || forms != 0 || grants != 0 {
			t.Fatalf("%s: reply %s, %d forms, %d grants, want a denial that starts with %q", command, reply, forms, grants, want)
		}
		return out.HookSpecificOutput.PermissionDecisionReason
	}
	opens := func(t *testing.T, transcript, command string) string {
		t.Helper()
		reply, form, forms, grants := check(t, transcript, command)
		if !strings.Contains(reply, `"allow"`) || forms != 1 || grants != 1 {
			t.Fatalf("%s: reply %s, %d forms, %d grants, want an accepted form", command, reply, forms, grants)
		}
		return form
	}
	shown := rollout(item("UserMessage", "file it"), item("AgentMessage", draft))
	t.Run("shown", func(t *testing.T) {
		form := opens(t, shown, full)
		if want := "Action: bot-sessions issue\nRepository: o/r\nTitle: Fix it\nLabels: bug, bot-sessions\nBody (from body.md):\nBody text.\nBlocked by: #4\nParent: #2"; !strings.Contains(form, want) || strings.Contains(form, "Warning") {
			t.Errorf("form = %q, want it to show %q", form, want)
		}
	})
	t.Run("earlier turn", func(t *testing.T) {
		denied(t, rollout(item("AgentMessage", draft), item("UserMessage", "file it"), item("AgentMessage", "Filing.")), issue, chatcheck.DenyUnshown)
	})
	t.Run("tool output", func(t *testing.T) {
		denied(t, rollout(item("UserMessage", "file it"), output(draft), item("AgentMessage", "Filing.")), issue, chatcheck.DenyUnshown)
	})
	t.Run("changed body", func(t *testing.T) {
		denied(t, rollout(item("UserMessage", "file it"), item("AgentMessage", "Title: Fix it\n\n```\nBody text, changed.\n```")), issue, chatcheck.DenyUnshown)
	})
	t.Run("every run", func(t *testing.T) {
		unshown := rollout(item("UserMessage", "file it"), item("AgentMessage", "Filing."))
		if first, second := denied(t, unshown, issue, chatcheck.DenyUnshown), denied(t, unshown, issue, chatcheck.DenyUnshown); first != second {
			t.Errorf("second denial = %q, want %q", second, first)
		}
	})
	t.Run("different command", func(t *testing.T) {
		opens(t, shown, issue)
		denied(t, shown, `bot-sessions issue --repo o/r --title "Fix that" --body-file body.md`, chatcheck.DenyUnshown)
	})
	t.Run("new turn", func(t *testing.T) {
		denied(t, rollout(item("UserMessage", "file it"), item("AgentMessage", "Filing.")), issue, chatcheck.DenyUnshown)
		opens(t, rollout(item("UserMessage", "file it"), item("AgentMessage", "Filing."), item("UserMessage", "show it first"), item("AgentMessage", draft)), issue)
	})
	t.Run("unreadable chat", func(t *testing.T) {
		for _, transcript := range []string{"", filepath.Join(dir, "missing.jsonl")} {
			if form := opens(t, transcript, issue); !strings.HasPrefix(form, "Directory: "+dir+"\nShell: bash\nCommand:\n"+issue+"\n\n"+chatcheck.NoChatWarning+"\n\n") {
				t.Errorf("transcript %q: form = %q, want it to start the request with the warning", transcript, form)
			}
		}
	})
	t.Run("unreadable body", func(t *testing.T) {
		missing := `bot-sessions issue --repo o/r --title "Fix it" --body-file missing.md`
		denied(t, shown, missing, chatcheck.DenyUnknown)
		denied(t, shown, missing, chatcheck.DenyUnknown)
	})
	t.Run("several issues", func(t *testing.T) {
		reason := denied(t, shown, issue+` && bot-sessions issue --repo o/s --title "Other" --body-file other.md`, chatcheck.DenyUnshown)
		if !strings.Contains(reason, "Repository: o/s\nMissing: title; body") || strings.Contains(reason, "Repository: o/r") {
			t.Errorf("denial = %q, want it to name only the second draft", reason)
		}
	})
	t.Run("plan", func(t *testing.T) {
		const plan = "# Plan for #14\n\nBranch: `feat/x`\n\n## 1. Change x\n"
		resolve = func(string, []string) (approval.Targets, error) {
			return approval.Targets{Drafts: []chatcheck.Draft{{Action: "bot-sessions build", Repo: "o/r", Plans: []chatcheck.Plan{{Path: "/repo/plans/14.draft.md", Text: plan}}}}}, nil
		}
		t.Cleanup(func() { resolve = nil })
		const build = "bot-sessions build 14"
		if reason := denied(t, rollout(item("UserMessage", "plan it"), item("AgentMessage", "Approving.")), build, chatcheck.DenyUnshownPlan); !strings.HasSuffix(reason, "\nMissing: plan in /repo/plans/14.draft.md") {
			t.Errorf("denial = %q, want it to name the plan file", reason)
		}
		opens(t, rollout(item("UserMessage", "plan it"), item("AgentMessage", "Here is the plan.\n\n"+plan)), build)
	})
	t.Run("auto", func(t *testing.T) {
		resolve = func(string, []string) (approval.Targets, error) { return approval.Targets{Auto: true}, nil }
		t.Cleanup(func() { resolve = nil })
		if form := opens(t, "", issue); !strings.Contains(form, "\n\n"+chatcheck.NoChatWarning+"\n\n") {
			t.Errorf("form = %q, want the warning", form)
		}
		if reply, _, forms, grants := check(t, shown, issue); !strings.Contains(reply, "runner") || forms != 0 || grants != 1 {
			t.Errorf("reply %q, %d forms, %d grants; want runner without a form", reply, forms, grants)
		}
	})
}

func TestPreToolUseHookPassesTranscript(t *testing.T) {
	t.Parallel()
	i := slices.IndexFunc(approvalHooks("server"), func(r RequiredHook) bool { return r.Event == "PreToolUse" })
	if i < 0 || !strings.Contains(approvalHooks("server")[i].Definition, `,transcript="${transcript_path}"}`) {
		t.Errorf("PreToolUse hook lacks the transcript path: %+v", approvalHooks("server"))
	}
}
