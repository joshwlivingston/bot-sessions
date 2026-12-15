package main

import (
	"bytes"
	"maps"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func gitRepo(t *testing.T) (string, func(args ...string) string) {
	dir := t.TempDir()
	gitRun := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	gitRun("init", "-q")
	return dir, gitRun
}

func commit(gitRun func(args ...string) string, subject string) (full, short string) {
	gitRun("commit", "-q", "--allow-empty", "-m", subject)
	return gitRun("rev-parse", "HEAD"), gitRun("rev-parse", "--short", "HEAD")
}

func runCitest(t *testing.T, dir, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(dir, args, strings.NewReader(stdin), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestResultsKeepsOldestRun(t *testing.T) {
	t.Parallel()
	runs := "a success\nb cancelled\na failure\nc success\nd failed\n"
	got := results(strings.NewReader(runs))
	want := map[string]string{"a": "failure", "c": "success", "d": "failure"}
	if !maps.Equal(got, want) {
		t.Errorf("results = %v, want %v", got, want)
	}
}

func TestPick(t *testing.T) {
	t.Parallel()
	dir, gitRun := gitRepo(t)
	head, _ := commit(gitRun, "feat: first")
	for _, tt := range []struct{ runs, want string }{
		{head + " success\n", "sha=" + head + "\nrun=false\n"},
		{head + " failure\n", "sha=" + head + "\nrun=false\n"},
		{head + " cancelled\n", "sha=" + head + "\nrun=true\n"},
		{"", "sha=" + head + "\nrun=true\n"},
	} {
		code, stdout, stderr := runCitest(t, dir, tt.runs, "pick")
		if code != 0 || stdout != tt.want {
			t.Errorf("pick with runs %q = %d %q %q, want 0 %q", tt.runs, code, stdout, stderr, tt.want)
		}
	}
}

func TestChanges(t *testing.T) {
	t.Parallel()
	dir, gitRun := gitRepo(t)
	a, _ := commit(gitRun, "feat: first")
	b, bShort := commit(gitRun, "feat: second (#2)")
	c, cShort := commit(gitRun, "fix: third (#3)")
	for _, tt := range []struct{ runs, want string }{
		{
			c + " failure\n" + a + " success\n",
			"Commits since the last green run:\n" + cShort + " fix: third (#3)\n" + bShort + " feat: second (#2)\n\nPull requests:\n#3\n#2\n",
		},
		{
			c + " failure\n" + b + " success\n" + a + " success\n",
			"Commits since the last green run:\n" + cShort + " fix: third (#3)\n\nPull requests:\n#3\n",
		},
	} {
		code, stdout, stderr := runCitest(t, dir, tt.runs, "changes", c)
		if code != 0 || stdout != tt.want {
			t.Errorf("changes with runs %q = %d %q %q, want 0 %q", tt.runs, code, stdout, stderr, tt.want)
		}
	}
}

func TestChangesWithoutGreenRun(t *testing.T) {
	t.Parallel()
	dir, gitRun := gitRepo(t)
	commit(gitRun, "feat: first")
	c, cShort := commit(gitRun, "fix: second (#2)")
	code, stdout, stderr := runCitest(t, dir, c+" failure\n", "changes", c)
	want := "No earlier commit passed the scheduled tests.\n\nCommits:\n" + cShort + "\n"
	if code != 0 || stdout != want {
		t.Errorf("changes = %d %q %q, want 0 %q", code, stdout, stderr, want)
	}
}

func TestRunUsage(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{nil, {"pick", "x"}, {"changes"}, {"other"}} {
		code, stdout, stderr := runCitest(t, t.TempDir(), "", args...)
		if code != 2 || stdout != "" || stderr != "usage: citest pick | citest changes <sha>\n" {
			t.Errorf("run(%q) = %d %q %q, want 2 and the usage line", args, code, stdout, stderr)
		}
	}
}
