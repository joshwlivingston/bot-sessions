package main

import "testing"

func TestRemoteGitHubRepo(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	for _, tc := range []struct{ url, host, nwo string }{
		{"git@github.com:o/n.git", "github.com", "o/n"},
		{"ssh://git@ghe.example.com:2222/o/n", "ghe.example.com", "o/n"},
		{"https://github.com/o/n/", "github.com", "o/n"},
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
