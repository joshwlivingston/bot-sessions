package approvalserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Elicit asks the maintainer in a form that the agent shows, such as Codex
// CLI's. A command that runs automatically skips the form. The maintainer types a code that the form shows, so a reply
// from another form never suffices.
func Elicit(ctx context.Context, req *mcp.CallToolRequest, _ approval.Call, a approval.Action) error {
	if a.Targets.Auto {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	confirmation := "approve " + rand.Text()[:6]
	form := &mcp.ElicitParams{
		Mode:    "form",
		Message: fmt.Sprintf("Directory: %s\nCommand: bot-sessions %s\n\n%s\n\nType %s to run this command once.", a.Dir, strings.Join(a.Args, " "), a.Prompt, confirmation),
		RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{
			"confirmation": map[string]string{"type": "string", "title": "Type " + confirmation},
		}, "required": []string{"confirmation"}},
	}
	reply, err := req.Session.Elicit(ctx, form)
	if err != nil || ctx.Err() != nil || reply == nil || reply.Action != "accept" || len(reply.Content) != 1 || reply.Content["confirmation"] != confirmation {
		return errors.New("The maintainer didn't confirm this command, so it didn't run. Ask the maintainer before you call the run tool again.") //nolint:staticcheck // The text is the run tool's result, which the agent reads as sentences.
	}
	return nil
}

// Helper serves the session whose broker's endpoint is key, and registers
// each grant with that broker. agents lists every agent.
func Helper(ctx context.Context, agents []agent.Agent, key string, s *Server) error {
	c, r, err := broker.Dial(agents, broker.Request{Role: "helper"}, key, false)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Time{})
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	enc, dec := json.NewEncoder(c), json.NewDecoder(c)
	s.Mode = r.Mode
	s.issue, s.worktree = r.Issue, r.Worktree
	s.Authorize = func(g broker.Grant) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		defer func() { _ = c.SetDeadline(time.Time{}) }()
		var out broker.Response
		if enc.Encode(g) != nil || dec.Decode(&out) != nil || !out.OK {
			cancel()
			c.Close()
			return "", broker.ErrApproval
		}
		return out.Ref, nil
	}
	return s.Serve(ctx)
}

// Direct serves a session that bot-sessions didn't open, for a, whose
// process started this one. It runs the session's broker itself until the
// agent exits. The session lacks a mode, so it can't file an issue. Without
// its broker, the server still serves the rules and refuses every protected
// command. The session's shell then runs only the commands that run without
// approval in a session without a mode, such as draft, as broker.Dial
// describes. self is the installed bot-sessions.
func Direct(ctx context.Context, a agent.Agent, self string, s *Server) error {
	if b, err := broker.NewDirect(a, self, s.Commands); err != nil {
		fmt.Fprintf(os.Stderr, "bot-sessions approval serve: %v. Protected bot-sessions commands can't run in this session.\n", err)
	} else {
		defer func() { _ = b.Close() }()
		s.Authorize = b.Authorize
	}
	return s.Serve(ctx)
}

// Approved checks the approval that Claude Code's permission prompt gave:
// the approval hook sets the call's approval to the hash of the action that
// the prompt showed. A call whose action differs at run time, such as after
// a file changed, refuses.
func Approved(_ context.Context, _ *mcp.CallToolRequest, c approval.Call, a approval.Action) error {
	if c.Approval == "" || c.Approval != approval.Hash(a) {
		return errors.New("The command changed after the maintainer's approval, or the approval hook didn't run, so it didn't run. Call the run tool again for a fresh approval.") //nolint:staticcheck // The text is the run tool's result, which the agent reads as sentences.
	}
	return nil
}
