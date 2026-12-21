package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/codex"
)

// defaultAgent names the agent for new workflows, for session records
// without an agent, and for hooks without --codex, which Claude Code's
// settings run.
const defaultAgent = claude.Program

// agentList lists every agent, with Claude Code run through c. The first
// agent is the default agent.
func agentList(c claude.Claude) []agent.Agent {
	return []agent.Agent{c, codex.Codex{}}
}

// agentIn returns the agent in list named name.
func agentIn(list []agent.Agent, name string) (agent.Agent, error) {
	var names []string
	for _, a := range list {
		if a.Name() == name {
			return a, nil
		}
		names = append(names, a.Name())
	}
	return nil, fmt.Errorf("unknown provider %q; choose %s", name, strings.Join(names, " or "))
}

// agentOrDefault returns the agent in list named name, and the default
// agent for any other name.
func agentOrDefault(list []agent.Agent, name string) agent.Agent {
	if a, err := agentIn(list, name); err == nil {
		return a
	}
	return list[0]
}

// validateAgent fails when no agent is named name.
func validateAgent(name string) error {
	_, err := agentIn(agentList(claude.Claude{}), name)
	return err
}

// agentNamed returns the agent named name. A session record without an
// agent holds "", which names the default agent.
func (e *env) agentNamed(name string) (agent.Agent, error) {
	return agentIn(agentList(e.claude), recordedAgent(name))
}

// agentFor returns the agent whose executable program names, and the
// default agent for any other program, such as a test's fake Claude Code.
func (e *env) agentFor(program string) agent.Agent {
	return agentOrDefault(agentList(e.claude), executableName(program))
}

// hookAgent is the agent whose hook runs a command: Codex CLI with --codex,
// and otherwise the default agent, whose settings run hooks without it.
func (e *env) hookAgent(fromCodex bool) agent.Agent {
	if fromCodex {
		return codex.Codex{}
	}
	return agentList(e.claude)[0]
}

// agentName names the agent whose executable program names, as agentFor
// does.
func agentName(program string) string {
	return agentOrDefault(agentList(claude.Claude{}), executableName(program)).Name()
}

// executableName is program's file name, in lower case and without .exe.
func executableName(program string) string {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(program, `\`, "/")))
	return strings.TrimSuffix(base, ".exe")
}

// recordedAgent names the agent of a session record whose agent is name.
// A record without an agent belongs to the default agent.
func recordedAgent(name string) string {
	if name == "" {
		return defaultAgent
	}
	return name
}

// recordAgent is the agent that a session record holds for the agent
// name. The default agent stays out, so a record reads as it did before
// records named their agent.
func recordAgent(name string) string {
	if name == defaultAgent {
		return ""
	}
	return name
}

// roborevAgent is roborev's name for the agent name.
func roborevAgent(name string) string {
	if name == claude.Program {
		return "claude-code"
	}
	return name
}
