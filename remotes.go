package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"strings"
)

// remoteGitHubRepo reads remote's URL in dir and returns the host that
// serves its API and its owner/name path. It accepts scp-style
// (git@host:o/n.git), ssh:// and http(s):// URLs. A local path or a URL
// without an owner/name path gives an error.
func remoteGitHubRepo(dir, remote string) (host, nwo string, err error) {
	host, nwo, ssh, err := readRemote(dir, remote)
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

// readRemote parses remote's URL in dir without resolving SSH aliases.
func readRemote(dir, remote string) (host, nwo string, ssh bool, err error) {
	cmd := exec.Command("git", "remote", "get-url", remote)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", "", false, fmt.Errorf("git remote get-url %s failed; add the remote or fix its name", remote)
	}
	raw := strings.TrimSpace(string(out))
	host, nwo, ssh, ok := parseRemoteURL(raw)
	if !ok {
		return "", "", false, fmt.Errorf("the %s remote's URL %q names no GitHub repository", remote, raw)
	}
	return host, nwo, ssh, nil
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

// parseRemoteURL reports the host and owner/name of a remote URL, and
// whether it goes over SSH.
func parseRemoteURL(raw string) (host, nwo string, ssh, ok bool) {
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

// remoteRepo is the owner/name part of remote's URL in dir, or "".
func remoteRepo(dir, remote string) string {
	_, nwo, _, err := readRemote(dir, remote)
	if err != nil {
		return ""
	}
	return nwo
}

// ghRepo is the host and the HOST/OWNER/NAME of the upstream remote's
// repository. GH_REPO takes the second form.
func ghRepo(root, remote string) (host, repo string, err error) {
	host, nwo, err := remoteGitHubRepo(root, remote)
	if err != nil {
		return "", "", fmt.Errorf("upstreamRemote in %s: %v", configFile, err)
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

// upstreamRemote is the configured upstream remote in root, or origin when
// the convention file is missing.
func upstreamRemote(root string) (string, error) {
	cfg, err := loadConfig(root)
	if errors.Is(err, fs.ErrNotExist) {
		return defaultConfig.UpstreamRemote, nil
	}
	return cfg.UpstreamRemote, err
}
