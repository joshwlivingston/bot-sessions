package codex

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Authorize asks the session's broker to issue a ticket for g, and returns
// the command that redeems it.
type Authorize func(g broker.Grant) (string, error)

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

// Rules returns the text that a rule call, such as "rules tests", prints
// in dir.
type Rules func(dir, call string) (string, error)

func ruleHash(text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
}

// A command hook would run through the session's shell, and PowerShell
// can't parse a quoted program followed by arguments. Codex shows an MCP
// tool's error text, where a command hook shows only its exit code.
func rulesTool(rules Rules) mcp.ToolHandler {
	return func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in struct{ Cwd, Call, Hash string }
		var text string
		err := json.Unmarshal(req.Params.Arguments, &in)
		if err != nil || !filepath.IsAbs(in.Cwd) {
			err = errors.New("the rules hook lacks the session's absolute directory")
		} else if text, err = rules(in.Cwd, in.Call); err == nil && ruleHash(text) != in.Hash {
			err = errors.New("session rules changed during startup, restart the session")
		}
		if err != nil {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil
		}
		return result(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "SessionStart", "additionalContext": text}}), nil
	}
}

// Only the authenticated wrapper can turn an accepted form into a runner
// command. A reply out of order or from a prior form must never suffice.
func approvalServer(mode, shell, self string, resolve approval.Resolver, authorize Authorize, rules Rules) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "bot-sessions", Version: "1"}, nil)
	var mu sync.Mutex
	issued := map[string]broker.Call{}
	s.AddTool(&mcp.Tool{Name: "rules", InputSchema: json.RawMessage(`{"type":"object"}`)}, rulesTool(rules))
	s.AddTool(&mcp.Tool{Name: "check", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var c broker.Call
		if err := json.Unmarshal(req.Params.Arguments, &c); err != nil || c.Session == "" || c.Turn == "" {
			return nil, errors.New("missing Codex session or turn")
		}
		c.Shell = shell
		switch c.Event {
		case "Stop", "Interrupt", "PostToolUse":
			mu.Lock()
			maps.DeleteFunc(issued, func(_ string, i broker.Call) bool {
				return i.Session == c.Session && i.Turn == c.Turn && (c.Event != "PostToolUse" || i.ID == c.ID)
			})
			mu.Unlock()
			_, err := authorize(broker.Grant{Call: c})
			return result(map[string]any{}), err
		case "PermissionRequest":
			mu.Lock()
			defer mu.Unlock()
			if i, ok := issued[c.Command]; !ok || i.Session != c.Session || i.Turn != c.Turn {
				return result(map[string]any{}), nil
			}
			delete(issued, c.Command)
			return result(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PermissionRequest", "decision": map[string]string{"behavior": "allow"}}}), nil
		case "PreToolUse":
		default:
			return nil, errors.New("unexpected approval event")
		}
		if c.ID == "" || c.Command == "" || !filepath.IsAbs(c.Cwd) {
			return decision(false, "Codex omitted the tool call, command or directory."), nil
		}
		ps := ""
		if broker.IsPowerShell(c.Shell) {
			ps = strings.TrimSuffix(strings.ToLower(filepath.Base(c.Shell)), ".exe")
		}
		d := approval.Evaluate(c.Command, ps, c.Cwd, mode, self, resolve)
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
		res, run := authorizeOnce(ctx, broker.Grant{Call: c, Actions: d.Actions}, authorize)
		if run != "" {
			// Codex can still raise its own prompt for the rewritten
			// command. The maintainer already confirmed it in the form.
			mu.Lock()
			issued[run] = c
			mu.Unlock()
		}
		return res, nil
	})
	return s
}

// authorizeOnce also returns the run command when it allows the call.
func authorizeOnce(ctx context.Context, g broker.Grant, authorize Authorize) (*mcp.CallToolResult, string) {
	run, err := authorize(g)
	if ctx.Err() != nil && run != "" {
		g.Call.Event = "PostToolUse"
		_, _ = authorize(broker.Grant{Call: g.Call})
		run = ""
	}
	if err != nil || run == "" {
		return decision(false, "The session couldn't authorize execution. Request fresh approval."), ""
	}
	return decision(true, run), run
}

// Serve runs the approval server on stdin and stdout. self is the installed
// bot-sessions.
func Serve(ctx context.Context, mode, shell, self string, resolve approval.Resolver, authorize Authorize, rules Rules) error {
	return approvalServer(mode, shell, self, resolve, authorize, rules).Run(ctx, &mcp.StdioTransport{})
}

// Helper connects the approval server to the broker of the session whose
// endpoint is key, and serves Codex until it exits. agents lists every
// agent, and self is the installed bot-sessions.
func Helper(ctx context.Context, agents []agent.Agent, key, self string, resolve approval.Resolver, rules Rules) error {
	c, r, err := broker.Dial(agents, broker.Request{Role: "helper"}, key)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Time{})
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	enc, dec := json.NewEncoder(c), json.NewDecoder(c)
	return Serve(ctx, r.Mode, r.Shell, self, resolve, func(g broker.Grant) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		defer func() { _ = c.SetDeadline(time.Time{}) }()
		var out broker.Response
		if enc.Encode(g) != nil || dec.Decode(&out) != nil || !out.OK {
			cancel()
			c.Close()
			return "", broker.ErrApproval
		}
		return out.Run, nil
	}, rules)
}

// Direct serves Codex in a session that bot-sessions didn't open, without
// a wrapper or its broker. The session lacks a mode, so it can't file an
// issue. A command that the maintainer confirms runs as Codex sent it.
// self is the installed bot-sessions.
func Direct(ctx context.Context, self string, resolve approval.Resolver, rules Rules) error {
	return Serve(ctx, "", broker.Shell(), self, resolve, directAuthorize, rules)
}

// directAuthorize returns the confirmed command as it is, and ignores the
// grants that end a call, which have nothing to drop without a broker.
func directAuthorize(g broker.Grant) (string, error) {
	if len(g.Actions) == 0 {
		return "", nil
	}
	return g.Call.Command, nil
}

func approvalHooks(name string) []RequiredHook {
	var hooks []RequiredHook
	for _, event := range []string{"PreToolUse", "PermissionRequest", "PostToolUse", "Interrupt", "Stop"} {
		input := `session="${session_id}",turn="${turn_id}",event=` + quote(event)
		matcher := ""
		if event != "Interrupt" && event != "Stop" {
			// The npm shim passes arguments through cmd.exe, which drops ^.
			matcher = `\ABash\z`
		}
		// Codex sends PermissionRequest hooks without a tool call id.
		if event == "PreToolUse" || event == "PostToolUse" {
			input += `,id="${tool_use_id}"`
		}
		if event == "PreToolUse" || event == "PermissionRequest" {
			input += `,command="${tool_input.command}",cwd="${cwd}"`
		}
		failure := ""
		if event == "PreToolUse" {
			failure = `,onFailure="block"`
		}
		hooks = append(hooks, RequiredHook{Event: event, Matcher: matcher, Server: name, Tool: "check", Definition: `{type="mcp_tool",server=` + quote(name) + `,tool="check",input={` + input + "}" + failure + "}"})
	}
	return hooks
}
