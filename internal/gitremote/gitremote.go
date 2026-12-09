// Package gitremote reads a git remote's URL and parses the GitHub
// repository it names.
package gitremote

import (
	"fmt"
	"net/url"
	"os/exec"
	"strings"
)

// Read parses remote's URL in dir without resolving SSH aliases.
func Read(dir, remote string) (host, nwo string, ssh bool, err error) {
	cmd := exec.Command("git", "remote", "get-url", remote)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", "", false, fmt.Errorf("git remote get-url %s failed; add the remote or fix its name", remote)
	}
	raw := strings.TrimSpace(string(out))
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

// Repo is the owner/name part of remote's URL in dir, or "".
func Repo(dir, remote string) string {
	_, nwo, _, err := Read(dir, remote)
	if err != nil {
		return ""
	}
	return nwo
}
