package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestRemoteGitHubRepo(t *testing.T) {
	old := sshHostname
	t.Cleanup(func() { sshHostname = old })
	sshHostname = func(alias string) string {
		if alias == "github-work" || alias == "web.example.com" {
			return "github.com"
		}
		return alias
	}
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	for _, tc := range []struct{ url, host, nwo string }{
		{"git@github.com:o/n.git", "github.com", "o/n"},
		{"ssh://git@ghe.example.com:2222/o/n", "ghe.example.com", "o/n"},
		{"https://github.com/o/n/", "github.com", "o/n"},
		{"git@github-work:o/n.git", "github.com", "o/n"},
		{"ssh://git@ssh.github.com:443/o/n.git", "github.com", "o/n"},
		{"https://web.example.com/o/n", "web.example.com", "o/n"},
	} {
		git(t, dir, "remote", "add", "r", tc.url)
		host, nwo, err := remoteGitHubRepo(dir, "r")
		if err != nil || host != tc.host || nwo != tc.nwo {
			t.Errorf("%s: got %q, %q, %v, want %q, %q", tc.url, host, nwo, err, tc.host, tc.nwo)
		}
		git(t, dir, "remote", "remove", "r")
	}
}

func TestRemoteGitHubRepoRejectsLocalPath(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	git(t, dir, "remote", "add", "r", "C:/repos/o/n.git")
	_, _, err := remoteGitHubRepo(dir, "r")
	if want := `the r remote's URL "C:/repos/o/n.git" names no GitHub repository`; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestGhRepo(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	git(t, dir, "remote", "add", "origin", "git@github.com:me/n.git")
	git(t, dir, "remote", "add", "upstream", "https://ghe.example.com/o/n.git")
	if host, repo, err := ghRepo(dir, "upstream"); err != nil || host != "ghe.example.com" || repo != "ghe.example.com/o/n" {
		t.Errorf("ghRepo(upstream) = %q, %q, %v, want ghe.example.com, ghe.example.com/o/n", host, repo, err)
	}
	_, _, err := ghRepo(dir, "fork")
	if want := "git remote get-url fork failed; add the remote or fix its name"; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestRemoteNames(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	if up, push := upstreamRemote(dir), pushRemote(dir); up != "origin" || push != "origin" {
		t.Errorf("without remotes: upstream %q, push %q, want origin and origin", up, push)
	}
	git(t, dir, "remote", "add", "origin", "git@github.com:me/n.git")
	git(t, dir, "remote", "add", "upstreams", "git@github.com:o/x.git")
	git(t, dir, "remote", "add", "forked", "git@github.com:me/x.git")
	if up, push := upstreamRemote(dir), pushRemote(dir); up != "origin" || push != "origin" {
		t.Errorf("with origin only: upstream %q, push %q, want origin and origin", up, push)
	}
	git(t, dir, "remote", "add", "upstream", "git@github.com:o/n.git")
	git(t, dir, "remote", "add", "fork", "git@github.com:bot/n.git")
	if up, push := upstreamRemote(dir), pushRemote(dir); up != "upstream" || push != "fork" {
		t.Errorf("with upstream and fork: upstream %q, push %q, want upstream and fork", up, push)
	}
}

func TestGhAPITargetsUpstreamHost(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	git(t, dir, "remote", "add", "upstream", "https://ghe.example.com/o/n.git")
	cmd, err := ghAPI(context.Background(), dir, "upstream", "graphql")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(cmd.Args[1:], " "), "api --hostname ghe.example.com graphql"; got != want {
		t.Errorf("args = %q, want %q", got, want)
	}
	if got := cmd.Env[len(cmd.Env)-1]; got != "GH_REPO=ghe.example.com/o/n" {
		t.Errorf("last env entry = %q, want GH_REPO=ghe.example.com/o/n", got)
	}
}

// newRepo creates an empty Git repository and makes it the working directory.
func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	t.Chdir(dir)
	return dir
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}
