package main

import (
	"os/exec"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/git"
)

// remoteGitHubRepo reads remote's URL in dir and returns the host that
// serves its API and its owner/name path. It accepts scp-style
// (git@host:o/n.git), ssh:// and http(s):// URLs. A local path or a URL
// without an owner/name path gives an error.
func remoteGitHubRepo(dir, remote string) (host, nwo string, err error) {
	host, nwo, ssh, err := git.ReadRemote(dir, remote)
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
// repository. GH_REPO takes the second form. Tests replace it, because a
// test remote is a local folder.
var ghRepo = func(root, remote string) (host, repo string, err error) {
	host, nwo, err := remoteGitHubRepo(root, remote)
	if err != nil {
		return "", "", err
	}
	return host, host + "/" + nwo, nil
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
	out, err := git.Output(root, "remote")
	return err == nil && slices.Contains(strings.Fields(out), name)
}
