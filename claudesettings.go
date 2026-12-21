package main

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
)

// A missing executable must fail inside a session. Other contributors
// can still work in an opted-in repository without installing bot-sessions.
const repoApprovalCommand = `if [ -n "$BOT_SESSIONS_PROVIDER_PID" ] || command -v bot-sessions >/dev/null 2>&1; then bot-sessions approval; fi`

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

// optInHooks returns the hooks that bot-sessions opt-in writes into the
// repository's settings: the approval hook on every shell command and one SessionStart
// hook per rules call.
func optInHooks() claude.Hooks {
	h := claude.Hooks{Shell: repoApprovalCommand}
	for _, call := range rulesCalls() {
		h.Start = append(h.Start, repoRulesCommand(call))
	}
	return h
}

// repoHooks reports whether dir's .claude/settings.json runs the approval hook on every
// shell command, and which of rulesCalls it runs. The repository's hooks
// run only the bot-sessions on the PATH. approval is false when that is a
// different build, because a second approval run costs little. rules holds a
// call with any build, because rules printed twice fill the context twice.
// Git Bash puts its own folders first, so a different build there can still
// run in place of self.
func (e *env) repoHooks(dir, self string) (approval bool, rules map[string]bool) {
	rules = map[string]bool{}
	onPath, err := e.lookPath("bot-sessions")
	if err != nil {
		return false, rules
	}
	shell, start := claude.ReadProjectHooks(dir, func(command string) []string {
		// Older conditional hooks silently succeed when the executable is missing.
		calls := managedCalls(command)
		if command != repoApprovalCommand && slices.Contains(calls, "approval") {
			return nil
		}
		return calls
	})
	approval = e.samePrograms(onPath, self) && shell["approval"]
	for _, call := range rulesCalls() {
		if start[call] {
			rules[call] = true
		}
	}
	return approval, rules
}

// samePrograms reports whether onPath and self name the same file.
func (e *env) samePrograms(onPath, self string) bool {
	if e.samePath(onPath, self) {
		return true
	}
	a, errA := os.Stat(onPath)
	b, errB := os.Stat(self)
	return errA == nil && errB == nil && os.SameFile(a, b)
}

// managedCall matches bot-sessions approval, the retired bot-sessions guard,
// bot-sessions rules TOPIC and bot-sessions rules added N, with bot-sessions
// named by any path and quoted or bare. Matching guard lets opt-in replace
// an old handler and doctor report it.
var managedCall = regexp.MustCompile(`bot-sessions(\.exe)?["']?\s+(approval\b|guard\b|rules\b(\s+added\s+\d+\b|\s+[\w-]+)?)`)

// managedCalls lists the bot-sessions calls that command makes, such as
// "approval" and "rules tests".
func managedCalls(command string) []string {
	var calls []string
	for _, call := range managedCall.FindAllStringSubmatch(command, -1) {
		calls = append(calls, strings.Join(strings.Fields(call[2]), " "))
	}
	return calls
}

// isManagedHandler reports whether a hook handler's command runs
// bot-sessions approval, bot-sessions guard or bot-sessions rules, in any
// version of the command.
func isManagedHandler(command string) bool {
	return managedCall.MatchString(command)
}

// hasManagedHooks reports whether root's .claude/settings.json holds any
// bot-sessions hook, which marks the repository as opted in. A missing or
// unreadable file counts as opted out. The hooks can be outdated,
// because doctor reports that. A broken file that names the hooks still
// counts, so doctor reports the parse error instead of start asking again.
func hasManagedHooks(root string) bool {
	return claude.ProjectHooksMatch(root, isManagedHandler)
}
