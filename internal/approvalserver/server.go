// Package approvalserver serves the bot-sessions MCP server that an agent
// starts in a session. Its run tool runs a protected bot-sessions command
// after the maintainer approves it, its check tool checks the chat before
// Codex calls the run tool, and its rules tool loads the session's rules.
package approvalserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/codex"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// RunTool is the run tool's name.
const RunTool = "run"

// Asker asks the maintainer to approve a. warning starts the prompt when
// the chat lacks a title or body that a sends. It returns an error when the
// maintainer didn't approve.
type Asker func(ctx context.Context, req *mcp.CallToolRequest, in approval.Call, a approval.Action, warning string) error

// Authorize registers g with the session's broker for this server's process,
// and returns the grant's reference. A grant without actions drops the
// grant that its reference names.
type Authorize func(g broker.Grant) (string, error)

// Rules returns the text that a rule call, such as "rules tests", prints in
// dir.
type Rules func(dir, call string) (string, error)

// Runner runs bot-sessions with args in dir, and returns its exit code and
// output.
type Runner func(ctx context.Context, dir string, args []string) (code int, output string, err error)

// Server is the bot-sessions MCP server of one session.
type Server struct {
	// Mode is the session's mode, or "" for a session that bot-sessions
	// didn't open.
	Mode     string
	Commands approval.Commands
	Resolve  approval.Resolver
	// Authorize is nil when the session lacks a broker.
	Authorize Authorize
	Rules     Rules
	Ask       Asker
	Run       Runner
	// ReadTurn reads the session's transcript for the check tool.
	ReadTurn func(path string) (agent.Turn, error)

	mu       sync.Mutex
	warnings map[string]string
}

// NoBroker is the error of a protected command in a session whose approval
// broker couldn't start.
const NoBroker = "This session couldn't start its approval broker, so protected bot-sessions commands can't run here."

// Program returns a Runner that runs the bot-sessions program at self.
func Program(self string) Runner {
	return func(ctx context.Context, dir string, args []string) (int, string, error) {
		cmd := exec.CommandContext(ctx, self, args...)
		cmd.Dir = dir
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), out.String(), nil
		}
		if err != nil {
			return 1, out.String(), err
		}
		return 0, out.String(), nil
	}
}

// MCP returns the server's tools on a new MCP server.
func (s *Server) MCP() *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "bot-sessions", Version: "1"}, nil)
	server.AddTool(&mcp.Tool{Name: "rules", Description: "Loads the session's rules. The session's start hook calls it.", InputSchema: json.RawMessage(`{"type":"object"}`)}, s.rules)
	server.AddTool(&mcp.Tool{Name: "check", Description: "Checks the chat before the run tool runs. A hook calls it.", InputSchema: json.RawMessage(`{"type":"object"}`)}, s.check)
	server.AddTool(&mcp.Tool{Name: RunTool, Description: RunDescription(s.Commands), InputSchema: runSchema}, s.run)
	return server
}

// Serve serves the server on stdin and stdout.
func (s *Server) Serve(ctx context.Context) error {
	return s.MCP().Run(ctx, &mcp.StdioTransport{})
}

var runSchema = json.RawMessage(`{"type":"object","properties":{` +
	`"dir":{"type":"string","description":"The absolute folder that the command runs in, such as the main worktree that a -C option names."},` +
	`"command":{"type":"string","description":"The whole command line that the chat shows, starting with bot-sessions, such as bot-sessions -C C:/projects/app merge 157."},` +
	`"approval":{"type":"string","description":"Leave it out. The approval hook sets it."}` +
	`},"required":["dir","command"]}`)

// RunDescription is the run tool's description, which names each command
// that commands protects.
func RunDescription(commands approval.Commands) string {
	var names []string
	for name, c := range commands {
		switch {
		case name == "":
			if !c.NoApproval {
				names = append(names, "bot-sessions N")
			}
		case !c.NoApproval:
			names = append(names, name)
		}
	}
	sort.Strings(names)
	names = append(names, "review-gate --skip", "draft in a setup session")
	return "Runs a protected bot-sessions command after the maintainer approves it, and returns its exit code and output. " +
		"In a session, these commands run only through this tool, never from a shell: " + strings.Join(names, ", ") + ". " +
		"Before each call, show the command line in chat in a fenced code block, such as bot-sessions -C C:\\projects\\app merge 157, and show each title and body that it sends. " +
		"Set command to the same command line that the fenced code block shows."
}

func failed(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

func result(output map[string]any) *mcp.CallToolResult {
	data, _ := json.Marshal(output)
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}
}

// deny is a Codex hook's denial with text.
func deny(text string) *mcp.CallToolResult {
	var b strings.Builder
	codex.Codex{}.WriteDecision(&b, agent.ToolUse{}, agent.Decision{Kind: agent.Deny, Text: text})
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.TrimSuffix(b.String(), "\n")}}}
}

// describe describes the run tool's call c.
func (s *Server) describe(c approval.Call) (approval.Action, error) {
	return approval.DescribeCall(c, s.Mode, s.Commands, s.Resolve)
}

// check runs before Codex calls the run tool. It denies a call that can't
// run, and a call that approval.DeniesUnshown names whose title or body the
// chat lacks. Any other warning from the chat check waits for the run
// tool's prompt.
func (s *Server) check(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	u, err := codex.Codex{}.ReadToolUse(bytes.NewReader(req.Params.Arguments))
	if err != nil {
		return deny(err.Error()), nil
	}
	in, err := approval.ReadCall(json.RawMessage(u.ToolInput))
	if err != nil {
		return deny(err.Error()), nil
	}
	a, err := s.describe(in)
	if err != nil {
		return deny(err.Error()), nil
	}
	text, denied := chatcheck.Check(u.TranscriptPath, a.Drafts, approval.DeniesUnshown(a), approval.ShownDraft(a.Dir), in.ShowLine(), s.ReadTurn)
	if denied {
		return deny(text), nil
	}
	if msg := approval.ShowMessage(a); msg != "" {
		return result(map[string]any{"systemMessage": msg}), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.warnings == nil {
		s.warnings = map[string]string{}
	}
	if text != "" {
		s.warnings[in.Key()] = text
	} else {
		delete(s.warnings, in.Key())
	}
	return result(map[string]any{}), nil
}

// takeWarning returns and drops the chat check's warning for in.
func (s *Server) takeWarning(in approval.Call) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.warnings[in.Key()]
	delete(s.warnings, in.Key())
	return w
}

// run runs a protected command once the maintainer approves it, as a child
// of this server, which holds the command's grant.
func (s *Server) run(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	in, err := approval.ReadCall(req.Params.Arguments)
	if err != nil {
		return failed(err.Error()), nil
	}
	a, err := s.describe(in)
	if err != nil {
		return failed(err.Error()), nil
	}
	if s.Authorize == nil {
		return failed(NoBroker), nil
	}
	if err := s.Ask(ctx, req, in, a, s.takeWarning(in)); err != nil {
		return failed(err.Error()), nil
	}
	ref, err := s.Authorize(broker.Grant{Actions: []approval.Action{a}})
	if err != nil {
		return failed("The session couldn't authorize the command: " + err.Error()), nil
	}
	defer func() { _, _ = s.Authorize(broker.Grant{Ref: ref}) }()
	code, output, err := s.Run(ctx, a.Dir, a.Args)
	if err != nil {
		return failed(fmt.Sprintf("bot-sessions %s didn't run: %v\n%s", strings.Join(a.Args, " "), err, output)), nil
	}
	text := fmt.Sprintf("bot-sessions %s exited with code %d.", strings.Join(a.Args, " "), code)
	if output != "" {
		text += "\n\n" + output
	}
	return &mcp.CallToolResult{IsError: code != 0, Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
}

// rules loads the session's rules. A command hook would run through the
// session's shell, and PowerShell can't parse a quoted program followed by
// arguments. Codex shows an MCP tool's error text, where a command hook
// shows only its exit code.
func (s *Server) rules(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in struct {
		Cwd   string
		Calls []string
		Hash  string
	}
	if err := json.Unmarshal(req.Params.Arguments, &in); err != nil || !filepath.IsAbs(in.Cwd) {
		return failed("the rules hook lacks the session's absolute directory"), nil
	}
	if len(in.Calls) == 0 {
		return failed("the rules hook lacks its rule calls"), nil
	}
	texts := make([]string, len(in.Calls))
	for i, call := range in.Calls {
		text, err := s.Rules(in.Cwd, call)
		if err != nil {
			return failed(err.Error()), nil
		}
		texts[i] = text
	}
	text := strings.Join(texts, codex.RulesSeparator)
	if codex.RuleHash(text) != in.Hash {
		return failed("session rules changed during startup, restart the session"), nil
	}
	return result(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "SessionStart", "additionalContext": text}}), nil
}
