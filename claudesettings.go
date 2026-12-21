package main

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
)

// Contributors without bot-sessions can still work in an opted-in repository.
const repoApprovalCommand = `if [ -f "$BOT_SESSIONS_PROGRAM" ]; then "$BOT_SESSIONS_PROGRAM" approval; elif [ -n "$BOT_SESSIONS_PROGRAM" ] || command -v bot-sessions >/dev/null 2>&1; then bot-sessions approval; fi`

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

func (e *env) repoRules(dir string) map[string]bool {
	if _, err := e.lookPath("bot-sessions"); err != nil {
		return nil
	}
	return claude.ProjectRules(dir, managedCalls)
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
