// Package git runs git. Every git command starts through Command, except
// the tool checks in tools.go, which bot-sessions doctor and most commands'
// preflight run.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
)

// Command builds a git command that runs in dir, or in the current folder
// when dir is empty. Tests replace it to stub git.
var Command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	return cmd
}

// ErrNotInstalled replaces exec.ErrNotFound, whose text names only the
// program's file.
var ErrNotInstalled = errors.New("git is not installed or not on PATH")

// Output runs git in dir and returns its output, trimmed. The error leaves
// out git's stderr, because the commands that print it add their own message.
func Output(dir string, args ...string) (string, error) {
	out, err := Command(context.Background(), dir, args...).Output()
	if errors.Is(err, exec.ErrNotFound) {
		return "", ErrNotInstalled
	}
	return strings.TrimSpace(string(out)), err
}

// outputQuotingStderr is Output with git's stderr in the error.
func outputQuotingStderr(dir string, args ...string) (string, error) {
	cmd := Command(context.Background(), dir, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return "", ErrNotInstalled
	}
	if msg := strings.TrimSpace(stderr.String()); err != nil && msg != "" {
		err = fmt.Errorf("%w: %s", err, msg)
	}
	return strings.TrimSpace(string(out)), err
}

// Run runs git in dir. The error names the command and quotes git's output.
func Run(dir string, args ...string) error {
	out, err := Command(context.Background(), dir, args...).CombinedOutput()
	if errors.Is(err, exec.ErrNotFound) {
		return ErrNotInstalled
	}
	if err != nil {
		return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Root is the top folder of the working tree that holds dir.
func Root(dir string) (string, error) {
	out, err := Output(dir, "rev-parse", "--show-toplevel")
	if errors.Is(err, ErrNotInstalled) {
		return "", err
	}
	if err != nil {
		return "", errors.New("not inside a Git repository")
	}
	return out, nil
}

type worktree struct {
	path, branch string
	bare         bool
}

// parseWorktrees reads the output of git worktree list --porcelain.
func parseWorktrees(out string) []worktree {
	var entries []worktree
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if p, ok := strings.CutPrefix(line, "worktree "); ok {
			entries = append(entries, worktree{path: p})
			continue
		}
		if len(entries) == 0 {
			continue
		}
		e := &entries[len(entries)-1]
		if b, ok := strings.CutPrefix(line, "branch "); ok {
			e.branch = b
		} else if line == "bare" {
			e.bare = true
		}
	}
	return entries
}

func listWorktrees(dir string) ([]worktree, error) {
	out, err := outputQuotingStderr(dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	return parseWorktrees(out), nil
}

// WorktreePaths lists the worktrees of the repository that holds dir, the
// main one first. The main one holds the plan files and the config. In a
// bare repository, it is the linked worktree on the branch that the bare
// HEAD names, and the bare folder leaves the list, since it lacks a working
// tree.
func WorktreePaths(dir string) ([]string, error) {
	entries, err := listWorktrees(dir)
	if errors.Is(err, ErrNotInstalled) {
		return nil, err
	}
	if err != nil {
		return nil, errors.New("not inside a Git repository")
	}
	if len(entries) == 0 {
		return nil, errors.New("git worktree list printed no worktree")
	}
	if !entries[0].bare {
		paths := make([]string, len(entries))
		for i, e := range entries {
			paths[i] = e.path
		}
		return paths, nil
	}
	branch, err := Output(entries[0].path, "symbolic-ref", "-q", "HEAD")
	if err != nil {
		return nil, errors.New("bare repository: HEAD names no branch")
	}
	var main string
	var others []string
	for _, e := range entries[1:] {
		if e.branch == branch && main == "" {
			main = e.path
		} else {
			others = append(others, e.path)
		}
	}
	if main == "" {
		return nil, fmt.Errorf("bare repository: check out %s in a worktree to hold the plan files", strings.TrimPrefix(branch, "refs/heads/"))
	}
	return append([]string{main}, others...), nil
}

// AllWorktreePaths lists every path that git worktree list prints for the
// repository that holds dir, the bare folder included.
func AllWorktreePaths(dir string) ([]string, error) {
	entries, err := listWorktrees(dir)
	if err != nil {
		return nil, err
	}
	paths := make([]string, len(entries))
	for i, e := range entries {
		paths[i] = e.path
	}
	return paths, nil
}

// ReadRemote parses remote's URL in dir without resolving SSH aliases.
func ReadRemote(dir, remote string) (host, nwo string, ssh bool, err error) {
	raw, err := Output(dir, "remote", "get-url", remote)
	if err != nil {
		return "", "", false, fmt.Errorf("git remote get-url %s failed; add the remote or fix its name", remote)
	}
	host, nwo, ssh, ok := ParseURL(raw)
	if !ok {
		return "", "", false, fmt.Errorf("the %s remote's URL %q names no GitHub repository", remote, raw)
	}
	return host, nwo, ssh, nil
}

// ParseURL reports the host and owner/name of a remote URL, and whether
// it goes over SSH.
func ParseURL(raw string) (host, nwo string, ssh, ok bool) {
	var p string
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", "", false, false
		}
		switch u.Scheme {
		case "ssh", "git+ssh", "ssh+git":
			ssh = true
		case "git", "http", "https":
		default:
			return "", "", false, false
		}
		host, p = u.Hostname(), u.Path
	} else {
		ssh = true
		// scp-style: [user@]host:path. A single letter before the colon
		// is a Windows drive.
		h, rest, found := strings.Cut(raw, ":")
		if !found || strings.Contains(h, "/") || strings.Contains(h, `\`) || len(h) == 1 {
			return "", "", false, false
		}
		if _, after, at := strings.Cut(h, "@"); at {
			h = after
		}
		host, p = h, rest
	}
	p = strings.TrimSuffix(strings.Trim(p, "/"), ".git")
	owner, name, found := strings.Cut(p, "/")
	if host == "" || !found || owner == "" || name == "" || strings.Contains(name, "/") {
		return "", "", false, false
	}
	return host, owner + "/" + name, ssh, true
}

// RemoteRepo is the owner/name part of remote's URL in dir, or "".
func RemoteRepo(dir, remote string) string {
	_, nwo, _, err := ReadRemote(dir, remote)
	if err != nil {
		return ""
	}
	return nwo
}
