// Package git runs git or reads its files. Every git command starts through
// a Git value.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/version"
)

// Git runs git. Its zero value runs the git on PATH.
type Git struct {
	// Command builds a git command that runs in dir, or in the current
	// folder when dir is empty. A test sets it to stub git. When it is nil,
	// the command runs the git on PATH.
	Command func(ctx context.Context, dir string, args ...string) *exec.Cmd
}

// command builds a git command through g.Command, or else through git on
// PATH. When gh.TokenVars returns values, git signs in to github.com over
// HTTPS through gh's credential helper with them in its environment, so the
// token stays off the command line. The empty helper clears the helpers that
// git's config names for github.com, such as Git Credential Manager. The
// helpers stay scoped to github.com, so the token never reaches another
// host. An SSH remote signs in with an SSH key, and bot-sessions doctor
// warns about it.
func (g Git) command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	tokens := gh.TokenVars()
	if tokens != nil {
		args = append([]string{"-c", tokenHelperKey + "=", "-c", tokenHelperKey + "=!gh auth git-credential"}, args...)
	}
	var cmd *exec.Cmd
	if g.Command != nil {
		cmd = g.Command(ctx, dir, args...)
	} else {
		cmd = exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
	}
	if tokens != nil {
		// cmd.Environ keeps the environment that g.Command set.
		cmd.Env = append(cmd.Environ(), tokens...)
	}
	return cmd
}

// tokenHelperKey is the git config key for the credential helpers that
// github.com uses over HTTPS.
const tokenHelperKey = "credential.https://github.com.helper"

// Cmd builds the git command that runs args in dir.
func (g Git) Cmd(dir string, args ...string) *exec.Cmd {
	return g.command(context.Background(), dir, args...)
}

// ErrNotInstalled is the error that Root, CommonDir and WorktreePaths return in place
// of exec.ErrNotFound, whose text names only the program's file. Output, Run
// and AllWorktreePaths return exec's error unchanged.
var ErrNotInstalled = errors.New("git is not installed or not on PATH")

// Output runs git in dir and returns its output, trimmed. The error leaves
// out git's stderr, because the commands that print it add their own message.
func (g Git) Output(dir string, args ...string) (string, error) {
	out, err := g.command(context.Background(), dir, args...).Output()
	return strings.TrimSpace(string(out)), err
}

// Version runs git --version and reads its output. The error is exec's.
func (g Git) Version() (version.Info, error) {
	out, err := g.Output("", "--version")
	return version.Parse(out), err
}

// Run runs git in dir. The error names the command and quotes git's output.
func (g Git) Run(dir string, args ...string) error {
	out, err := g.command(context.Background(), dir, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Root is the top folder of dir's working tree.
func (g Git) Root(dir string) (string, error) {
	out, err := g.Output(dir, "rev-parse", "--show-toplevel")
	if errors.Is(err, exec.ErrNotFound) {
		return "", ErrNotInstalled
	}
	if err != nil {
		return "", errors.New("not inside a Git repository")
	}
	return out, nil
}

// CommonDir is the absolute path to the Git common directory for the
// repository that holds dir. Every worktree of the repository shares it.
func (g Git) CommonDir(dir string) (string, error) {
	out, err := g.Output(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if errors.Is(err, exec.ErrNotFound) {
		return "", ErrNotInstalled
	}
	if err != nil {
		return "", errors.New("not inside a Git repository")
	}
	return out, nil
}

type worktree struct {
	path, branch   string
	bare, prunable bool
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
		} else if line == "prunable" || strings.HasPrefix(line, "prunable ") {
			e.prunable = true
		}
	}
	return entries
}

func (g Git) listWorktrees(dir string) ([]worktree, error) {
	out, err := g.Output(dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	return parseWorktrees(out), nil
}

// WorktreePaths lists the worktrees in the repository that holds dir, the
// main one first. The main one holds the plan files and the config. In a
// bare repository, it is the linked worktree on the branch that the bare
// HEAD names, and the bare folder leaves the list, since it lacks a working
// tree.
func (g Git) WorktreePaths(dir string) ([]string, error) {
	entries, err := g.listWorktrees(dir)
	if errors.Is(err, exec.ErrNotFound) {
		return nil, ErrNotInstalled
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
	branch, err := g.Output(entries[0].path, "symbolic-ref", "-q", "HEAD")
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
func (g Git) AllWorktreePaths(dir string) ([]string, error) {
	entries, err := g.listWorktrees(dir)
	if err != nil {
		return nil, err
	}
	paths := make([]string, len(entries))
	for i, e := range entries {
		paths[i] = e.path
	}
	return paths, nil
}

// PrunableWorktrees lists the paths of the worktrees in the repository that
// holds dir whose folders are gone, in git worktree list order. Git leaves a
// locked worktree off the list.
func (g Git) PrunableWorktrees(dir string) ([]string, error) {
	entries, err := g.listWorktrees(dir)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, e := range entries {
		if e.prunable {
			paths = append(paths, e.path)
		}
	}
	return paths, nil
}

// BranchWorktree is the path of the worktree in the repository that holds
// dir that has branch checked out, or "" when none has it. A prunable entry
// is left out, because its folder is gone.
func (g Git) BranchWorktree(dir, branch string) (string, error) {
	entries, err := g.listWorktrees(dir)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if !e.prunable && e.branch == "refs/heads/"+branch {
			return e.path, nil
		}
	}
	return "", nil
}

// PruneWorktrees runs git worktree prune in dir. Git drops the entries whose
// folders are gone, and keeps locked worktrees.
func (g Git) PruneWorktrees(dir string) error {
	return g.Run(dir, "worktree", "prune")
}

// ReadRemote parses remote's URL in dir without resolving SSH aliases.
func (g Git) ReadRemote(dir, remote string) (host, nwo string, ssh bool, err error) {
	raw, err := g.Output(dir, "remote", "get-url", remote)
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
func (g Git) RemoteRepo(dir, remote string) string {
	_, nwo, _, err := g.ReadRemote(dir, remote)
	if err != nil {
		return ""
	}
	return nwo
}

// UpstreamRemote is the remote whose repository holds the base branch,
// issues and pull requests: upstream when the clone in dir has that remote,
// and origin otherwise.
func (g Git) UpstreamRemote(dir string) string {
	if remotes, err := g.Remotes(dir); err == nil && slices.Contains(remotes, "upstream") {
		return "upstream"
	}
	return "origin"
}

// RemoteDefaultBranch is remote's default branch. It reports false when
// <remote>/HEAD is unset.
func (g Git) RemoteDefaultBranch(dir, remote string) (string, bool) {
	ref, err := g.Output(dir, "symbolic-ref", "-q", "--short", "refs/remotes/"+remote+"/HEAD")
	if err != nil {
		return "", false
	}
	return strings.TrimPrefix(ref, remote+"/"), true
}

// DefaultBranch is the upstream remote's default branch, or main when
// <remote>/HEAD is unset. Pull requests target it.
func (g Git) DefaultBranch(dir string) string {
	if b, ok := g.RemoteDefaultBranch(dir, g.UpstreamRemote(dir)); ok {
		return b
	}
	return "main"
}

// RemoteHeads lists the branches that remote holds, as the remote itself
// reports them. The error names the command and quotes git's output.
func (g Git) RemoteHeads(dir, remote string) ([]string, error) {
	out, err := g.command(context.Background(), dir, "ls-remote", "--heads", remote).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("git ls-remote %s: %v: %s", remote, err, strings.TrimSpace(string(out)))
	}
	var branches []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if _, ref, ok := strings.Cut(line, "\t"); ok {
			branches = append(branches, strings.TrimPrefix(strings.TrimSpace(ref), "refs/heads/"))
		}
	}
	return branches, nil
}

// Dirty reports whether the working tree in dir has uncommitted changes or
// untracked files.
func (g Git) Dirty(dir string) (bool, error) {
	out, err := g.Output(dir, "status", "--porcelain")
	return out != "", err
}

// Unpushed counts the commits in dir's HEAD that every remote branch lacks.
func (g Git) Unpushed(dir string) (int, error) {
	out, err := g.Output(dir, "rev-list", "HEAD", "--not", "--remotes")
	return len(strings.Fields(out)), err
}

// Remotes lists the remotes in the repository that holds dir.
func (g Git) Remotes(dir string) ([]string, error) {
	out, err := g.Output(dir, "remote")
	return strings.Fields(out), err
}

// ConfigEntry is one key and its value from git config.
type ConfigEntry struct {
	Key, Value string
}

// ConfigMatches lists the config entries in dir whose keys match the
// regular expression pattern, in git's order. git exits with an error when
// the pattern matches nothing.
func (g Git) ConfigMatches(dir, pattern string) ([]ConfigEntry, error) {
	out, err := g.Output(dir, "config", "--get-regexp", pattern)
	var entries []ConfigEntry
	for _, line := range strings.Split(out, "\n") {
		if key, value, ok := strings.Cut(line, " "); ok {
			entries = append(entries, ConfigEntry{Key: key, Value: value})
		}
	}
	return entries, err
}

// ErrNotRepository is CheckRepo's error for a folder outside a Git
// repository.
var ErrNotRepository = errors.New("the folder is outside a Git repository")

// CheckRepo reports whether dir is inside a Git repository.
// It returns ErrNotRepository when it is outside one, and quotes git for
// any other refusal, such as a repository that safe.directory leaves out.
func (g Git) CheckRepo(dir string) error {
	cmd := g.command(context.Background(), dir, "rev-parse", "--git-dir")
	// The message check reads git's English text.
	cmd.Env = append(cmd.Environ(), "LC_ALL=C", "LANGUAGE=C")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &exit) && strings.Contains(string(out), "not a git repository"):
		return ErrNotRepository
	case errors.As(err, &exit):
		return fmt.Errorf("git rev-parse: %s", strings.TrimSpace(string(out)))
	}
	return err
}

// Subjects lists each commit's subject in logRange, newest first. The
// error names the command and quotes git's stderr.
func (g Git) Subjects(dir, logRange string) ([]string, error) {
	cmd := g.command(context.Background(), dir, "log", "--format=%s", logRange)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git log --format=%%s %s: %v: %s", logRange, err, strings.TrimSpace(stderr.String()))
	}
	text := strings.TrimRight(string(out), "\n")
	if text == "" {
		return nil, nil
	}
	return strings.Split(text, "\n"), nil
}
