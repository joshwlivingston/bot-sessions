package codex

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

// RuleHash identifies the text that the rules hook loads.
func RuleHash(text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
}

// SessionStartOutput is the output of a SessionStart hook that adds text to
// the session's context.
func SessionStartOutput(text string) map[string]any {
	return map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "SessionStart", "additionalContext": text}}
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

// RunTool is the matcher of the approval server name's run tool in a hook.
func RunTool(name string) string {
	// The npm shim passes arguments through cmd.exe, which drops ^.
	return `\Amcp__` + name + `__run\z`
}

// approvalHandlers returns the hook that sends each call of the approval
// server name's run tool to the server's check tool. With block, a failed check blocks the call.
func approvalHandlers(name string, block bool) []handler {
	input := []field{{"input", "${tool_input}"}}
	fields := []field{{"type", "mcp_tool"}, {"server", name}, {"tool", "check"}, {"input", input}}
	if block {
		fields = append(fields, field{"onFailure", "block"})
	}
	return []handler{{"PreToolUse", RunTool(name), fields}}
}

func approvalHooks(name string) []RequiredHook {
	var hooks []RequiredHook
	for _, h := range approvalHandlers(name, true) {
		hooks = append(hooks, RequiredHook{Event: h.event, Matcher: h.matcher, Server: name, Tool: "check", Definition: tomlValue(h.fields)})
	}
	return hooks
}
