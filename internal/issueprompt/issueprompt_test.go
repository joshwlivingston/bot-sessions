package issueprompt

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
)

// call is a Call for args whose words the shell leaves as written, with the
// body file read as body.
func call(dir, body string, args ...string) Call {
	return Call{
		Args:       args,
		ArgExpands: make([]bool, len(args)),
		Dir:        dir,
		Body:       func(string) (string, bool) { return body, true },
	}
}

func TestDescribe(t *testing.T) {
	t.Parallel()
	got, draft := Describe(call("", "Line one.\r\n", "--repo", "o/r", "-t", "Fix the thing", "-F", "body.md", "-l", "bug", "-l", "docs", "-B", "84", "-B", "a/b#12", "-P", "135"))
	want := "Action: bot-sessions issue create\nRepository: o/r\nTitle: Fix the thing\nLabels: bug, docs, bot-sessions\nBody (from body.md):\nLine one.\nBlocked by: #84, a/b#12\nParent: #135"
	if got != want {
		t.Errorf("prompt = %q, want %q", got, want)
	}
	wantDraft := chatcheck.Draft{Action: "bot-sessions issue create", Repo: "o/r", Titles: []chatcheck.Text{{Text: "Fix the thing", Known: true}}, Bodies: []chatcheck.Text{{Text: "Line one.\r\n", Known: true}}}
	if draft == nil || draft.Action != wantDraft.Action || draft.Repo != wantDraft.Repo || draft.Titles[0] != wantDraft.Titles[0] || draft.Bodies[0] != wantDraft.Bodies[0] {
		t.Errorf("draft = %+v, want %+v", draft, wantDraft)
	}
}

func TestDescribeProblems(t *testing.T) {
	t.Parallel()
	expanded := call("", "", "--title", "$X", "--help")
	expanded.Expanded = true
	expanded.Warnings = []string{"the shell expands some of the arguments"}
	for _, tc := range []struct {
		name string
		call Call
		want string
	}{
		{"help", call("", "", "--help"), ""},
		{"bad flags", call("", "", "--title", "T", "--body-file", "b.md", "--parent", "x"), "Action: bot-sessions issue create\nProblem: the arguments don't parse (--parent \"x\" is not a number), so the command files nothing"},
		{"expanded help", expanded, "Action: bot-sessions issue create\nWarning: the shell expands some of the arguments\nProblem: the arguments as written ask for help, but the expanded command may file an issue"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, draft := Describe(tc.call); got != tc.want || draft != nil {
				t.Errorf("Describe = %q, %+v, want %q and no draft", got, draft, tc.want)
			}
		})
	}
}

func TestDescribeUnknownTexts(t *testing.T) {
	t.Parallel()
	args := []string{"--repo", "o/r", "--title", "$T", "--body-file", "b.md"}
	expandsTitle := call("", "Body.", args...)
	expandsTitle.ArgExpands = []bool{false, false, false, true, false, false}
	dirExpands := call("", "Body.", args...)
	dirExpands.DirExpands = true
	unread := call("", "(b.md is missing)", args...)
	unread.Body = func(string) (string, bool) { return "(b.md is missing)", false }
	for _, tc := range []struct {
		name               string
		call               Call
		titleKnown, bodyOK bool
	}{
		{"control", call("", "Body.", args...), true, true},
		{"expanded title", expandsTitle, false, true},
		{"expanded folder", dirExpands, true, false},
		{"unread body", unread, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, draft := Describe(tc.call)
			if draft.Titles[0].Known != tc.titleKnown || draft.Bodies[0].Known != tc.bodyOK {
				t.Errorf("draft = %+v, want title known %v and body known %v", draft, tc.titleKnown, tc.bodyOK)
			}
		})
	}
}

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestIssueRepo(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	repo := t.TempDir()
	mustGit(t, repo, "init", "-q")
	mustGit(t, repo, "remote", "add", "origin", "git@github.com:own/app.git")
	fork := t.TempDir()
	mustGit(t, fork, "init", "-q")
	mustGit(t, fork, "remote", "add", "origin", "https://github.com/me/app.git")
	mustGit(t, fork, "remote", "add", "upstream", "https://github.com/them/app.git")
	prompt := func(c Call) string {
		got, _ := Describe(c)
		return got
	}
	withEnv := func(c Call, repo string, set bool) Call {
		c.EnvRepo, c.GhRepoSet = repo, set
		return c
	}
	create := []string{"-t", "T", "-F", "b.md"}
	for _, tc := range []struct {
		name string
		call Call
		want string
	}{
		{"repo flag", call(repo, "", append(create, "--repo", "o/r")...), "Repository: o/r\n"},
		{"GH_REPO assignment", withEnv(call(dir, "", create...), "o/env", false), "Repository: o/env\n"},
		{"origin remote", call(repo, "", create...), "Repository: own/app (from the origin remote)\n"},
		{"upstream before origin", call(fork, "", create...), "Repository: them/app (from the upstream remote)\n"},
		{"unknown repository", call(dir, "", create...), "Repository: unknown; gh picks it from the folder " + dir + "\n"},
		{"GH_REPO set earlier in the line", withEnv(call(repo, "", create...), "", true), "Repository: unknown; an earlier command in the line sets GH_REPO\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := prompt(tc.call); !strings.Contains(got, tc.want) {
				t.Errorf("prompt = %q, want it to contain %q", got, tc.want)
			}
		})
	}
	t.Run("gh repo set-default", func(t *testing.T) {
		mustGit(t, fork, "config", "remote.origin.gh-resolved", "base")
		if got, want := prompt(call(fork, "", create...)), "Repository: me/app (set with gh repo set-default)\n"; !strings.Contains(got, want) {
			t.Errorf("prompt = %q, want it to contain %q", got, want)
		}
	})
	t.Run("GH_REPO environment variable", func(t *testing.T) {
		t.Setenv("GH_REPO", "o/fromenv")
		if got, want := prompt(call(repo, "", create...)), "Repository: o/fromenv\n"; !strings.Contains(got, want) {
			t.Errorf("prompt = %q, want it to contain %q", got, want)
		}
	})
}
