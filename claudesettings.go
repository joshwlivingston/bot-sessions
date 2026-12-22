package main

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
)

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
