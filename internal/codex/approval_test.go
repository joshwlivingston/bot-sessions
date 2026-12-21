package codex

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCancelledApproval(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	call := broker.Call{Session: "s", Turn: "t", ID: "call", Event: "PreToolUse", Command: "bot-sessions plan 4", Cwd: t.TempDir(), Shell: "bash"}
	g := broker.Grant{Call: call, Actions: []approval.Action{{Dir: call.Cwd, Args: []string{"plan", "4"}}}}
	var events []string
	result := authorizeOnce(ctx, g, func(g broker.Grant) (string, error) {
		events = append(events, g.Call.Event)
		if g.Call.Event == "PreToolUse" {
			cancel()
			return "bot-sessions approval run ref", nil
		}
		return "", nil
	})
	if out := result.Content[0].(*mcp.TextContent).Text; !strings.Contains(out, "deny") || strings.Contains(out, "approval run") || !slices.Equal(events, []string{"PreToolUse", "PostToolUse"}) {
		t.Fatalf("late approval: %s, grants %v, want a denial that withdraws the ticket", out, events)
	}
}

func TestRulesTool(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	server := approvalServer("draft", "bash", "", nil, nil, func(cwd, call string) (string, error) {
		if cwd != dir {
			t.Errorf("rules(%q, %q)", cwd, call)
		}
		if call != "rules shared-rules" {
			return "", errors.New("unknown rule call")
		}
		return "# Shared rules", nil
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
	launch := ruleHash("# Shared rules")
	for _, tt := range []struct {
		cwd, call, hash, want string
		isError               bool
	}{
		{dir, "rules shared-rules", launch, `{"hookSpecificOutput":{"additionalContext":"# Shared rules","hookEventName":"SessionStart"}}`, false},
		{dir, "rules shared-rules", ruleHash("# Older rules"), "session rules changed during startup, restart the session", true},
		{dir, "rules other", launch, "unknown rule call", true},
		{"relative", "rules shared-rules", launch, "the rules hook lacks the session's absolute directory", true},
	} {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "rules", Arguments: map[string]string{"cwd": tt.cwd, "call": tt.call, "hash": tt.hash}})
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Content[0].(*mcp.TextContent).Text; got != tt.want || res.IsError != tt.isError {
			t.Errorf("call %q, hash %q, cwd %q: %s, error %v", tt.call, tt.hash, tt.cwd, got, res.IsError)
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
			server := approvalServer("draft", "bash", "", nil, func(g broker.Grant) (string, error) {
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
	server := approvalServer("build", "bash", "", nil, func(g broker.Grant) (string, error) {
		t.Errorf("unexpected grant: %+v", g)
		return "", nil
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
	const omitted = "Codex omitted the command or directory."
	for _, tt := range []struct{ command, cwd, behavior, message string }{
		{"gh pr list", dir, "allow", ""},
		{"bot-sessions approval run ref", dir, "allow", ""},
		{"bot-sessions plan 4", dir, "deny", "This bot-sessions command needs the maintainer's approval in the bot-sessions approval form. Run it again to request approval."},
		{"bot-sessions issue --title T --body-file b.md", dir, "deny", session.DenyIssueCreate("build")},
		{"", dir, "deny", omitted},
		{"gh pr list", "relative", "deny", omitted},
	} {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "check", Arguments: broker.Call{Event: "PermissionRequest", Session: "s", Turn: "t", Cwd: tt.cwd, Command: tt.command}})
		if err != nil {
			t.Fatal(err)
		}
		text := res.Content[0].(*mcp.TextContent).Text
		var out struct {
			HookSpecificOutput struct {
				HookEventName string
				Decision      map[string]string
			}
		}
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"behavior": tt.behavior}
		if tt.message != "" {
			want["message"] = tt.message
		}
		if out.HookSpecificOutput.HookEventName != "PermissionRequest" || !maps.Equal(out.HookSpecificOutput.Decision, want) {
			t.Errorf("%q in %q: %s", tt.command, tt.cwd, text)
		}
	}
	if forms != 0 {
		t.Errorf("%d forms, want none", forms)
	}
}
