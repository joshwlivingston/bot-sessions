package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
)

// claudeSettingsFile is Claude Code's project settings file. A repository
// opts in by committing the guard and SessionStart hooks in it.
const claudeSettingsFile = ".claude/settings.json"

// repoGuardCommand runs guard when bot-sessions is on the PATH. Without it,
// the hook does nothing, so people who lack bot-sessions can still work in
// an opted-in repository.
const repoGuardCommand = "if command -v bot-sessions >/dev/null 2>&1; then bot-sessions guard; fi"

// repoRulesCommand runs call, one of rulesCalls, when bot-sessions is on
// the PATH.
func repoRulesCommand(call string) string {
	return fmt.Sprintf("if command -v bot-sessions >/dev/null 2>&1; then bot-sessions %s; fi", call)
}

// rulesCalls lists the bot-sessions arguments that print the rules, in the
// order sessions receive them: each built-in topic, then each slot for an
// added topic.
func rulesCalls() []string {
	var calls []string
	for _, topic := range ruleTopics {
		calls = append(calls, "rules "+topic)
	}
	for n := 1; n <= addedSlots; n++ {
		calls = append(calls, fmt.Sprintf("rules added %d", n))
	}
	return calls
}

// optInSettings returns the hooks that bot-sessions opt-in writes into the
// repository's settings: the guard hooks and one SessionStart hook per
// rules call.
func optInSettings() map[string]any {
	settings := managedSettings(repoGuardCommand)
	var commands []string
	for _, call := range rulesCalls() {
		commands = append(commands, repoRulesCommand(call))
	}
	settings["hooks"].(map[string]any)["SessionStart"] = rulesHooks(commands)
	return settings
}

// managedSettings returns the guard hooks, whose handlers run command. The
// check adds no ask rules, because Claude Code shows a matching rule in the
// prompt in place of guard's text.
func managedSettings(command string) map[string]any {
	// The hooks run on every shell command, because an if filter misses
	// forms that guard reads, such as git -C dir push and bash -c "gh ...".
	handlers := func() []any {
		return []any{map[string]any{"type": "command", "command": command, "shell": "bash"}}
	}
	return map[string]any{
		"hooks": map[string]any{
			"PreToolUse":           []any{map[string]any{"matcher": guardMatchers["PreToolUse"], "hooks": handlers()}},
			"PreSkillShellCommand": []any{map[string]any{"matcher": guardMatchers["PreSkillShellCommand"], "hooks": handlers()}},
		},
	}
}

// guardMatchers names the tools whose commands guard reads, by hook event.
var guardMatchers = map[string]string{
	"PreToolUse":           "Bash|PowerShell|Monitor",
	"PreSkillShellCommand": "Bash|PowerShell",
}

// rulesHooks returns one SessionStart group with one handler per command.
// The group has no matcher, so the rules come back after /compact as well.
func rulesHooks(commands []string) []any {
	var handlers []any
	for _, c := range commands {
		handlers = append(handlers, map[string]any{"type": "command", "command": c, "shell": "bash"})
	}
	return []any{map[string]any{"hooks": handlers}}
}

// repoHooks reports whether dir's .claude/settings.json runs guard on every
// shell command, and which of rulesCalls it runs. The repository's hooks
// run only the bot-sessions on the PATH. guard is false when that is a
// different build, because a second guard run costs little. rules holds a
// call with any build, because rules printed twice fill the context twice.
// Git Bash puts its own folders first, so a different build there can still
// run in place of self.
func repoHooks(dir, self string) (guard bool, rules map[string]bool) {
	rules = map[string]bool{}
	onPath, err := lookPath("bot-sessions")
	if err != nil {
		return false, rules
	}
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(claudeSettingsFile)))
	if err != nil {
		return false, rules
	}
	var settings struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []any
		}
	}
	if json.Unmarshal(data, &settings) != nil {
		return false, rules
	}
	// calls lists the managed calls that event's groups run, such as
	// "guard" and "rules tests", for groups whose matcher is matcher.
	calls := func(event, matcher string) map[string]bool {
		found := map[string]bool{}
		for _, g := range settings.Hooks[event] {
			if g.Matcher != matcher {
				continue
			}
			for _, h := range g.Hooks {
				m, _ := h.(map[string]any)
				// An if filter skips commands that guard reads.
				if _, filtered := m["if"]; filtered {
					continue
				}
				c, _ := m["command"].(string)
				for _, call := range managedCall.FindAllStringSubmatch(c, -1) {
					found[strings.Join(strings.Fields(call[2]), " ")] = true
				}
			}
		}
		return found
	}
	guard = samePrograms(onPath, self)
	for event, matcher := range guardMatchers {
		guard = guard && calls(event, matcher)["guard"]
	}
	started := calls("SessionStart", "")
	for _, call := range rulesCalls() {
		if started[call] {
			rules[call] = true
		}
	}
	return guard, rules
}

// samePrograms reports whether onPath and self name the same file.
func samePrograms(onPath, self string) bool {
	if samePath(onPath, self) {
		return true
	}
	a, errA := os.Stat(onPath)
	b, errB := os.Stat(self)
	return errA == nil && errB == nil && os.SameFile(a, b)
}

// managedCall matches bot-sessions guard, bot-sessions rules TOPIC and
// bot-sessions rules added N, with bot-sessions named by any path and quoted
// or bare.
var managedCall = regexp.MustCompile(`bot-sessions(\.exe)?["']?\s+(guard\b|rules\b(\s+added\s+\d+\b|\s+[\w-]+)?)`)

// isManagedHandler reports whether a hook handler runs bot-sessions guard
// or bot-sessions rules, in any version of the command.
func isManagedHandler(h any) bool {
	m, ok := h.(map[string]any)
	if !ok {
		return false
	}
	c, _ := m["command"].(string)
	return managedCall.MatchString(c)
}

// mergeClaudeSettings replaces the bot-sessions hooks in old, the settings
// file's text, with the ones from optInSettings and keeps everything else.
// Empty old starts a new file. changed is false when old already holds the
// current hooks.
func mergeClaudeSettings(old []byte) (data []byte, changed bool, err error) {
	settings := map[string]any{}
	if len(bytes.TrimSpace(old)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(old))
		dec.UseNumber()
		if err := dec.Decode(&settings); err != nil {
			return nil, false, fmt.Errorf("%s: %v", claudeSettingsFile, err)
		}
		if settings == nil {
			return nil, false, fmt.Errorf("%s: the file holds null instead of an object", claudeSettingsFile)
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
	// current stays true while every event's bot-sessions groups match the
	// wanted ones, wherever they sit among the repository's own groups.
	current := true
	for event, groups := range optInSettings()["hooks"].(map[string]any) {
		existing, err := array(hooks, event, "hooks.")
		if err != nil {
			return nil, false, err
		}
		var keptGroups []any
		var managedGroups []json.RawMessage
		for _, g := range existing {
			gm, ok := g.(map[string]any)
			if !ok {
				keptGroups = append(keptGroups, g)
				continue
			}
			hs, _ := gm["hooks"].([]any)
			var keptHandlers []any
			for _, h := range hs {
				if !isManagedHandler(h) {
					keptHandlers = append(keptHandlers, h)
				}
			}
			if len(keptHandlers) != len(hs) {
				data, err := json.Marshal(g)
				if err != nil {
					return nil, false, err
				}
				managedGroups = append(managedGroups, data)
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
		got, err := json.Marshal(managedGroups)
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
		return nil, fmt.Errorf("%s: %s is %T instead of an object", claudeSettingsFile, key, v)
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
		return nil, fmt.Errorf("%s: %s%s is %T instead of a list", claudeSettingsFile, prefix, key, v)
	}
	return a, nil
}

func sameJSON(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// hasManagedHooks reports whether root's .claude/settings.json holds any
// bot-sessions hook, which marks the repository as opted in. A missing or
// unreadable file counts as not opted in. The hooks can be outdated,
// because doctor reports that.
func hasManagedHooks(root string) bool {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(claudeSettingsFile)))
	if err != nil {
		return false
	}
	var settings struct {
		Hooks map[string]any `json:"hooks"`
	}
	if json.Unmarshal(data, &settings) != nil {
		// A broken file that names the hooks still counts, so doctor
		// reports the parse error instead of start asking again.
		return managedCall.Match(data)
	}
	for _, groups := range settings.Hooks {
		gs, _ := groups.([]any)
		for _, g := range gs {
			gm, _ := g.(map[string]any)
			hs, _ := gm["hooks"].([]any)
			for _, h := range hs {
				if isManagedHandler(h) {
					return true
				}
			}
		}
	}
	return false
}
