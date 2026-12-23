package codex

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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
