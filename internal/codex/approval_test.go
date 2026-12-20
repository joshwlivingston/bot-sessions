package codex

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCancelledApproval(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := &Broker{shell: "bash", tickets: map[string]*ticket{}}
	call := Call{Session: "s", Turn: "t", ID: "call", Event: "PreToolUse", Command: "bot-sessions plan 4", Cwd: t.TempDir(), Shell: b.shell}
	g := Grant{Call: call, Actions: []approval.Action{{Dir: call.Cwd, Args: []string{"plan", "4"}}}}
	result := authorizeOnce(ctx, g, func(g Grant) (string, error) {
		reply := b.register(g)
		if g.Call.Event == "PreToolUse" {
			if reply.Run == "" {
				t.Fatal("expected a pending grant")
			}
			cancel()
		}
		return reply.Run, nil
	})
	if out := result.Content[0].(*mcp.TextContent).Text; !strings.Contains(out, "deny") || strings.Contains(out, "approval run") || len(b.tickets) != 0 {
		t.Fatalf("late approval: %s, %d pending grants", out, len(b.tickets))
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
			server := approvalServer("draft", "bash", nil, func(g Grant) (string, error) {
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
			})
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
			res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "check", Arguments: Call{Event: event, Session: "s", Turn: "t", ID: "call", Cwd: dir, Command: tt.command}})
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(got, tt.want) || forms != tt.forms || grants != tt.grants {
				t.Fatalf("%s, %d forms, %d grants", got, forms, grants)
			}
		})
	}
}
