package gitremote

import (
	"os/exec"
	"testing"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestRepoSkipsSSHConfig(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	git(t, dir, "remote", "add", "fork", "git@github-work:me/n.git")
	if got := Repo(dir, "fork"); got != "me/n" {
		t.Errorf("Repo = %q, want me/n", got)
	}
	if got := Repo(dir, "missing"); got != "" {
		t.Errorf("Repo of a missing remote = %q, want empty", got)
	}
}
