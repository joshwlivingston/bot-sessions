package main

import (
	"os/exec"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/git"
)

// commonDir is the Git common directory of the repository that holds e.dir.
// Under localOnly it reads git's files instead of running git, once for e.
func (e *env) commonDir() (string, error) {
	if !e.localOnly {
		return e.git.CommonDir(e.dir)
	}
	if e.localCommon == "" {
		common, err := git.FilesCommonDir(e.dir)
		if err != nil {
			return "", err
		}
		e.localCommon = common
	}
	return e.localCommon, nil
}

// inRepo reports whether dir is in a worktree of the repository that holds
// e.dir. It reads git's files only.
func (e *env) inRepo(dir string) bool {
	if dir == "" {
		return false
	}
	own, err := e.commonDir()
	if err != nil {
		return false
	}
	common, err := git.FilesCommonDir(dir)
	return err == nil && e.samePath(common, own)
}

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
		host = e.sshHostname(host)
	}
	// GitHub serves SSH on port 443 from ssh.github.com.
	if host == "ssh.github.com" {
		host = "github.com"
	}
	return host, nwo, nil
}

// defaultSSHHostname is the host that ssh connects to for alias, as gh
// resolves it, so that an alias from the SSH config names the real host.
func defaultSSHHostname(alias string) string {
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

// defaultGhRepo is the host and the HOST/OWNER/NAME of the remote's
// repository. GH_REPO takes the second form.
func defaultGhRepo(e *env, root, remote string) (host, repo string, err error) {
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
	if e.localOnly {
		return git.FilesUpstreamRemote(root)
	}
	return e.git.UpstreamRemote(root)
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
