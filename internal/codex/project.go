package codex

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/hookfile"
)

// The project files that opt-in writes, relative to the repository's root.
const (
	ConfigFile = ".codex/config.toml"
	HooksFile  = ".codex/hooks.json"
)

// ServerName is the approval server's name in the project's config.
const ServerName = "bot_sessions"

// serverTable is the approval server in the project's config. The server
// stays optional, so a contributor without bot-sessions can still open
// Codex. The model sees its run tool, whose own form is the only approval,
// so Codex runs the server's tools without its prompt.
const serverTable = `[mcp_servers.` + ServerName + `]
command = "bot-sessions"
args = ["approval", "serve"]
startup_readiness = "connection"
default_tools_approval_mode = "approve"
`

// projectRulesCommand runs call, such as "rules tests", when bot-sessions is
// on the PATH, in sh and in PowerShell.
func projectRulesCommand(call string) (sh, powershell string) {
	return fmt.Sprintf("if command -v bot-sessions >/dev/null 2>&1; then bot-sessions %s; fi", call),
		fmt.Sprintf("if (Get-Command bot-sessions -ErrorAction SilentlyContinue) { bot-sessions %s }", call)
}

// projectHooks returns the hooks that opt-in writes into hooks.json, by
// event: the approval hook on the project's run tool, and one SessionStart
// hook for each rule call in calls. A failed check lets the call reach the
// run tool, whose form still asks.
func projectHooks(calls []string) map[string][]any {
	events := map[string][]any{}
	for _, h := range approvalHandlers(ServerName, false) {
		group := map[string]any{"hooks": []any{jsonValue(h.fields)}}
		if h.matcher != "" {
			group["matcher"] = h.matcher
		}
		events[h.event] = append(events[h.event], group)
	}
	var rules []any
	for _, call := range calls {
		sh, ps := projectRulesCommand(call)
		rules = append(rules, map[string]any{"type": "command", "command": sh, "commandWindows": ps, "additionalContextLimit": 0})
	}
	if len(rules) > 0 {
		events["SessionStart"] = []any{map[string]any{"hooks": rules}}
	}
	return events
}

// ownedHandler reports whether a hooks.json handler is one that opt-in
// writes: a call to the project's approval server, or a command that makes
// a bot-sessions call that identify lists.
func ownedHandler(identify func(string) []string) func(map[string]any) bool {
	return func(h map[string]any) bool {
		if h["type"] == "mcp_tool" && h["server"] == ServerName {
			return true
		}
		for _, key := range []string{"command", "commandWindows"} {
			if c, _ := h[key].(string); len(identify(c)) > 0 {
				return true
			}
		}
		return false
	}
}

// OptIn returns .codex/config.toml with the approval server and
// .codex/hooks.json with the approval and rule hooks. Every other setting
// and hook in the files stays as it is.
func (Codex) OptIn(root string, calls []string, identify func(string) []string) ([]agent.File, error) {
	read := func(file string) ([]byte, error) {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return data, err
	}
	oldConfig, err := read(ConfigFile)
	if err != nil {
		return nil, err
	}
	oldHooks, err := read(HooksFile)
	if err != nil {
		return nil, err
	}
	config, configChanged, err := mergeServer(oldConfig)
	if err != nil {
		return nil, err
	}
	hooks, hooksChanged, err := hookfile.Merge(HooksFile, oldHooks, projectHooks(calls), ownedHandler(identify))
	if err != nil {
		return nil, err
	}
	return []agent.File{
		{Path: ConfigFile, Data: config, Changed: configChanged},
		{Path: HooksFile, Data: hooks, Changed: hooksChanged},
	}, nil
}

// OptedIn reports whether .codex/hooks.json holds any bot-sessions hook, as
// hookfile.HasOwned reads it.
func (Codex) OptedIn(root string, identify func(string) []string) bool {
	return hookfile.HasOwned(filepath.Join(root, filepath.FromSlash(HooksFile)), ownedHandler(identify))
}

// TrustSteps lists what the maintainer does before Codex runs the project's
// hooks.
func (Codex) TrustSteps() string {
	return `Before Codex runs these hooks:
  1. Trust this project in Codex.
  2. Open /hooks in Codex and trust each bot-sessions hook. Trust them again after each change to ` + HooksFile + `.
  3. Keep bot-sessions on PATH.`
}

// serverHeader matches the approval server's table header and the headers of
// its subtables, such as [mcp_servers.bot_sessions.env].
var serverHeader = regexp.MustCompile(`^\s*\[\s*mcp_servers\s*\.\s*` + ServerName + `\s*(\.[^\]]*)?\]\s*(#.*)?$`)

// tableHeader matches any table header or array of tables header.
var tableHeader = regexp.MustCompile(`^\s*\[`)

// mergeServer returns old, the text of config.toml, with the approval
// server's table. A current table leaves old as it is, a missing table is
// appended, and an outdated table is replaced. Every other line stays as
// it is.
func mergeServer(old []byte) (data []byte, changed bool, err error) {
	var want, have map[string]any
	if _, err := toml.Decode(serverTable, &want); err != nil {
		panic(err)
	}
	if _, err := toml.Decode(string(old), &have); err != nil {
		return nil, false, fmt.Errorf("%s: %v", ConfigFile, err)
	}
	server := func(m map[string]any) any {
		servers, _ := m["mcp_servers"].(map[string]any)
		return servers[ServerName]
	}
	current := server(have)
	unmerged := fmt.Errorf("%s: couldn't add the [mcp_servers.%s] table; write each MCP server in the file as its own [mcp_servers.<name>] table and run opt-in again", ConfigFile, ServerName)
	switch {
	case reflect.DeepEqual(current, server(want)):
		return old, false, nil
	case inlineServers(string(old)):
		return nil, false, unmerged
	case current == nil:
		text := string(old)
		if text != "" {
			text = strings.TrimRight(text, "\n") + "\n\n"
		}
		data = []byte(text + serverTable)
	default:
		data, err = replaceServer(old)
		if err != nil {
			return nil, false, err
		}
	}
	var got map[string]any
	if _, err := toml.Decode(string(data), &got); err != nil || !reflect.DeepEqual(server(got), server(want)) {
		return nil, false, unmerged
	}
	return data, true, nil
}

// inlineServersKey matches a line that sets mcp_servers to a value, such as
// an inline table.
var inlineServersKey = regexp.MustCompile(`^\s*mcp_servers\s*=`)

// inlineServers reports whether the root table of text, before its first
// table header, sets mcp_servers to an inline table. Codex refuses to add a
// [mcp_servers.<name>] table to it, though the TOML library accepts it.
func inlineServers(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if tableHeader.MatchString(line) {
			return false
		}
		if inlineServersKey.MatchString(line) {
			return true
		}
	}
	return false
}

// replaceServer replaces the approval server's table, and its subtables,
// in old with serverTable at the first table's place.
func replaceServer(old []byte) ([]byte, error) {
	lines := strings.SplitAfter(string(old), "\n")
	var out []string
	found, inside := false, false
	for _, line := range lines {
		trimmed := strings.TrimRight(line, "\r\n")
		switch {
		case serverHeader.MatchString(trimmed):
			if !found {
				out = append(out, serverTable)
			}
			found, inside = true, true
			continue
		case tableHeader.MatchString(trimmed):
			inside = false
		}
		// Blank lines and comments stay, because a comment above the next
		// table belongs to it.
		if s := strings.TrimSpace(trimmed); !inside || s == "" || strings.HasPrefix(s, "#") {
			out = append(out, line)
		}
	}
	if !found {
		return nil, fmt.Errorf("%s defines mcp_servers.%s outside a [mcp_servers.%s] table; remove mcp_servers.%s from the file and run opt-in again", ConfigFile, ServerName, ServerName, ServerName)
	}
	return []byte(strings.Join(out, "")), nil
}
