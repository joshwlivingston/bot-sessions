package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gitremote"
)

// remoteGitHubRepo reads remote's URL in dir and returns the host that
// serves its API and its owner/name path. It accepts scp-style
// (git@host:o/n.git), ssh:// and http(s):// URLs. A local path or a URL
// without an owner/name path gives an error.
func remoteGitHubRepo(dir, remote string) (host, nwo string, err error) {
	host, nwo, ssh, err := gitremote.Read(dir, remote)
	if err != nil {
		return "", "", err
	}
	if ssh {
		host = sshHostname(host)
	}
	// GitHub serves SSH on port 443 from ssh.github.com.
	if host == "ssh.github.com" {
		host = "github.com"
	}
	return host, nwo, nil
}

// sshHostname is the host that ssh connects to for alias, as gh resolves
// it, so that an alias from the SSH config names the real host. Tests
// replace it.
var sshHostname = func(alias string) string {
	out, err := exec.Command("ssh", "-G", alias).Output()
	if err != nil {
		return alias
	}
	for _, line := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "hostname "); ok && v != "" {
			return v
		}
	}
	return alias
}

// ghRepo is the host and the HOST/OWNER/NAME of the upstream remote's
// repository. GH_REPO takes the second form.
func ghRepo(root, remote string) (host, repo string, err error) {
	host, nwo, err := remoteGitHubRepo(root, remote)
	if err != nil {
		return "", "", err
	}
	return host, host + "/" + nwo, nil
}

// ghAPI builds a gh api command that acts on the upstream remote's
// repository. Without GH_REPO, gh picks a repository with its own rules,
// which can pick the fork. gh api sends the request to its default host
// unless --hostname names one, so a GitHub Enterprise upstream needs both.
func ghAPI(ctx context.Context, root, remote string, args ...string) (*exec.Cmd, error) {
	host, repo, err := ghRepo(root, remote)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "gh", append([]string{"api", "--hostname", host}, args...)...)
	cmd.Env = append(os.Environ(), "GH_REPO="+repo)
	return cmd, nil
}

// upstreamRemote is the remote whose repository holds the base branch,
// issues and pull requests: upstream when the clone in root has that remote,
// and origin otherwise.
func upstreamRemote(root string) string {
	if hasRemote(root, "upstream") {
		return "upstream"
	}
	return "origin"
}

// pushRemote is the remote that branches are pushed to: fork when the clone
// in root has that remote, and origin otherwise.
func pushRemote(root string) string {
	if hasRemote(root, "fork") {
		return "fork"
	}
	return "origin"
}

func hasRemote(root, name string) bool {
	out, err := gitOutput(root, "remote")
	return err == nil && slices.Contains(strings.Fields(out), name)
}

func repoRoot() (string, error) {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if errors.Is(err, exec.ErrNotFound) {
		return "", errors.New("git is not installed or not on PATH")
	}
	if err != nil {
		return "", errors.New("not inside a Git repository")
	}
	return strings.TrimSpace(string(out)), nil
}
