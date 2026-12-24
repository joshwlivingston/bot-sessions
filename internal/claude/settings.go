package claude

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/hookfile"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// Settings adds the session's hooks and the bot-sessions MCP server to
// l.Argv. The wrapper adds them after tmux has parsed the
// arguments. Repository rules can run once, but approval must use this
// executable.
func (Claude) Settings(l agent.Launch) (agent.Start, error) {
	program := HookProgram(l.Self)
	h := Hooks{Tool: program + " approval"}
	repo := l.RepoRules()
	for _, call := range l.RuleCalls {
		if !repo[call] {
			h.Start = append(h.Start, program+" "+call)
		}
	}
	// A session without a mode has no step.
	if l.Step != nil {
		h.Stop = l.Step.StopHooks(program)
	}
	h.Stop = append(h.Stop, program+" session-hook")
	h.Prompt = []string{program + " session-hook"}
	argv := WithSettings(l.Argv, h)
	var conversation string
	// An issue's session names its conversation, so bot-sessions resume
	// can continue it. The flag follows --settings and its value.
	switch {
	case l.Resume != "":
		conversation = l.Resume
		argv = slices.Insert(argv, 3, "--resume", conversation)
	case l.Step != nil && l.Step.HasIssue():
		conversation = newSessionID()
		argv = slices.Insert(argv, 3, "--session-id", conversation)
	}
	argv = slices.Insert(argv, 1, "--mcp-config", MCPConfig(l.Self, "approval", "serve", l.Endpoint))
	if _, ok := l.Step.(session.Setup); ok {
		// --disallowedTools takes every word up to the next flag, so it goes
		// before --settings instead of before the prompt.
		argv = slices.Insert(argv, 1, setupDeniedTools...)
	}
	return agent.Start{Argv: argv, Conversation: conversation}, nil
}

// newSessionID returns a random UUID, the form that --session-id takes.
func newSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// setupDeniedTools is the Claude Code flag that turns off the file-editing
// tools in a setup session. Its shell commands rely on the session's prompt
// to stay read-only.
var setupDeniedTools = []string{"--disallowedTools", "Edit", "Write", "NotebookEdit"}

// HookProgram is the bash prefix that runs bot-sessions in each of a
// session's hooks. An install or rebuild can move self while the session
// runs, and the hooks then run the bot-sessions on PATH.
func HookProgram(self string) string {
	return "p='" + strings.ReplaceAll(filepath.ToSlash(self), "'", `'\''`) + `'; [ -f "$p" ] || p=bot-sessions; "$p"`
}

// ServerName is the bot-sessions MCP server's name in Claude Code.
const ServerName = "bot-sessions"

// RunTool is the name of the bot-sessions MCP server's run tool in Claude
// Code.
const RunTool = "mcp__" + ServerName + "__run"

// MCPConfig is the --mcp-config text with the bot-sessions MCP server, which
// runs command with args.
func MCPConfig(command string, args ...string) string {
	data, err := json.Marshal(map[string]any{"mcpServers": map[string]any{ServerName: map[string]any{"type": "stdio", "command": command, "args": args}}})
	if err != nil {
		panic(err)
	}
	return string(data)
}

// Contributors without bot-sessions can still work in an opted-in repository.
const repoApprovalCommand = `if [ -f "$BOT_SESSIONS_PROGRAM" ]; then "$BOT_SESSIONS_PROGRAM" approval; elif [ -n "$BOT_SESSIONS_PROGRAM" ] || command -v bot-sessions >/dev/null 2>&1; then bot-sessions approval; fi`

// repoRulesCommand runs call, such as "rules tests", when bot-sessions is on
// the PATH.
func repoRulesCommand(call string) string {
	return fmt.Sprintf("if command -v bot-sessions >/dev/null 2>&1; then bot-sessions %s; fi", call)
}

// OptInHooks returns the hooks that opt-in writes into the repository's
// settings: the approval hook on the run tool and one SessionStart hook for
// each rule call in calls.
func OptInHooks(calls []string) Hooks {
	h := Hooks{Tool: repoApprovalCommand}
	for _, call := range calls {
		h.Start = append(h.Start, repoRulesCommand(call))
	}
	return h
}

// owned reports whether a handler's command makes a bot-sessions call that
// identify lists.
func owned(identify func(command string) []string) func(map[string]any) bool {
	return func(handler map[string]any) bool {
		c, _ := handler["command"].(string)
		return len(identify(c)) > 0
	}
}

// OptIn returns .claude/settings.json with the opt-in hooks and .mcp.json
// with the bot-sessions MCP server, and keeps every other setting and server
// in the files.
func (Claude) OptIn(root string, calls []string, identify func(string) []string) ([]agent.File, error) {
	read := func(file string) ([]byte, error) {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return data, err
	}
	oldSettings, err := read(SettingsFile)
	if err != nil {
		return nil, err
	}
	oldServers, err := read(MCPFile)
	if err != nil {
		return nil, err
	}
	settings, settingsChanged, err := hookfile.Merge(SettingsFile, oldSettings, OptInHooks(calls).events(), owned(identify))
	if err != nil {
		return nil, err
	}
	servers, serversChanged, err := mergeServer(oldServers)
	if err != nil {
		return nil, err
	}
	return []agent.File{
		{Path: SettingsFile, Data: settings, Changed: settingsChanged},
		{Path: MCPFile, Data: servers, Changed: serversChanged},
	}, nil
}

// MCPFile is Claude Code's project MCP config, relative to the repository's
// root.
const MCPFile = ".mcp.json"

// projectServer is the bot-sessions MCP server in .mcp.json, which runs the
// bot-sessions on PATH.
var projectServer = map[string]any{"type": "stdio", "command": "bot-sessions", "args": []any{"approval", "serve"}}

// mergeServer returns old, the text of .mcp.json, with the bot-sessions
// server. A current server leaves old as it is.
func mergeServer(old []byte) (data []byte, changed bool, err error) {
	config := map[string]any{}
	if len(bytes.TrimSpace(old)) > 0 {
		if err := json.Unmarshal(old, &config); err != nil {
			return nil, false, fmt.Errorf("%s: %v", MCPFile, err)
		}
		if config == nil {
			return nil, false, fmt.Errorf("%s: the file holds null instead of an object", MCPFile)
		}
	}
	servers, ok := config["mcpServers"].(map[string]any)
	if config["mcpServers"] != nil && !ok {
		return nil, false, fmt.Errorf("%s: mcpServers isn't an object; fix it and run opt-in again", MCPFile)
	}
	if servers == nil {
		servers = map[string]any{}
	}
	if reflect.DeepEqual(servers[ServerName], projectServer) {
		return old, false, nil
	}
	servers[ServerName] = projectServer
	config["mcpServers"] = servers
	return hookfile.IndentJSON(config), true, nil
}

// OptedIn reports whether .claude/settings.json holds any bot-sessions hook,
// as hookfile.HasOwned reads it, or .mcp.json names the bot-sessions server.
func (Claude) OptedIn(root string, identify func(string) []string) bool {
	if hookfile.HasOwned(filepath.Join(root, filepath.FromSlash(SettingsFile)), owned(identify)) {
		return true
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(MCPFile)))
	var config struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	return err == nil && json.Unmarshal(data, &config) == nil && config.MCPServers[ServerName] != nil
}

// TrustSteps lists what the maintainer does before Claude Code starts the
// project's bot-sessions server. Claude Code runs the project's hooks
// without a step.
func (Claude) TrustSteps() string {
	return `Before Claude Code starts the bot-sessions MCP server:
  1. Approve the bot-sessions server from ` + MCPFile + ` when Claude Code asks at its next start, or in /mcp.
  2. Keep bot-sessions on PATH.`
}

// HelperPrograms names Claude Code, which starts the bot-sessions MCP
// server itself.
func (Claude) HelperPrograms() []string { return []string{Program} }

// SettingsFile is Claude Code's project settings file, relative to the
// repository's root.
const SettingsFile = ".claude/settings.json"

// Hooks lists the hook commands that bot-sessions puts in Claude Code's
// settings. An empty field leaves its hooks out.
type Hooks struct {
	// Tool runs before each call of the run tool.
	Tool string
	// Start runs when a session starts, one handler per command.
	Start []string
	// Stop runs when Claude Code is about to end its turn, one handler per
	// command.
	Stop []string
	// Prompt runs when the maintainer sends a message, one handler per
	// command.
	Prompt []string
}

func (h Hooks) empty() bool {
	return h.Tool == "" && len(h.Start) == 0 && len(h.Stop) == 0 && len(h.Prompt) == 0
}

// events returns h's hook groups, by event. The settings leave out ask rules,
// because Claude Code shows a matching rule in the prompt in place of the
// hook's text.
func (h Hooks) events() map[string][]any {
	hooks := map[string][]any{}
	if h.Tool != "" {
		hooks["PreToolUse"] = []any{map[string]any{"matcher": RunTool, "hooks": []any{requiredHandler(h.Tool)}}}
	}
	if len(h.Start) > 0 {
		var handlers []any
		for _, c := range h.Start {
			handlers = append(handlers, requiredHandler(c))
		}
		// The group lacks a matcher, so the hooks run again after /compact.
		hooks["SessionStart"] = []any{map[string]any{"hooks": handlers}}
	}
	for event, commands := range map[string][]string{"Stop": h.Stop, "UserPromptSubmit": h.Prompt} {
		if len(commands) == 0 {
			continue
		}
		var handlers []any
		for _, c := range commands {
			handlers = append(handlers, bashHandler(c))
		}
		hooks[event] = []any{map[string]any{"hooks": handlers}}
	}
	return hooks
}

func requiredHandler(command string) map[string]any {
	h := bashHandler(command)
	h["onFailure"] = "block"
	return h
}

func bashHandler(command string) map[string]any {
	return map[string]any{"type": "command", "command": command, "shell": "bash"}
}

// WithSettings adds --settings with h right after argv[0], or returns argv
// as it is when h is empty. Claude Code merges the hooks into every other
// settings level instead of replacing them. With the approval hook, the
// settings turn off a bot-sessions server in the repository's .mcp.json,
// because the session's own server runs.
func WithSettings(argv []string, h Hooks) []string {
	if h.empty() {
		return argv
	}
	settings := map[string]any{"hooks": h.events()}
	if h.Tool != "" {
		settings["disabledMcpjsonServers"] = []string{ServerName}
	}
	data, err := json.Marshal(settings)
	if err != nil {
		panic(err)
	}
	out := []string{argv[0], "--settings", string(data)}
	return append(out, argv[1:]...)
}

// ProjectSettings is the settings file that holds only h.
func ProjectSettings(h Hooks) []byte {
	return hookfile.IndentJSON(map[string]any{"hooks": h.events()})
}

// Only synchronous startup hooks can provide rules before the first turn.
func ProjectRules(dir string, calls func(command string) []string) map[string]bool {
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(SettingsFile)))
	if err != nil {
		return nil
	}
	var settings struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []any
		}
	}
	if json.Unmarshal(data, &settings) != nil {
		return nil
	}
	found := map[string]bool{}
	for _, g := range settings.Hooks["SessionStart"] {
		if g.Matcher != "" {
			continue
		}
		for _, h := range g.Hooks {
			m, _ := h.(map[string]any)
			if _, filtered := m["if"]; filtered || m["async"] == true || m["asyncRewake"] == true || m["type"] != "command" {
				continue
			}
			c, _ := m["command"].(string)
			for _, call := range calls(c) {
				found[call] = true
			}
		}
	}
	return found
}
