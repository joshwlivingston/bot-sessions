package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// conversationsFile is the file in the sessions folder that holds each
// issue's latest conversation. Session records live in the multiplexer
// sessions and end with them, so bot-sessions resume reads this file
// instead.
const conversationsFile = "conversations.json"

// conversation is an issue's latest session: what bot-sessions resume needs
// to open it again.
type conversation struct {
	Agent    string `json:"agent,omitempty"`
	Mode     string `json:"mode"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	Worktree string `json:"worktree"`
	// ID is the agent's conversation: Claude Code's session ID, or Codex's
	// thread ID.
	ID string `json:"id"`
	// Branch and Commit are the worktree's branch, empty when detached,
	// and HEAD, saved before bot-sessions removes the worktree.
	Branch string `json:"branch,omitempty"`
	Commit string `json:"commit,omitempty"`
}

// loadConversations reads conversations.json, under the records' lock. A
// missing file holds no conversation.
func (e *env) loadConversations() (c map[int]conversation, err error) {
	err = e.withSessionsLock(func(dir string) error {
		c, err = readConversations(dir)
		return err
	})
	if c == nil {
		c = map[int]conversation{}
	}
	return c, err
}

// updateConversations loads conversations.json, passes it to change and
// saves it, under the records' lock.
func (e *env) updateConversations(change func(map[int]conversation)) error {
	dir, err := e.sessionsDir(e)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	unlock, err := e.lockSessions(dir)
	if err != nil {
		return err
	}
	defer unlock()
	c, err := readConversations(dir)
	if err != nil {
		return err
	}
	change(c)
	return writeJSONFile(dir, conversationsFile, c)
}

func readConversations(dir string) (map[int]conversation, error) {
	path := filepath.Join(dir, conversationsFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[int]conversation{}, nil
	}
	if err != nil {
		return nil, err
	}
	c := map[int]conversation{}
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	return c, nil
}

// recordConversation makes rec's session, whose agent's conversation is id,
// its issue's latest conversation.
func (e *env) recordConversation(rec session.Session, id string) error {
	return e.updateConversations(func(c map[int]conversation) {
		c[rec.Issue] = conversation{Agent: rec.Agent, Mode: rec.Mode, Model: rec.Model, Effort: rec.Effort, Worktree: rec.Worktree, ID: id}
	})
}

// keepWorktreeState runs saveWorktreeState, and warns on stdout when it
// fails, because the removal goes on.
func (e *env) keepWorktreeState(worktree string, stdout io.Writer) {
	if err := e.saveWorktreeState(worktree); err != nil {
		fmt.Fprintf(stdout, "warning: bot-sessions resume can't add %s again: %v\n", worktree, err)
	}
}

// saveWorktreeState saves worktree's branch and HEAD into the conversation
// whose worktree it is, before bot-sessions removes the worktree, so
// resume can add it again.
func (e *env) saveWorktreeState(worktree string) error {
	commit, err := e.git.Output(worktree, "rev-parse", "--verify", "-q", "HEAD")
	if err != nil {
		return nil
	}
	// symbolic-ref fails on a detached HEAD, which has no branch.
	branch, _ := e.git.Output(worktree, "symbolic-ref", "--short", "-q", "HEAD")
	return e.updateConversations(func(c map[int]conversation) {
		for n, conv := range c {
			if e.samePath(conv.Worktree, worktree) {
				conv.Branch, conv.Commit = branch, commit
				c[n] = conv
			}
		}
	})
}
