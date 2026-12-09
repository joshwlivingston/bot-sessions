package main

import (
	"fmt"
	"net/url"
	"os/exec"
	"strings"
)

// remoteGitHubRepo reads remote's URL in dir and returns its host and its
// owner/name path. It accepts scp-style (git@host:o/n.git), ssh:// and
// http(s):// URLs. A local path or a URL without an owner/name path gives an
// error.
func remoteGitHubRepo(dir, remote string) (host, nwo string, err error) {
	cmd := exec.Command("git", "remote", "get-url", remote)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", "", fmt.Errorf("git remote get-url %s failed; add the remote or fix its name", remote)
	}
	raw := strings.TrimSpace(string(out))
	host, nwo, ok := parseRemoteURL(raw)
	if !ok {
		return "", "", fmt.Errorf("the %s remote's URL %q names no GitHub repository", remote, raw)
	}
	return host, nwo, nil
}

func parseRemoteURL(raw string) (host, nwo string, ok bool) {
	var p string
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", "", false
		}
		switch u.Scheme {
		case "ssh", "git", "http", "https", "git+ssh", "ssh+git":
		default:
			return "", "", false
		}
		host, p = u.Hostname(), u.Path
	} else {
		// scp-style: [user@]host:path. A single letter before the colon
		// is a Windows drive.
		h, rest, found := strings.Cut(raw, ":")
		if !found || strings.Contains(h, "/") || strings.Contains(h, `\`) || len(h) == 1 {
			return "", "", false
		}
		if _, after, at := strings.Cut(h, "@"); at {
			h = after
		}
		host, p = h, rest
	}
	p = strings.TrimSuffix(strings.Trim(p, "/"), ".git")
	owner, name, found := strings.Cut(p, "/")
	if host == "" || !found || owner == "" || name == "" || strings.Contains(name, "/") {
		return "", "", false
	}
	return host, owner + "/" + name, true
}

// remoteRepo is the owner/name part of remote's URL in dir, or "".
func remoteRepo(dir, remote string) string {
	_, nwo, err := remoteGitHubRepo(dir, remote)
	if err != nil {
		return ""
	}
	return nwo
}
