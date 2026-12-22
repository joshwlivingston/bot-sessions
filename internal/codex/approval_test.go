package codex

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// testCommands lets status run without a prompt, and asks before the rest.
var testCommands = approval.Commands{"status": {NoApproval: true}}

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
