// Package hookfile merges hooks into a JSON file that lists hook groups by
// event, such as Claude Code's .claude/settings.json and Codex CLI's
// .codex/hooks.json. Each group holds a "hooks" list of handlers.
package hookfile

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
)

// Merge replaces the handlers that owned reports in old, the text of file,
// with events, which maps each event to its groups, and keeps everything
// else. An owned handler under an event that events lacks, such as one that
// an older bot-sessions wrote, is dropped. Empty old starts a new file.
// changed is false when old already holds events' groups. file names the
// file in errors.
func Merge(file string, old []byte, events map[string][]any, owned func(handler map[string]any) bool) (data []byte, changed bool, err error) {
	settings := map[string]any{}
	if len(bytes.TrimSpace(old)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(old))
		dec.UseNumber()
		if err := dec.Decode(&settings); err != nil {
			return nil, false, fmt.Errorf("%s: %v", file, err)
		}
		if settings == nil {
			return nil, false, fmt.Errorf("%s: the file holds null instead of an object", file)
		}
	}
	before, err := json.Marshal(settings)
	if err != nil {
		return nil, false, err
	}
	hooks, err := object(file, settings, "hooks")
	if err != nil {
		return nil, false, err
	}
	isOwned := func(handler any) bool {
		m, ok := handler.(map[string]any)
		return ok && owned(m)
	}
	// current stays true while every event's owned groups match the wanted
	// ones, wherever they sit among the repository's own groups.
	current := true
	names := map[string]bool{}
	for event := range hooks {
		names[event] = true
	}
	for event := range events {
		names[event] = true
	}
	for event := range names {
		groups, wanted := events[event]
		if _, isList := hooks[event].([]any); !wanted && !isList {
			continue
		}
		existing, err := array(file, hooks, event, "hooks.")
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
		hooks[event] = append(keptGroups, groups...)
		if !wanted && len(ownedGroups) == 0 {
			// The event holds only the repository's own hooks, which stay
			// as they are.
			hooks[event] = existing
			continue
		}
		if !wanted && len(keptGroups) == 0 {
			delete(hooks, event)
		}
		got, err := json.Marshal(ownedGroups)
		if err != nil {
			return nil, false, err
		}
		want, err := json.Marshal(groups)
		if err != nil {
			return nil, false, err
		}
		current = current && SameJSON(got, want)
	}
	after, err := json.Marshal(settings)
	if err != nil {
		return nil, false, err
	}
	if len(bytes.TrimSpace(old)) > 0 && (current || SameJSON(before, after)) {
		return old, false, nil
	}
	return IndentJSON(settings), true, nil
}

// IndentJSON keeps > and & as they are, because people read the hook
// commands.
func IndentJSON(v any) []byte {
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
func object(file string, parent map[string]any, key string) (map[string]any, error) {
	v, ok := parent[key]
	if !ok || v == nil {
		m := map[string]any{}
		parent[key] = m
		return m, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: %s is %T instead of an object", file, key, v)
	}
	return m, nil
}

func array(file string, parent map[string]any, key, prefix string) ([]any, error) {
	v, ok := parent[key]
	if !ok || v == nil {
		return nil, nil
	}
	a, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s: %s%s is %T instead of a list", file, prefix, key, v)
	}
	return a, nil
}

// SameJSON reports whether a and b hold the same JSON value.
func SameJSON(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// HasOwned reports whether the file at path holds a handler that owned
// reports. A missing or unreadable file yields false. When the file fails
// to parse, owned gets one handler whose command is the file's whole text,
// so a broken file that names a hook still counts.
func HasOwned(path string, owned func(handler map[string]any) bool) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var settings struct {
		Hooks map[string]any `json:"hooks"`
	}
	if json.Unmarshal(data, &settings) != nil {
		return owned(map[string]any{"command": string(data)})
	}
	for _, groups := range settings.Hooks {
		gs, _ := groups.([]any)
		for _, g := range gs {
			gm, _ := g.(map[string]any)
			hs, _ := gm["hooks"].([]any)
			for _, h := range hs {
				if m, ok := h.(map[string]any); ok && owned(m) {
					return true
				}
			}
		}
	}
	return false
}
