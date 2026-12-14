package claude

import (
	"bytes"
	"encoding/json"
)

// SettingsFile is Claude Code's project settings file, relative to the
// repository's root.
const SettingsFile = ".claude/settings.json"

// Hooks lists the hook commands that bot-sessions puts in Claude Code's
// settings. An empty field leaves its hooks out.
type Hooks struct {
	// Shell runs before each command of the shell tools.
	Shell string
	// Start runs when a session starts, one handler per command.
	Start []string
	// Stop runs when Claude Code is about to end its turn.
	Stop string
}

func (h Hooks) empty() bool {
	return h.Shell == "" && len(h.Start) == 0 && h.Stop == ""
}

// shellMatchers names the shell tools, by hook event.
var shellMatchers = map[string]string{
	"PreToolUse":           "Bash|PowerShell|Monitor",
	"PreSkillShellCommand": "Bash|PowerShell",
}

// events returns h's hook groups, by event. The settings add no ask rules,
// because Claude Code shows a matching rule in the prompt in place of the
// hook's text.
func (h Hooks) events() map[string]any {
	hooks := map[string]any{}
	if h.Shell != "" {
		// The hooks run on every shell command, because an if filter misses
		// forms that guard reads, such as git -C dir push and bash -c "gh ...".
		for event, matcher := range shellMatchers {
			hooks[event] = []any{map[string]any{"matcher": matcher, "hooks": []any{bashHandler(h.Shell)}}}
		}
	}
	if len(h.Start) > 0 {
		var handlers []any
		for _, c := range h.Start {
			handlers = append(handlers, bashHandler(c))
		}
		// The group has no matcher, so the hooks run again after /compact.
		hooks["SessionStart"] = []any{map[string]any{"hooks": handlers}}
	}
	if h.Stop != "" {
		hooks["Stop"] = []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": h.Stop}},
		}}
	}
	return hooks
}

func bashHandler(command string) map[string]any {
	return map[string]any{"type": "command", "command": command, "shell": "bash"}
}

// WithSettings adds --settings with h right after argv[0], or returns argv
// as it is when h is empty. The settings hold only hooks, which Claude Code
// merges into every other settings level instead of replacing them.
func WithSettings(argv []string, h Hooks) []string {
	if h.empty() {
		return argv
	}
	data, err := json.Marshal(map[string]any{"hooks": h.events()})
	if err != nil {
		panic(err)
	}
	out := []string{argv[0], "--settings", string(data)}
	return append(out, argv[1:]...)
}

// ProjectSettings is the settings file that holds only h.
func ProjectSettings(h Hooks) []byte {
	return indentJSON(map[string]any{"hooks": h.events()})
}

// indentJSON keeps > and & as they are, because people read the hook
// commands.
func indentJSON(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		panic(err)
	}
	return b.Bytes()
}
