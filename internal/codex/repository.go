package codex

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strings"
)

// repositoryProject returns the ID of the Codex project that lists root,
// the repository's main worktree, among its roots. When Codex lacks one,
// it creates a project named after root's folder. The Codex app's sidebar
// groups a project's threads, whichever worktree each thread runs in.
func repositoryProject(a *appServer, root string) (string, error) {
	params := map[string]any{}
	for {
		var page struct {
			Data []struct {
				ID    string
				Roots []struct{ Path string }
			}
			NextCursor string
		}
		if err := a.call("project/list", params, &page); err != nil {
			return "", fmt.Errorf("finding the Codex project of %s: %w", root, err)
		}
		for _, p := range page.Data {
			for _, r := range p.Roots {
				if p.ID != "" && samePath(r.Path, root, runtime.GOOS) {
					return p.ID, nil
				}
			}
		}
		if page.NextCursor == "" {
			break
		}
		params["cursor"] = page.NextCursor
	}
	var created struct{ Project struct{ ID string } }
	err := a.call("project/create", map[string]any{
		"name":           filepath.Base(root),
		"roots":          []map[string]string{{"path": root}},
		"idempotencyKey": projectKey(root),
	}, &created)
	if err == nil && created.Project.ID == "" {
		err = errors.New("codex project/create: the reply lacks a project ID")
	}
	if err != nil {
		return "", fmt.Errorf("creating the Codex project of %s: %w", root, err)
	}
	return created.Project.ID, nil
}

// projectKey is project/create's idempotency key for root. Sessions that
// start at once in a repository without a project send the same key, so
// Codex creates one project for them.
func projectKey(root string) string {
	root = filepath.Clean(root)
	if runtime.GOOS == "windows" {
		root = strings.ToLower(root)
	}
	sum := sha256.Sum256([]byte(root))
	return "bot-sessions-" + hex.EncodeToString(sum[:16])
}

// AssignPrompt reads the input of a UserPromptSubmit hook in embedded
// Codex, and puts the hook's thread in the Codex project of root, the
// repository's main worktree, unless the thread already has a project. It
// returns the hook's output: nothing to let the prompt through, or a
// decision that blocks the prompt with the reason. The next prompt runs
// the hook again.
func AssignPrompt(root string, input io.Reader) []byte {
	var in struct {
		SessionID string `json:"session_id"`
	}
	err := json.NewDecoder(input).Decode(&in)
	switch {
	case err != nil:
		err = fmt.Errorf("reading the hook input: %w", err)
	case in.SessionID == "":
		err = errors.New("the hook input lacks a session_id")
	default:
		err = withAppServer(root, nil, func(a *appServer) error {
			return assignThread(a, root, in.SessionID)
		})
	}
	if err == nil {
		return nil
	}
	out, _ := json.Marshal(map[string]string{"decision": "block", "reason": "bot-sessions couldn't put this conversation in the Codex project of " + root + ": " + err.Error() + ". Send the prompt again to retry."})
	return append(out, '\n')
}

// assignThread puts the thread threadID in the Codex project of root,
// unless the thread already has a project.
func assignThread(a *appServer, root, threadID string) error {
	var read struct{ Thread struct{ ProjectID string } }
	if err := a.call("thread/read", map[string]any{"threadId": threadID, "includeTurns": false}, &read); err != nil {
		return err
	}
	if read.Thread.ProjectID != "" {
		return nil
	}
	project, err := repositoryProject(a, root)
	if err != nil {
		return err
	}
	var updated struct{ Thread struct{ ProjectID string } }
	if err := a.call("thread/metadata/update", map[string]any{"threadId": threadID, "projectId": project}, &updated); err != nil {
		return err
	}
	if updated.Thread.ProjectID != project {
		return fmt.Errorf("codex thread/metadata/update put the thread in the project %q instead of %q", updated.Thread.ProjectID, project)
	}
	return nil
}
