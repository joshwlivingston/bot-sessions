package codex

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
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
		var in struct {
			Cwd   string
			Calls []string
			Hash  string
		}
		failed := func(err error) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil
		}
		if err := json.Unmarshal(req.Params.Arguments, &in); err != nil || !filepath.IsAbs(in.Cwd) {
			return failed(errors.New("the rules hook lacks the session's absolute directory"))
		}
		if len(in.Calls) == 0 {
			return failed(errors.New("the rules hook lacks its rule calls"))
		}
		texts := make([]string, len(in.Calls))
		for i, call := range in.Calls {
			text, err := rules(in.Cwd, call)
			if err != nil {
				return failed(err)
			}
			texts[i] = text
		}
		text := strings.Join(texts, rulesSeparator)
		if ruleHash(text) != in.Hash {
			return failed(errors.New("session rules changed during startup, restart the session"))
		}
		return result(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "SessionStart", "additionalContext": text}}), nil
	}
}

// Only the authenticated wrapper can turn an accepted form into a runner
// command. A reply out of order or from a prior form must never suffice.
// A nil authorize means the session lacks a broker.
func approvalServer(mode, shell, self string, commands approval.Commands, resolve approval.Resolver, authorize Authorize, rules Rules) *mcp.Server {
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
			if authorize == nil {
				return result(map[string]any{}), nil
			}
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
		d := approval.Evaluate(c.Command, ps, c.Cwd, mode, self, commands, resolve)
		if d.Denial != "" {
			return decision(false, d.Denial), nil
		}
		if d.Request == "" {
			return result(map[string]any{}), nil
		}
		if len(d.Actions) == 0 {
			return decision(false, d.Request), nil
		}
		if authorize == nil {
			return decision(false, NoBroker), nil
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
		text, denied := d.CheckChat(c.Transcript, Codex{}.ReadTurn)
		if denied {
			return decision(false, text), nil
		}
		request := d.Request
		if text != "" {
			request = text + "\n\n" + request
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		// A command that runs automatically still gets a ticket, so it runs
		// only as approval read it. A warning about the chat is for the
		// maintainer, so it still asks.
		if !d.Auto || text != "" {
			confirmation := "approve " + rand.Text()[:6]
			form := &mcp.ElicitParams{Mode: "form", Message: fmt.Sprintf("Directory: %s\nShell: %s\nCommand:\n%s\n\n%s\n\nType %s to run this command once.", c.Cwd, c.Shell, c.Command, request, confirmation),
				RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{"confirmation": map[string]string{"type": "string", "title": "Type " + confirmation}}, "required": []string{"confirmation"}}}
			reply, err := req.Session.Elicit(ctx, form)
			if err != nil || ctx.Err() != nil || reply == nil || reply.Action != "accept" || len(reply.Content) != 1 || reply.Content["confirmation"] != confirmation {
				return decision(false, "The maintainer didn't confirm this command. Request fresh approval to run it."), nil
			}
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
func Serve(ctx context.Context, mode, shell, self string, commands approval.Commands, resolve approval.Resolver, authorize Authorize, rules Rules) error {
	return approvalServer(mode, shell, self, commands, resolve, authorize, rules).Run(ctx, &mcp.StdioTransport{})
}

// Helper connects the approval server to the broker of the session whose
// endpoint is key, and serves Codex until it exits. agents lists every
// agent, self is the installed bot-sessions, and commands are its approval
// declarations.
func Helper(ctx context.Context, agents []agent.Agent, key, self string, commands approval.Commands, resolve approval.Resolver, rules Rules) error {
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
	return Serve(ctx, r.Mode, r.Shell, self, commands, resolve, func(g broker.Grant) (string, error) {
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

// NoBroker is the denial of a protected command in a session whose approval
// broker couldn't start.
const NoBroker = "This Codex session couldn't start its approval broker, so protected bot-sessions commands can't run here."

// Direct serves Codex in a session that bot-sessions didn't open, without
// a wrapper. It runs the session's broker itself, for the Codex process that
// started it, until Codex exits. The session lacks a mode, so it can't file
// an issue. Without its broker, the server still serves the rules and the
// hooks, and refuses every protected command before its form. self is the
// installed bot-sessions, and commands are its approval declarations.
func Direct(ctx context.Context, self string, commands approval.Commands, resolve approval.Resolver, rules Rules) error {
	var authorize Authorize
	if b, err := broker.NewDirect(Codex{}, self, commands); err != nil {
		fmt.Fprintf(os.Stderr, "bot-sessions approval serve: %v. Protected bot-sessions commands can't run in this session.\n", err)
	} else {
		defer func() { _ = b.Close() }()
		authorize = b.Authorize
	}
	return Serve(ctx, "", broker.Shell(), self, commands, resolve, authorize, rules)
}

// field is one key of a hook handler, in the order that Codex's docs list
// it. The value is a string, an int or a []field.
type field struct {
	key   string
	value any
}

// tomlValue renders v as a TOML inline value.
func tomlValue(v any) string {
	switch v := v.(type) {
	case string:
		return quote(v)
	case []field:
		parts := make([]string, 0, len(v))
		for _, f := range v {
			parts = append(parts, f.key+"="+tomlValue(f.value))
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	return fmt.Sprint(v)
}

// jsonValue is v as a JSON object.
func jsonValue(v any) any {
	fields, ok := v.([]field)
	if !ok {
		return v
	}
	m := make(map[string]any, len(fields))
	for _, f := range fields {
		m[f.key] = jsonValue(f.value)
	}
	return m
}

// handler is one hook handler and the event and matcher that it runs on.
type handler struct {
	event, matcher string
	fields         []field
}

// approvalHandlers returns the hooks that send each shell command and the
// end of each call and turn to the approval server name. With block, a
// failed call to the server blocks the command.
func approvalHandlers(name string, block bool) []handler {
	var hooks []handler
	for _, event := range []string{"PreToolUse", "PermissionRequest", "PostToolUse", "Interrupt", "Stop"} {
		input := []field{{"session", "${session_id}"}, {"turn", "${turn_id}"}, {"event", event}}
		matcher := ""
		if event != "Interrupt" && event != "Stop" {
			// The npm shim passes arguments through cmd.exe, which drops ^.
			matcher = `\ABash\z`
		}
		// Codex sends PermissionRequest hooks without a tool call id.
		if event == "PreToolUse" || event == "PostToolUse" {
			input = append(input, field{"id", "${tool_use_id}"})
		}
		if event == "PreToolUse" || event == "PermissionRequest" {
			input = append(input, field{"command", "${tool_input.command}"}, field{"cwd", "${cwd}"})
		}
		if event == "PreToolUse" {
			input = append(input, field{"transcript", "${transcript_path}"})
		}
		fields := []field{{"type", "mcp_tool"}, {"server", name}, {"tool", "check"}, {"input", input}}
		if block && event == "PreToolUse" {
			fields = append(fields, field{"onFailure", "block"})
		}
		hooks = append(hooks, handler{event, matcher, fields})
	}
	return hooks
}

func approvalHooks(name string) []RequiredHook {
	var hooks []RequiredHook
	for _, h := range approvalHandlers(name, true) {
		hooks = append(hooks, RequiredHook{Event: h.event, Matcher: h.matcher, Server: name, Tool: "check", Definition: tomlValue(h.fields)})
	}
	return hooks
}
