package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
)

// claudeSettingsFile is Claude Code's project settings file, which holds the
// GitHub check.
const claudeSettingsFile = ".claude/settings.json"

// repoGuardCommand runs guard when bot-sessions is on the PATH and does
// nothing otherwise. The ask rules keep prompting without it.
const repoGuardCommand = "if command -v bot-sessions >/dev/null 2>&1; then bot-sessions guard; fi"

// githubWrites are the gh and git commands that always ask, even when
// bot-sessions is missing. Each becomes a Bash and a PowerShell ask rule.
// Bash rules also cover the Monitor tool.
var githubWrites = func() []string {
	w := []string{
		"gh issue create *", "gh issue edit *", "gh issue comment *", "gh issue close *",
		"gh issue reopen *", "gh issue delete *", "gh issue transfer *",
		"gh pr create *", "gh pr edit *", "gh pr comment *", "gh pr merge *",
		"gh pr close *", "gh pr reopen *", "gh pr review *",
		"gh label create *",
		"gh release create *", "gh release edit *", "gh release delete *",
		"gh repo create *", "gh repo edit *", "gh repo delete *",
	}
	for _, m := range []string{"POST", "PATCH", "PUT", "DELETE"} {
		w = append(w, "gh api *-X "+m+"*", "gh api *-X"+m+"*", "gh api *--method "+m+"*", "gh api *--method="+m+"*")
	}
	w = append(w,
		"gh api -f*", "gh api * -f*", "gh api -F*", "gh api * -F*",
		"gh api *--field*", "gh api *--raw-field*", "gh api *--input*",
		// A * also matches spaces. Narrow suffixes keep most commit messages
		// that mention push from matching. A push to a remote other than
		// origin asks only through guard.
		"git push", "git push *", "git -C * push", "git -C * push -*", "git -C * push origin*",
	)
	return w
}()

func githubAskRules() []any {
	var rules []any
	for _, tool := range []string{"Bash", "PowerShell"} {
		for _, w := range githubWrites {
			rules = append(rules, tool+"("+w+")")
		}
	}
	return rules
}

// managedSettings returns the ask rules and the guard hooks, whose handlers
// run command.
func managedSettings(command string) map[string]any {
	// The hooks run on every shell command, because an if filter misses
	// forms that guard reads, such as git -C dir push and bash -c "gh ...".
	handlers := func() []any {
		return []any{map[string]any{"type": "command", "command": command, "shell": "bash"}}
	}
	return map[string]any{
		"permissions": map[string]any{"ask": githubAskRules()},
		"hooks": map[string]any{
			"PreToolUse":           []any{map[string]any{"matcher": "Bash|PowerShell|Monitor", "hooks": handlers()}},
			"PreSkillShellCommand": []any{map[string]any{"matcher": "Bash|PowerShell", "hooks": handlers()}},
		},
	}
}

// isGuardHandler reports whether a hook handler runs bot-sessions guard, in
// any version of the command.
func isGuardHandler(h any) bool {
	m, ok := h.(map[string]any)
	if !ok {
		return false
	}
	c, _ := m["command"].(string)
	return guardCall.MatchString(c)
}

// guardCall matches bot-sessions guard, with bot-sessions named by any path
// and quoted or bare.
var guardCall = regexp.MustCompile(`bot-sessions(\.exe)?["']?\s+guard\b`)

// mergeClaudeSettings replaces the managed rules and hooks in old, the
// settings file's text, with the current ones and keeps everything else.
// Empty old starts a new file. changed is false when old already holds the
// current check.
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
	managed := managedSettings(repoGuardCommand)

	perms, err := object(settings, "permissions")
	if err != nil {
		return nil, false, err
	}
	asks, err := array(perms, "ask", "permissions.")
	if err != nil {
		return nil, false, err
	}
	rules := githubAskRules()
	kept := asks[:0:0]
	for _, r := range asks {
		if !containsValue(rules, r) {
			kept = append(kept, r)
		}
	}
	perms["ask"] = append(kept, rules...)

	hooks, err := object(settings, "hooks")
	if err != nil {
		return nil, false, err
	}
	for event, groups := range managed["hooks"].(map[string]any) {
		existing, err := array(hooks, event, "hooks.")
		if err != nil {
			return nil, false, err
		}
		var keptGroups []any
		for _, g := range existing {
			gm, ok := g.(map[string]any)
			if !ok {
				keptGroups = append(keptGroups, g)
				continue
			}
			hs, _ := gm["hooks"].([]any)
			var keptHandlers []any
			for _, h := range hs {
				if !isGuardHandler(h) {
					keptHandlers = append(keptHandlers, h)
				}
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
	}

	after, err := json.Marshal(settings)
	if err != nil {
		return nil, false, err
	}
	if len(bytes.TrimSpace(old)) > 0 && sameJSON(before, after) {
		return old, false, nil
	}
	return indentJSON(settings), true, nil
}

// indentJSON keeps > and & as they are, because the hook command is read
// by people.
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

func containsValue(list []any, v any) bool {
	for _, x := range list {
		if reflect.DeepEqual(x, v) {
			return true
		}
	}
	return false
}

func sameJSON(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// claudeSettingsWrite returns the write that adds the GitHub check to root's
// .claude/settings.json, or nil when the file already holds it.
func claudeSettingsWrite(root string) (*fileWrite, error) {
	old, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(claudeSettingsFile)))
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	data, changed, err := mergeClaudeSettings(old)
	if err != nil {
		return nil, err
	}
	if exists && !changed {
		return nil, nil
	}
	return &fileWrite{name: claudeSettingsFile, data: data, create: !exists, verb: "added the GitHub check to"}, nil
}
