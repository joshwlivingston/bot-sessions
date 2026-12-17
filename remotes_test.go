package main

import (
	"context"
	"errors"
	"testing"
)

func TestRemoteGitHubRepo(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	e.sshHostname = func(alias string) string {
		if alias == "github-work" || alias == "web.example.com" {
			return "github.com"
		}
		return alias
	}
	for _, tc := range []struct{ url, host, nwo string }{
		{"git@github.com:o/n.git", "github.com", "o/n"},
		{"ssh://git@ghe.example.com:2222/o/n", "ghe.example.com", "o/n"},
		{"https://github.com/o/n/", "github.com", "o/n"},
		{"git@github-work:o/n.git", "github.com", "o/n"},
		{"ssh://git@ssh.github.com:443/o/n.git", "github.com", "o/n"},
		{"https://web.example.com/o/n", "web.example.com", "o/n"},
	} {
		stubRemotes(e, map[string]string{"r": tc.url})
		host, nwo, err := e.remoteGitHubRepo(e.dir, "r")
		if err != nil || host != tc.host || nwo != tc.nwo {
			t.Errorf("%s: got %q, %q, %v, want %q, %q", tc.url, host, nwo, err, tc.host, tc.nwo)
		}
	}
}

func TestRemoteGitHubRepoRejectsLocalPath(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	stubRemotes(e, map[string]string{"r": "C:/repos/o/n.git"})
	_, _, err := e.remoteGitHubRepo(e.dir, "r")
	if want := `the r remote's URL "C:/repos/o/n.git" names no GitHub repository`; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestGhRepo(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	stubRemotes(e, map[string]string{"origin": "git@github.com:me/n.git", "upstream": "https://ghe.example.com/o/n.git"})
	if host, repo, err := e.ghRepo(e, e.dir, "upstream"); err != nil || host != "ghe.example.com" || repo != "ghe.example.com/o/n" {
		t.Errorf("e.ghRepo(e, upstream) = %q, %q, %v, want ghe.example.com, ghe.example.com/o/n", host, repo, err)
	}
	_, _, err := e.ghRepo(e, e.dir, "fork")
	if want := "git remote get-url fork failed; add the remote or fix its name"; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestRemoteNames(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, tc := range []struct {
		name     string
		urls     map[string]string
		up, push string
	}{
		{"without remotes", nil, "origin", "origin"},
		{"with origin only", map[string]string{
			"origin":    "git@github.com:me/n.git",
			"upstreams": "git@github.com:o/x.git",
			"forked":    "git@github.com:me/x.git",
		}, "origin", "origin"},
		{"with upstream and fork", map[string]string{
			"origin":   "git@github.com:me/n.git",
			"upstream": "git@github.com:o/n.git",
			"fork":     "git@github.com:bot/n.git",
		}, "upstream", "fork"},
	} {
		stubRemotes(e, tc.urls)
		if up, push := e.upstreamRemote(e.dir), e.pushRemote(e.dir); up != tc.up || push != tc.push {
			t.Errorf("%s: upstream %q, push %q, want %s and %s", tc.name, up, push, tc.up, tc.push)
		}
	}
}

func TestGraphQLTargetsUpstreamHost(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	stubRemotes(e, map[string]string{"upstream": "https://ghe.example.com/o/n.git"})
	var gotHost, gotRepo string
	e.gh.GraphQL = func(_ context.Context, host, repo, _ string, _ map[string]string) ([]byte, error) {
		gotHost, gotRepo = host, repo
		return nil, errors.New("stop")
	}
	_, _ = e.fetchChanged(e, e.dir, "upstream", []int{1})
	if gotHost != "ghe.example.com" || gotRepo != "ghe.example.com/o/n" {
		t.Errorf("host, repo = %q, %q, want ghe.example.com and ghe.example.com/o/n", gotHost, gotRepo)
	}
}
