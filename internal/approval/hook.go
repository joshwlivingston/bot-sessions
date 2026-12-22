package approval

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// Run is the hook that Claude Code runs before each call of the run tool of
// the bot-sessions MCP server. It shows the protected command in the
// permission prompt, with the full text of each title and body that it
// sends. The permission prompt is the only approval, except for a command
// that the maintainer's auto files let run without it. When the current
// turn's chat lacks a title or body that the command sends, the prompt
// starts with a warning, and a body counts only inside a fenced code block.
// For bot-sessions issue and for a command that runs automatically, the
// hook denies the call instead on every run while the chat lacks its title
// or body, as DeniesUnshown describes. The hook denies a call whose title
// or body it can't read, because the prompt can't show it.
//
// An ask or an allow sets the call's approval to the hash of the action
// that the prompt shows. The run tool refuses the call when the action
// differs at run time, such as when a file changed after the prompt.
//
// Run reads a's hook input from stdin and returns the exit code.
func Run(a agent.Agent, commands Commands, stdin io.Reader, stdout, _ io.Writer, resolve Resolver) int {
	decide := func(d agent.Decision) int { return a.WriteDecision(stdout, agent.ToolUse{}, d) }
	in, err := a.ReadToolUse(stdin)
	if err != nil {
		return decide(agent.Decision{Kind: agent.Deny, Text: fmt.Sprintf("bot-sessions approval couldn't read the hook input (%v), so the command didn't run.", err)})
	}
	// Settings that an older opt-in wrote run the hook before each shell
	// command, which this hook leaves to the agent's own permissions.
	if in.Tool != claude.RunTool {
		return 0
	}
	call, err := ReadCall(json.RawMessage(in.ToolInput))
	if err != nil {
		return decide(agent.Decision{Kind: agent.Deny, Text: err.Error()})
	}
	act, err := DescribeCall(call, os.Getenv(session.ModeEnv), commands, resolve)
	if err != nil {
		return decide(agent.Decision{Kind: agent.Deny, Text: err.Error()})
	}
	text, denied := chatcheck.Check(in.TranscriptPath, act.Drafts, DeniesUnshown(act), ShownDraft(act.Dir), call.ShowLine(), a.ReadTurn)
	if denied {
		return decide(agent.Decision{Kind: agent.Deny, Text: text})
	}
	call.Approval = Hash(act)
	// A warning about the chat is for the maintainer, so it still asks.
	if act.Targets.Auto && text == "" {
		return decide(agent.Decision{Kind: agent.Allow, Input: call, Message: ShowMessage(act)})
	}
	reason := act.Prompt
	if text != "" {
		reason = text + "\n\n" + reason
	}
	return decide(agent.Decision{Kind: agent.Ask, Text: reason, Input: call})
}
