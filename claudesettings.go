package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// claudeSettingsFile is Claude Code's project settings file. Older versions
// wrote the guard and SessionStart hooks into it.
const claudeSettingsFile = ".claude/settings.json"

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

// rulesHooks returns one SessionStart group whose handlers run command(n)
// for each part n of the shared rules. The group has no matcher, so the
// rules come back after /compact as well.
func rulesHooks(command func(n int) string) []any {
	var handlers []any
	for i := range ruleParts() {
		handlers = append(handlers, map[string]any{"type": "command", "command": command(i + 1), "shell": "bash"})
	}
	return []any{map[string]any{"hooks": handlers}}
}

// repoHooks reports whether dir's .claude/settings.json runs guard on every
// shell command, and rules for every part of the shared rules. The
// repository's hooks run only the bot-sessions on the PATH. guard is false
// when that is a different build, because a second guard run costs little.
// rules stays true with any build, because rules printed twice fill the
// context twice. Git Bash puts its own folders first, so a different build
// there can still run in place of self.
func repoHooks(dir, self string) (guard, rules bool) {
	onPath, err := lookPath("bot-sessions")
	if err != nil {
		return false, false
	}
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(claudeSettingsFile)))
	if err != nil {
		return false, false
	}
	var settings struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []any
		}
	}
	if json.Unmarshal(data, &settings) != nil {
		return false, false
	}
	// calls lists the managed calls that event's groups run, such as
	// "guard" and "rules 2", for groups whose matcher is matcher.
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
	rules = true
	started := calls("SessionStart", "")
	for i := range ruleParts() {
		rules = rules && started["rules "+strconv.Itoa(i+1)]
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

// managedCall matches bot-sessions guard and bot-sessions rules, with
// bot-sessions named by any path and quoted or bare.
var managedCall = regexp.MustCompile(`bot-sessions(\.exe)?["']?\s+(guard\b|rules\b(\s+\d+\b)?)`)
