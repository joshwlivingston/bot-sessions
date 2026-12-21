package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// Settings adds the session's hooks to l.Argv. The wrapper adds them after
// wt and tmux have parsed the arguments. Repository rules can run once, but
// approval must use this executable.
func (Claude) Settings(l agent.Launch) ([]string, func(), error) {
	program := HookProgram(l.Self)
	h := Hooks{Shell: program + " approval"}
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
	if _, ok := l.Step.(session.Setup); ok {
		// --disallowedTools takes every word up to the next flag, so it goes
		// before --settings instead of before the prompt.
		argv = slices.Insert(argv, 1, setupDeniedTools...)
	}
	return argv, func() {}, nil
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

// OptIn reports true, because Claude Code reads the hooks that opt-in
// writes to the repository's settings.
func (Claude) OptIn() bool { return true }

// HelperPrograms is empty, because Claude Code asks through its own hook.
func (Claude) HelperPrograms() []string { return nil }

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
	// Stop runs when Claude Code is about to end its turn, one handler per
	// command.
	Stop []string
	// Prompt runs when the maintainer sends a message, one handler per
	// command.
	Prompt []string
}

func (h Hooks) empty() bool {
	return h.Shell == "" && len(h.Start) == 0 && len(h.Stop) == 0 && len(h.Prompt) == 0
}

// shellMatchers names the shell tools, by hook event.
var shellMatchers = map[string]string{
	"PreToolUse":           "Bash|PowerShell|Monitor",
	"PreSkillShellCommand": "Bash|PowerShell",
}

// events returns h's hook groups, by event. The settings leave out ask rules,
// because Claude Code shows a matching rule in the prompt in place of the
// hook's text.
func (h Hooks) events() map[string]any {
	hooks := map[string]any{}
	if h.Shell != "" {
		// The hooks run on every shell command, because an if filter misses
		// forms that the approval hook reads, such as git -C dir push and bash -c "gh ...".
		for event, matcher := range shellMatchers {
			hooks[event] = []any{map[string]any{"matcher": matcher, "hooks": []any{requiredHandler(h.Shell)}}}
		}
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

// MergeProjectSettings replaces the hooks that owned reports in old, the
// settings file's text, with h's hooks and keeps everything else. owned gets
// each handler's command. Empty old starts a new file. changed is false when
// old already holds h's hooks.
func MergeProjectSettings(old []byte, h Hooks, owned func(command string) bool) (data []byte, changed bool, err error) {
	settings := map[string]any{}
	if len(bytes.TrimSpace(old)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(old))
		dec.UseNumber()
		if err := dec.Decode(&settings); err != nil {
			return nil, false, fmt.Errorf("%s: %v", SettingsFile, err)
		}
		if settings == nil {
			return nil, false, fmt.Errorf("%s: the file holds null instead of an object", SettingsFile)
		}
	}
	before, err := json.Marshal(settings)
	if err != nil {
		return nil, false, err
	}
	hooks, err := object(settings, "hooks")
	if err != nil {
		return nil, false, err
	}
	isOwned := func(handler any) bool {
		m, ok := handler.(map[string]any)
		if !ok {
			return false
		}
		c, _ := m["command"].(string)
		return owned(c)
	}
	// current stays true while every event's owned groups match the wanted
	// ones, wherever they sit among the repository's own groups.
	current := true
	for event, groups := range h.events() {
		existing, err := array(hooks, event, "hooks.")
		if err != nil {
			return nil, false, err
		}
		var keptGroups []any
		var ownedGroups []json.RawMessage
		for _, g := range existing {
			gm, ok := g.(map[string]any)
			if !ok {
				keptGroups = append(keptGroups, g)
				continue
			}
			hs, _ := gm["hooks"].([]any)
			var keptHandlers []any
			for _, handler := range hs {
				if !isOwned(handler) {
					keptHandlers = append(keptHandlers, handler)
				}
			}
			if len(keptHandlers) != len(hs) {
				data, err := json.Marshal(g)
				if err != nil {
					return nil, false, err
				}
				ownedGroups = append(ownedGroups, data)
			}
			if len(keptHandlers) == 0 && len(hs) > 0 {
				continue
			}
			if len(keptHandlers) != len(hs) {
				gm["hooks"] = keptHandlers
			}
			keptGroups = append(keptGroups, gm)
		}
		hooks[event] = append(keptGroups, groups.([]any)...)
		got, err := json.Marshal(ownedGroups)
		if err != nil {
			return nil, false, err
		}
		want, err := json.Marshal(groups)
		if err != nil {
			return nil, false, err
		}
		current = current && sameJSON(got, want)
	}
	after, err := json.Marshal(settings)
	if err != nil {
		return nil, false, err
	}
	if len(bytes.TrimSpace(old)) > 0 && (current || sameJSON(before, after)) {
		return old, false, nil
	}
	return indentJSON(settings), true, nil
}

// object returns parent[key] as an object, adding an empty one when it is
// missing.
func object(parent map[string]any, key string) (map[string]any, error) {
	v, ok := parent[key]
	if !ok || v == nil {
		m := map[string]any{}
		parent[key] = m
		return m, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: %s is %T instead of an object", SettingsFile, key, v)
	}
	return m, nil
}

func array(parent map[string]any, key, prefix string) ([]any, error) {
	v, ok := parent[key]
	if !ok || v == nil {
		return nil, nil
	}
	a, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s: %s%s is %T instead of a list", SettingsFile, prefix, key, v)
	}
	return a, nil
}

func sameJSON(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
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

// ProjectHooksMatch reports whether dir's settings file holds a handler
// whose command match reports. A missing or unreadable file yields false.
// When the file fails to parse, match gets the file's whole text, so a
// broken file that names a hook still counts.
func ProjectHooksMatch(dir string, match func(command string) bool) bool {
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(SettingsFile)))
	if err != nil {
		return false
	}
	var settings struct {
		Hooks map[string]any `json:"hooks"`
	}
	if json.Unmarshal(data, &settings) != nil {
		return match(string(data))
	}
	for _, groups := range settings.Hooks {
		gs, _ := groups.([]any)
		for _, g := range gs {
			gm, _ := g.(map[string]any)
			hs, _ := gm["hooks"].([]any)
			for _, h := range hs {
				m, ok := h.(map[string]any)
				if !ok {
					continue
				}
				if c, _ := m["command"].(string); match(c) {
					return true
				}
			}
		}
	}
	return false
}
