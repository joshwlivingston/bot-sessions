package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/hookfile"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// Settings adds the session's hooks to l.Argv. The wrapper adds them after
// wt and tmux have parsed the arguments. Repository rules can run once, but
// approval must use this executable.
func (Claude) Settings(l agent.Launch) ([]string, error) {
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
	return argv, nil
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
	return hookfile.IndentJSON(map[string]any{"hooks": h.events()})
}

// MergeProjectSettings replaces the hooks that owned reports in old, the
// settings file's text, with h's hooks and keeps everything else. owned gets
// each handler's command.
func MergeProjectSettings(old []byte, h Hooks, owned func(command string) bool) (data []byte, changed bool, err error) {
	return hookfile.Merge(SettingsFile, old, h.events(), commandOwned(owned))
}

func commandOwned(owned func(command string) bool) func(map[string]any) bool {
	return func(handler map[string]any) bool {
		c, _ := handler["command"].(string)
		return owned(c)
	}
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
// whose command match reports, as hookfile.HasOwned does.
func ProjectHooksMatch(dir string, match func(command string) bool) bool {
	return hookfile.HasOwned(filepath.Join(dir, filepath.FromSlash(SettingsFile)), commandOwned(match))
}
