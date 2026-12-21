package codex

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Call struct {
	Session, Turn, ID, Event string
	Command, Cwd, Shell      string
}

type Grant struct {
	Call    Call
	Actions []approval.Action
}

type Authorize func(Grant) (string, error)

func result(output map[string]any) *mcp.CallToolResult {
	data, _ := json.Marshal(output)
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}
}

func decision(allow bool, text string) *mcp.CallToolResult {
	d := agent.Decision{Kind: agent.Deny, Text: text}
	if allow {
		d.Kind = agent.Allow
	}
	var b strings.Builder
	Codex{}.WriteDecision(&b, agent.ToolUse{}, d)
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.TrimSuffix(b.String(), "\n")}}}
}

// Only the authenticated wrapper can turn an accepted form into a runner
// command. A reply out of order or from a prior form must never suffice.
func approvalServer(mode, shell string, resolve approval.Resolver, authorize Authorize) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "bot-sessions", Version: "1"}, nil)
	s.AddTool(&mcp.Tool{Name: "check", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var c Call
		if err := json.Unmarshal(req.Params.Arguments, &c); err != nil || c.Session == "" || c.Turn == "" {
			return nil, errors.New("missing Codex session or turn")
		}
		c.Shell = shell
		switch c.Event {
		case "Stop", "Interrupt", "PostToolUse":
			_, err := authorize(Grant{Call: c})
			return result(map[string]any{}), err
		case "PreToolUse":
		default:
			return nil, errors.New("unexpected approval event")
		}
		if c.ID == "" || c.Command == "" || !filepath.IsAbs(c.Cwd) {
			return decision(false, "Codex omitted the tool call, command or directory."), nil
		}
		ps := ""
		if isPowerShell(shell) {
			ps = strings.TrimSuffix(strings.ToLower(filepath.Base(shell)), ".exe")
		}
		d := approval.Evaluate(c.Command, ps, c.Cwd, mode, resolve)
		if d.Denial != "" {
			return decision(false, d.Denial), nil
		}
		if d.Request == "" {
			return result(map[string]any{}), nil
		}
		if len(d.Actions) == 0 {
			return decision(false, d.Request), nil
		}
		for _, a := range d.Actions {
			for _, draft := range a.Drafts {
				for _, texts := range [][]chatcheck.Text{draft.Titles, draft.Bodies} {
					for _, t := range texts {
						if !t.Known {
							return decision(false, chatcheck.DenyUnknown), nil
						}
					}
				}
			}
			if a.Args[0] == "submit" && len(a.Targets.Issues) != len(a.Drafts) ||
				a.Args[0] == "draft" && a.Targets.Files != nil && len(a.Targets.Files) == 0 {
				return decision(false, chatcheck.DenyUnknown), nil
			}
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		confirmation := "approve " + rand.Text()[:6]
		form := &mcp.ElicitParams{Mode: "form", Message: fmt.Sprintf("Directory: %s\nShell: %s\nCommand:\n%s\n\n%s\n\nType %s to run this command once.", c.Cwd, c.Shell, c.Command, d.Request, confirmation),
			RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{"confirmation": map[string]string{"type": "string", "title": "Type " + confirmation}}, "required": []string{"confirmation"}}}
		reply, err := req.Session.Elicit(ctx, form)
		if err != nil || ctx.Err() != nil || reply == nil || reply.Action != "accept" || len(reply.Content) != 1 || reply.Content["confirmation"] != confirmation {
			return decision(false, "The maintainer didn't confirm this command. Request fresh approval to run it."), nil
		}
		return authorizeOnce(ctx, Grant{Call: c, Actions: d.Actions}, authorize), nil
	})
	return s
}

func authorizeOnce(ctx context.Context, g Grant, authorize Authorize) *mcp.CallToolResult {
	run, err := authorize(g)
	if ctx.Err() != nil && run != "" {
		g.Call.Event = "PostToolUse"
		_, _ = authorize(Grant{Call: g.Call})
		run = ""
	}
	if err != nil || run == "" {
		return decision(false, "The session couldn't authorize execution. Request fresh approval.")
	}
	return decision(true, run)
}

func isPowerShell(shell string) bool {
	switch strings.TrimSuffix(strings.ToLower(filepath.Base(shell)), ".exe") {
	case "pwsh", "powershell":
		return true
	}
	return false
}

func Serve(ctx context.Context, mode, shell string, resolve approval.Resolver, authorize Authorize) error {
	return approvalServer(mode, shell, resolve, authorize).Run(ctx, &mcp.StdioTransport{})
}

func approvalHooks(name string) []RequiredHook {
	var hooks []RequiredHook
	for _, event := range []string{"PreToolUse", "PostToolUse", "Interrupt", "Stop"} {
		input := `session="${session_id}",turn="${turn_id}",event=` + quote(event)
		matcher := ""
		if event == "PreToolUse" || event == "PostToolUse" {
			// The npm shim passes arguments through cmd.exe, which drops ^.
			matcher = `\ABash\z`
			input += `,id="${tool_use_id}"`
		}
		failure := ""
		if event == "PreToolUse" {
			input += `,command="${tool_input.command}",cwd="${cwd}"`
			failure = `,onFailure="block"`
		}
		hooks = append(hooks, RequiredHook{Event: event, Matcher: matcher, Server: name, Tool: "check", Definition: `{type="mcp_tool",server=` + quote(name) + `,tool="check",input={` + input + "}" + failure + "}"})
	}
	return hooks
}
