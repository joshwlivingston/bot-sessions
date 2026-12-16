package main

import (
	"os/exec"
	"slices"
	"strings"
)

// remoteGitHubRepo reads remote's URL in dir and returns the host that
// serves its API and its owner/name path. It accepts scp-style
// (git@host:o/n.git), ssh:// and http(s):// URLs. A local path or a URL
// without an owner/name path returns an error.
func (e *env) remoteGitHubRepo(dir, remote string) (host, nwo string, err error) {
	host, nwo, ssh, err := e.git.ReadRemote(dir, remote)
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
var ghRepo = func(e *env, root, remote string) (host, repo string, err error) {
	host, nwo, err := e.remoteGitHubRepo(root, remote)
	if err != nil {
		return "", "", err
	}
	return host, host + "/" + nwo, nil
}

// upstreamRemote is the remote whose repository holds the base branch,
// issues and pull requests: upstream when the clone in root has that remote,
// and origin otherwise.
func (e *env) upstreamRemote(root string) string {
	if e.hasRemote(root, "upstream") {
		return "upstream"
	}
	return "origin"
}

// pushRemote is the remote that branches are pushed to: fork when the clone
// in root has that remote, and origin otherwise.
func (e *env) pushRemote(root string) string {
	if e.hasRemote(root, "fork") {
		return "fork"
	}
	return "origin"
}

func (e *env) hasRemote(root, name string) bool {
	remotes, err := e.git.Remotes(root)
	return err == nil && slices.Contains(remotes, name)
}
