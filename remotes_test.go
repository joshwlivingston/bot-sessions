package main

import (
	"context"
	"errors"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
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
	e := testEnv(t, dir)
	mustGit(t, dir, "init", "-q")
	for _, tc := range []struct{ url, host, nwo string }{
		{"git@github.com:o/n.git", "github.com", "o/n"},
		{"ssh://git@ghe.example.com:2222/o/n", "ghe.example.com", "o/n"},
		{"https://github.com/o/n/", "github.com", "o/n"},
		{"git@github-work:o/n.git", "github.com", "o/n"},
		{"ssh://git@ssh.github.com:443/o/n.git", "github.com", "o/n"},
		{"https://web.example.com/o/n", "web.example.com", "o/n"},
	} {
		mustGit(t, dir, "remote", "add", "r", tc.url)
		host, nwo, err := e.remoteGitHubRepo(dir, "r")
		if err != nil || host != tc.host || nwo != tc.nwo {
			t.Errorf("%s: got %q, %q, %v, want %q, %q", tc.url, host, nwo, err, tc.host, tc.nwo)
		}
		mustGit(t, dir, "remote", "remove", "r")
	}
}

func TestRemoteGitHubRepoRejectsLocalPath(t *testing.T) {
	dir := t.TempDir()
	e := testEnv(t, dir)
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "remote", "add", "r", "C:/repos/o/n.git")
	_, _, err := e.remoteGitHubRepo(dir, "r")
	if want := `the r remote's URL "C:/repos/o/n.git" names no GitHub repository`; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestGhRepo(t *testing.T) {
	dir := t.TempDir()
	e := testEnv(t, dir)
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "remote", "add", "origin", "git@github.com:me/n.git")
	mustGit(t, dir, "remote", "add", "upstream", "https://ghe.example.com/o/n.git")
	if host, repo, err := ghRepo(e, dir, "upstream"); err != nil || host != "ghe.example.com" || repo != "ghe.example.com/o/n" {
		t.Errorf("ghRepo(upstream) = %q, %q, %v, want ghe.example.com, ghe.example.com/o/n", host, repo, err)
	}
	_, _, err := ghRepo(e, dir, "fork")
	if want := "git remote get-url fork failed; add the remote or fix its name"; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestRemoteNames(t *testing.T) {
	dir := t.TempDir()
	e := testEnv(t, dir)
	mustGit(t, dir, "init", "-q")
	if up, push := e.upstreamRemote(dir), e.pushRemote(dir); up != "origin" || push != "origin" {
		t.Errorf("without remotes: upstream %q, push %q, want origin and origin", up, push)
	}
	mustGit(t, dir, "remote", "add", "origin", "git@github.com:me/n.git")
	mustGit(t, dir, "remote", "add", "upstreams", "git@github.com:o/x.git")
	mustGit(t, dir, "remote", "add", "forked", "git@github.com:me/x.git")
	if up, push := e.upstreamRemote(dir), e.pushRemote(dir); up != "origin" || push != "origin" {
		t.Errorf("with origin only: upstream %q, push %q, want origin and origin", up, push)
	}
	mustGit(t, dir, "remote", "add", "upstream", "git@github.com:o/n.git")
	mustGit(t, dir, "remote", "add", "fork", "git@github.com:bot/n.git")
	if up, push := e.upstreamRemote(dir), e.pushRemote(dir); up != "upstream" || push != "fork" {
		t.Errorf("with upstream and fork: upstream %q, push %q, want upstream and fork", up, push)
	}
}

func TestGraphQLTargetsUpstreamHost(t *testing.T) {
	dir := t.TempDir()
	e := testEnv(t, dir)
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "remote", "add", "upstream", "https://ghe.example.com/o/n.git")
	old := gh.GraphQL
	t.Cleanup(func() { gh.GraphQL = old })
	var gotHost, gotRepo string
	gh.GraphQL = func(_ context.Context, host, repo, _ string, _ map[string]string) ([]byte, error) {
		gotHost, gotRepo = host, repo
		return nil, errors.New("stop")
	}
	fetchChanged(e, dir, "upstream", []int{1})
	if gotHost != "ghe.example.com" || gotRepo != "ghe.example.com/o/n" {
		t.Errorf("host, repo = %q, %q, want ghe.example.com and ghe.example.com/o/n", gotHost, gotRepo)
	}
}
