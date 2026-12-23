package approval

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/roborev"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// describeArgs describes args in dir, and fails when Describe refuses them.
func describeArgs(t *testing.T, dir, mode string, args ...string) Action {
	t.Helper()
	a, err := Describe(dir, args, mode, testCommands, nil)
	if err != nil {
		t.Fatalf("Describe(%q): %v", args, err)
	}
	return a
}

// refused fails unless Describe refuses args in dir.
func refused(t *testing.T, dir, mode string, args ...string) error {
	t.Helper()
	a, err := Describe(dir, args, mode, testCommands, nil)
	if err == nil {
		t.Fatalf("Describe(%q) = %q, want an error", args, a.Prompt)
	}
	return err
}

func TestDescribeIssue(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "body.md"), "Line one.\n\n- item\n")
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"bot-sessions-issue", []string{"issue", "--repo", "o/r", "--title", "Fix the thing", "--label", "bug", "--label", "docs", "--body-file", "body.md", "--blocked-by", "84", "--blocked-by", "a/b#12", "--parent", "135"}},
		{"bot-sessions-issue-short-flags", []string{"issue", "-R", "o/r", "-t", "Fix the thing", "-F", "body.md", "-l", "bug", "-l", "docs", "-B", "84", "-B", "a/b#12", "-P", "135"}},
		{"bot-sessions-issue-quote", []string{"issue", "--repo", "o/r", "--title", `a "b" c`, "--body-file", "body.md"}},
		{"bot-sessions-issue-create-removed", []string{"issue", "create", "--title", "T", "--body-file", "body.md"}},
		{"bot-sessions-issue-bad-flags", []string{"issue", "--title", "T", "--body-file", "body.md", "--parent", "x"}},
		{"bot-sessions-issue-single-dash", []string{"issue", "-title", "x", "--body-file", "body.md"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertGolden(t, "approval-"+tc.name, describeArgs(t, dir, "draft", tc.args...).Prompt)
		})
	}
	a := describeArgs(t, dir, "draft", "issue", "--repo", "o/r", "-t", "T", "-F", "body.md")
	if got, want := a.Targets.Files[filepath.Join(dir, "body.md")], "Line one.\n\n- item\n"; got != want || len(a.Targets.Files) != 1 {
		t.Errorf("files = %q, want only body.md with %q", a.Targets.Files, want)
	}
	if len(a.Drafts) != 1 || a.Drafts[0].Titles[0].Text != "T" || a.Drafts[0].Bodies[0].Text != "Line one.\n\n- item\n" || !a.Drafts[0].Bodies[0].Known {
		t.Errorf("drafts = %+v, want title T and the known body", a.Drafts)
	}
	t.Run("carriage returns", func(t *testing.T) {
		writeFile(t, filepath.Join(dir, "crlf.md"), "one\r\n\r\ntwo\r\n")
		if got, want := describeArgs(t, dir, "draft", "issue", "--repo", "o/r", "-t", "T", "-F", "crlf.md").Prompt, "Action: bot-sessions issue\nRepository: o/r\nTitle: T\nLabels: bot-sessions\nBody (from crlf.md):\none\n\ntwo"; got != want {
			t.Errorf("prompt = %q, want %q", got, want)
		}
	})
	t.Run("missing body", func(t *testing.T) {
		a := describeArgs(t, dir, "draft", "issue", "--repo", "o/r", "-t", "T", "-F", "nope.md")
		if want := "Body (from nope.md):\n(" + filepath.Join(dir, "nope.md") + " is missing)"; !strings.Contains(a.Prompt, want) || a.Drafts[0].Bodies[0].Known || len(a.Targets.Files) != 0 {
			t.Errorf("action = %+v, want %q and an unknown body", a, want)
		}
	})
	t.Run("standard input", func(t *testing.T) {
		a := describeArgs(t, dir, "draft", "issue", "--repo", "o/r", "-t", "T", "-F", "-")
		if !strings.Contains(a.Prompt, "--body-file can't read standard input; write the body to a file") || len(a.Drafts) != 0 || Unreadable(a) != "" {
			t.Errorf("action = %+v, want the prompt to name the refused standard input, without drafts", a)
		}
	})
	for _, mode := range []string{"", "plan", "build"} {
		t.Run("denied in mode "+mode, func(t *testing.T) {
			assertGolden(t, "approval-issue-create-denied", refused(t, dir, mode, "issue", "--title", "T", "--body-file", "body.md").Error())
		})
	}
	t.Run("help", func(t *testing.T) {
		_ = refused(t, dir, "draft", "issue", "--help")
	})
}

func TestDescribeGh(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "c.md"), "Line one.\n\n- item\n")
	writeFile(t, filepath.Join(dir, "d.md"), "other")
	a := describeArgs(t, dir, "build", "gh", "issue", "comment", "12", "--repo", "o/r", "--body-file", "c.md")
	assertGolden(t, "approval-bot-sessions-gh-comment", a.Prompt)
	if got := a.Targets.Files; len(got) != 1 || got[filepath.Join(dir, "c.md")] != "Line one.\n\n- item\n" {
		t.Errorf("files = %q, want only c.md", got)
	}
	if got := Unreadable(a); got != "" {
		t.Errorf("Unreadable = %q, want none for a readable file", got)
	}
	if got := Unreadable(describeArgs(t, dir, "build", "gh", "issue", "edit", "12", "--body-file", "-")); got != chatcheck.DenyUnknown+" "+chatcheck.DenyUnread {
		t.Errorf("standard input: Unreadable = %q, want the unread denial", got)
	}
	two := describeArgs(t, dir, "build", "gh", "api", "repos/o/r/issues/12/comments", "-F", "body=@c.md", "-F", "note=@d.md")
	if got := Unreadable(two); !strings.Contains(got, "gh reads only one standard input") || !strings.Contains(two.Prompt, "Problem: the command reads more than one file") || len(two.Targets.Files) != 0 {
		t.Errorf("two files: Unreadable = %q, prompt %q, files %q, want a denial and a Problem line", got, two.Prompt, two.Targets.Files)
	}
	if err := refused(t, dir, "build", "gh", "issue", "create", "--title", "T", "--body-file", "c.md"); err.Error() != session.DenyIssueCreate("build") {
		t.Errorf("issue create in a build session = %v, want the draft-only denial", err)
	}
	if a := describeArgs(t, dir, "draft", "gh", "issue", "create", "--repo", "o/r", "--title", "T", "--body-file", "c.md"); !strings.Contains(a.Prompt, "Touches: a new issue") {
		t.Errorf("issue create in a draft session = %q, want a prompt", a.Prompt)
	}
	if err := refused(t, dir, "build", "gh", "issue", "view", "12"); err.Error() != "bot-sessions gh issue view 12 runs without approval; run it in the shell" {
		t.Errorf("gh issue view = %v, want the shell refusal", err)
	}
}

func TestMatchesChangedFile(t *testing.T) {
	t.Setenv("GH_REPO", "")
	dir := t.TempDir()
	body := filepath.Join(dir, "body.md")
	writeFile(t, body, "first")
	a := describeArgs(t, dir, "draft", "issue", "--repo", "o/r", "--title", "T", "--body-file", "body.md")
	if !Matches(a, testCommands, dir, a.Args, "draft", nil) {
		t.Fatal("refused the unchanged body")
	}
	writeFile(t, body, "second")
	if Matches(a, testCommands, dir, a.Args, "draft", nil) {
		t.Error("accepted a changed body")
	}
	writeFile(t, body, "first")
	if Matches(a, testCommands, dir, append(a.Args, "--label", "x"), "draft", nil) {
		t.Error("accepted other arguments")
	}
	if Matches(a, testCommands, dir, a.Args, "build", nil) {
		t.Error("accepted an issue outside a draft session")
	}
}

func TestDescribeSessionCommands(t *testing.T) {
	t.Parallel()
	repo := branchRepo(t, "main")
	mustGit(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	fork := branchRepo(t, "main")
	mustGit(t, fork, "remote", "add", "origin", "https://github.com/me/r.git")
	mustGit(t, fork, "remote", "add", "upstream", "https://github.com/them/r.git")
	assertGolden(t, "approval-bot-sessions-build", describeArgs(t, fork, "draft", "build", "3").Prompt)
	for _, sub := range []string{"approve", "build", "end", "merge", "plan", "prune", "queue", "review"} {
		t.Run(sub, func(t *testing.T) {
			want := "Action: bot-sessions " + sub + "\nRepository: o/r (from the origin remote)\nArguments: #3"
			if got := describeArgs(t, repo, "draft", sub, "3").Prompt; !strings.Contains(got, want) {
				t.Errorf("prompt = %q, want it to contain %q", got, want)
			}
		})
	}
	const next = "Action: bot-sessions N (the next workflow step)\nRepository: o/r (from the origin remote)\n"
	for _, tc := range []struct {
		name, dir string
		args      []string
		want      string
	}{
		{"several numbers", repo, []string{"merge", "3", "4"}, "Arguments: #3, #4"},
		{"all", repo, []string{"approve", "--all"}, "Arguments: --all"},
		{"range", repo, []string{"380", "395:397"}, next + "Arguments: #380, issues #395 to #397"},
		{"reversed range", repo, []string{"merge", "400:395"}, "Arguments: 400:395"},
		{"mode", repo, []string{"--mode", "build", "3"}, next + "Arguments: --mode, build, #3"},
		{"draft label", repo, []string{"draft-1"}, next + "Arguments: draft-1"},
		{"next step for all", repo, []string{"--all"}, next + "Arguments: --all"},
		{"next step after a flag's value", repo, []string{"--agent", "codex", "42"}, next + "Arguments: --agent, codex, #42"},
		{"next step without a dry run", repo, []string{"--dry-run=false", "42"}, next + "Arguments: --dry-run=false, #42"},
		{"dry run with an unknown flag", repo, []string{"--dry-run", "--frob", "42"}, next + "Arguments: --dry-run, --frob, #42"},
		{"next step upstream", fork, []string{"42"}, "Action: bot-sessions N (the next workflow step)\nRepository: them/r (from the upstream remote)\nArguments: #42"},
		{"without arguments", repo, []string{"prune"}, "Action: bot-sessions prune\nRepository: o/r (from the origin remote)\nArguments: none"},
		{"auto list", repo, []string{"plan", "3", "--auto", "submit,merge"}, "Arguments: #3, --auto, submit,merge\nAuto: for each issue, these commands run without a prompt: submit,merge"},
		{"empty auto list", repo, []string{"build", "3", "--auto="}, "Arguments: #3, --auto=\nAuto: for each issue, these commands run without a prompt: none; every command asks"},
		{"next step after the auto list", repo, []string{"--auto", "merge", "42"}, next + "Arguments: --auto, merge, #42\nAuto: for each issue, these commands run without a prompt: merge"},
		{"upstream remote", fork, []string{"merge", "3"}, "Repository: them/r (from the upstream remote)"},
		{"end upstream", fork, []string{"end", "3"}, "Action: bot-sessions end\nRepository: them/r (from the upstream remote)\nArguments: #3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := describeArgs(t, tc.dir, "draft", tc.args...).Prompt; !strings.Contains(got, tc.want) {
				t.Errorf("prompt = %q, want it to contain %q", got, tc.want)
			}
		})
	}
	for _, args := range [][]string{
		nil,
		{"-h"},
		{"--help"},
		{"--version"},
		{"-v"},
		{"merge", "-h"},
		{"merge", "--help"},
		{"build", "--help"},
		{"status"},
		{"wait", "3"},
		{"review-branch"},
		{"draft", "x"},
		{"--agent", "codex", "status"},
		{"--dry-run", "--", "status"},
		{"--dry-run", "42"},
		{"-n", "42"},
		{"--dry-run", "--all"},
		{"-n", "--all"},
		{"-ny", "42"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			_ = refused(t, repo, "draft", args...)
		})
	}
}

func TestDescribeHandOff(t *testing.T) {
	t.Parallel()
	repo := branchRepo(t, "main")
	const line = "Session: when this session's step is done and no other command waits for its tab, the session closes after this turn and the command runs in its tab; otherwise the command runs at once"
	const endLine = "Session: when the command names this session, its step is done and no other command waits for its tab, the session closes after this turn and the command runs in its tab; otherwise the command runs at once"
	for _, tc := range []struct {
		name, mode string
		args       []string
		want       string
	}{
		{"plan in a session", "draft", []string{"plan", "50"}, line},
		{"next step in a session", "plan", []string{"50"}, line},
		{"next step outside a session", "", []string{"50"}, ""},
		{"restart in a session", "build", []string{"restart", "--mode", "review", "14"}, line},
		{"restart that doesn't parse", "build", []string{"restart", "14", "--mode"}, ""},
		{"approve in a session", "draft", []string{"approve", "50"}, ""},
		{"plan outside a session", "", []string{"plan", "50"}, ""},
		{"end in a session", "build", []string{"end", "draft-22"}, endLine},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prompt := describeArgs(t, repo, tc.mode, tc.args...).Prompt
			var got string
			for l := range strings.SplitSeq(prompt, "\n") {
				if strings.HasPrefix(l, "Session: ") {
					got = l
				}
			}
			if got != tc.want {
				t.Errorf("prompt = %q, want the session line %q", prompt, tc.want)
			}
		})
	}
}

func TestDescribeSetupDraft(t *testing.T) {
	t.Parallel()
	repo := branchRepo(t, "main")
	mustGit(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	file := filepath.Join(t.TempDir(), "finding.md")
	writeFile(t, file, "Add the bug label.\n")
	const head = "Action: bot-sessions draft\nRepository: o/r (from the origin remote)\n"
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"message", []string{"draft", "Add the bug label."}, head + "Message:\nAdd the bug label."},
		{"file", []string{"draft", "--file", file}, head + "File: " + file + "\nMessage:\nAdd the bug label."},
		{"codex args", []string{"draft", "--agent", "codex", "--agent-args", "--model gpt-5", "Add the bug label."}, head + "Agent: codex\nAgent flags: --model gpt-5\nMessage:\nAdd the bug label."},
		{"claude args", []string{"draft", "--agent-args", "--model opus", "Add the bug label."}, head + "Agent flags: --model opus\nMessage:\nAdd the bug label."},
		{"auto", []string{"draft", "--auto", "merge, end", "Add the bug label."}, head + "Auto list: merge, end; written to plans/N.auto for each issue that the session files\nMessage:\nAdd the bug label."},
		{"empty auto", []string{"draft", "--auto=", "Add the bug label."}, head + "Auto list: empty; written to plans/N.auto for each issue that the session files\nMessage:\nAdd the bug label."},
		{"two messages", []string{"draft", "Add", "label"}, head + "Problem: the command gives 2 messages, and bot-sessions draft takes one"},
		{"message and file", []string{"draft", "--file", file, "x"}, head + "Problem: the command gives a message and --file, and bot-sessions draft refuses both"},
		{"nothing", []string{"draft"}, head + "Problem: the command lacks a message and --file, and bot-sessions draft refuses it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := describeArgs(t, repo, session.SetupMode, tc.args...).Prompt; got != tc.want {
				t.Errorf("prompt = %q, want %q", got, tc.want)
			}
		})
	}
	if got := describeArgs(t, repo, session.SetupMode, "draft", "--file", file).Targets.Files[file]; got != "Add the bug label.\n" {
		t.Errorf("recorded file = %q, want the finding", got)
	}
	_ = refused(t, repo, session.SetupMode, "draft", "-h")
	_ = refused(t, repo, "build", "draft", "Add the bug label.")
	want := head + "Auto list: merge; written to plans/N.auto for each issue that the session files\nMessage:\nAdd the bug label."
	if got := describeArgs(t, repo, "build", "draft", "--auto", "merge", "Add the bug label.").Prompt; got != want {
		t.Errorf("draft --auto in a build session: prompt = %q, want %q", got, want)
	}
}

func TestDescribeSubmit(t *testing.T) {
	t.Parallel()
	repo := branchRepo(t, "main")
	// The draft's path comes from git worktree list.
	top, err := exec.Command("git", "-C", repo, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatal(err)
	}
	repo = filepath.FromSlash(strings.TrimSpace(string(top)))
	mustGit(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	mustGit(t, repo, "worktree", "add", "-q", "-b", "feat/x", session.IssueDir(repo, 3))
	// The prompt finds issue worktrees only under session.WorktreesFolder.
	mustGit(t, repo, "worktree", "add", "-q", "-b", "feat/y", filepath.Join(repo, ".claude", "worktrees", "issue-6"))
	if err := os.Mkdir(filepath.Join(repo, "plans"), 0o755); err != nil {
		t.Fatal(err)
	}
	draft := "feat: add x\r\n\r\nAdds x.\r\n\r\nCloses #3.\r\n"
	writeFile(t, filepath.Join(repo, "plans", "3.pr.md"), draft)
	// Issue 5's draft outlived its worktree, so submit --all leaves it out.
	writeFile(t, filepath.Join(repo, "plans", "5.pr.md"), "feat: add y\n\nCloses #5.\n")
	writeFile(t, filepath.Join(repo, "plans", "6.pr.md"), "feat: add z\n\nCloses #6.\n")
	writeFile(t, filepath.Join(repo, "plans", "7.pr.md"), "feat: add w\nCloses #7.\n")
	shown := "Action: bot-sessions submit\nRepository: o/r (from the origin remote)\nArguments: %s\nIssue: #3\nPush: feat/x to origin (o/r)\nTitle: feat: add x\nBody:\nAdds x.\n\nCloses #3."
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"number", []string{"submit", "3"}, strings.Replace(shown, "%s", "#3", 1)},
		{"all", []string{"submit", "--all"}, strings.Replace(shown, "%s", "--all", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := describeArgs(t, repo, "build", tc.args...)
			if a.Prompt != tc.want {
				t.Errorf("prompt = %q, want %q", a.Prompt, tc.want)
			}
			if got := a.Targets.Files[filepath.Join(repo, "plans", "3.pr.md")]; got != draft {
				t.Errorf("recorded draft = %q, want %q", got, draft)
			}
			if len(a.Drafts) != 1 || a.Drafts[0].Titles[0].Text != "feat: add x" || !a.Drafts[0].Bodies[0].Known {
				t.Errorf("drafts = %+v, want the known title and body", a.Drafts)
			}
			if want := []string{"Issue: #3", "Base: main"}; len(a.Drafts) == 1 && !slices.Equal(a.Drafts[0].Details, want) {
				t.Errorf("details = %q, want %q", a.Drafts[0].Details, want)
			}
		})
	}
	t.Run("worktree under .claude/worktrees", func(t *testing.T) {
		if want := "Push: (git lists no worktree for #6, so submit stops for it) to origin"; !strings.Contains(describeArgs(t, repo, "build", "submit", "6").Prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	})
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"missing draft", []string{"submit", "4"}, "4.pr.md, which bot-sessions can't read"},
		{"unparsable draft", []string{"submit", "7"}, filepath.Join(repo, "plans", "7.pr.md") + ", which bot-sessions can't parse (a blank line must follow the title)"},
		{"range", []string{"submit", "3:4"}, "comes from a range"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := describeArgs(t, repo, "build", tc.args...)
			if len(a.Drafts) != 1 || a.Drafts[0].Titles[0].Known || !strings.Contains(a.Drafts[0].Titles[0].Source, tc.want) {
				t.Errorf("drafts = %+v, want an unknown title that %s", a.Drafts, tc.want)
			}
		})
	}
	_ = refused(t, repo, "build", "submit", "-h")
}

func TestDescribeRestart(t *testing.T) {
	t.Parallel()
	repo := branchRepo(t, "main")
	other := t.TempDir()
	got := describeArgs(t, other, "build", "restart", "14", "--mode", "plan", "--reason", "The plan misses Windows.").Prompt
	for _, want := range []string{"Action: bot-sessions restart\n", "Folder: " + filepath.Clean(other) + "\n", "Numbers: #14\n", "Mode: plan\n", "Reason:\nThe plan misses Windows."} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt = %q, want it to contain %q", got, want)
		}
	}
	got = describeArgs(t, repo, "build", "restart", "14", "16").Prompt
	if want := "Numbers: #14, #16\nMode: each session's current mode"; !strings.Contains(got, want) || strings.Contains(got, "Reason") {
		t.Errorf("prompt = %q, want it to contain %q, without Reason", got, want)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"restart", "14:16"}, "Numbers: issues #14 to #16\n"},
		{[]string{"restart", "14", "--mode"}, "Problem: the arguments don't parse"},
	} {
		if got := describeArgs(t, repo, "build", tc.args...).Prompt; !strings.Contains(got, tc.want) {
			t.Errorf("%q: prompt = %q, want it to contain %q", tc.args, got, tc.want)
		}
	}
	_ = refused(t, repo, "build", "restart", "-h")
	if got, want := describeArgs(t, repo, "build", "restart", "14", "--mode", "plan", "--fresh").Prompt, "Problem: the arguments don't parse (unknown flag: --fresh)"; !strings.Contains(got, want) {
		t.Errorf("restart --fresh: prompt = %q, want it to contain %q", got, want)
	}
}

func TestDescribeReplan(t *testing.T) {
	t.Parallel()
	repo := branchRepo(t, "main")
	mustGit(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	got := describeArgs(t, repo, "build", "replan", "14", "--reason", "The issue changed.").Prompt
	assertGolden(t, "approval-replan", strings.ReplaceAll(got, filepath.Clean(repo), "<dir>"))
	_ = refused(t, repo, "build", "replan", "-h")
}

func TestDescribeReviewGate(t *testing.T) {
	cwd, other := branchRepo(t, "main"), t.TempDir()
	mustGit(t, cwd, "remote", "add", "origin", "https://github.com/o/r.git")
	var lookedIn string
	old := findJob
	t.Cleanup(func() { findJob = old })
	findJob = func(dir string, id int) (roborev.Job, error) {
		lookedIn = dir
		if id != 4 {
			return roborev.Job{}, errors.New("roborev list: exit status 1: daemon is not running")
		}
		return roborev.Job{ID: 4, Status: "failed", WorktreePath: filepath.Join(dir, "issue-14"), GitRef: "dba83c31e77cf9bd0c8b929ca90e55655523c0a3", Error: "agent: claude exited:\nexit status 1 (stderr: )"}, nil
	}
	assertGolden(t, "approval-review-gate-skip", describeArgs(t, cwd, "build", "review-gate", "--skip", "4").Prompt)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"equals sign", []string{"review-gate", "--skip=4"}, "Job: 4\nRef: dba83c31e77cf9bd0c8b929ca90e55655523c0a3"},
		{"lookup error", []string{"review-gate", "--skip", "9"}, "Job: 9\nProblem: bot-sessions can't look the job up (roborev list: exit status 1: daemon is not running)"},
		{"bad flags", []string{"review-gate", "--skip", "x"}, "Problem: the arguments don't parse"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := describeArgs(t, cwd, "build", tc.args...).Prompt; !strings.Contains(got, tc.want) {
				t.Errorf("prompt = %q, want it to contain %q", got, tc.want)
			}
		})
	}
	describeArgs(t, other, "build", "review-gate", "--skip", "4")
	if lookedIn != filepath.Clean(other) {
		t.Errorf("roborev list ran in %q, want %q", lookedIn, other)
	}
	for _, args := range [][]string{{"review-gate"}, {"review-gate", "--branch"}, {"review-gate", "-h"}, {"review-gate", "--skip", "4", "--help"}} {
		_ = refused(t, cwd, "build", args...)
	}
}

func TestDescribeTargets(t *testing.T) {
	t.Setenv("GH_REPO", "")
	repo := branchRepo(t, "main")
	mustGit(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	writeFile(t, filepath.Join(repo, "body.md"), "Body.\n")
	resolve := func(_ string, args []string) (Targets, error) {
		if args[0] == "plan" || args[0] == "issue" {
			return Targets{}, errors.New("no such issue")
		}
		return Targets{Issues: []int{3}, Details: "Issues: #3", Auto: true}, nil
	}
	a, err := Describe(repo, []string{"merge", "3"}, "build", testCommands, resolve)
	if err != nil || !strings.HasSuffix(a.Prompt, "\nArguments: #3\nIssues: #3") || !a.Targets.Auto || len(a.Targets.Issues) != 1 {
		t.Errorf("merge: action = %+v, %v, want the details and the targets", a, err)
	}
	if _, err := Describe(repo, []string{"plan", "3"}, "build", testCommands, resolve); err == nil || err.Error() != "bot-sessions approval couldn't resolve the targets for plan. no such issue" {
		t.Errorf("plan: error = %v, want the resolve error", err)
	}
	// bot-sessions issue selects no issues, so a resolve error leaves it to
	// ask.
	a, err = Describe(repo, []string{"issue", "-t", "T", "-F", "body.md"}, "draft", testCommands, resolve)
	if err != nil || a.Targets.Auto || len(a.Targets.Files) != 1 {
		t.Errorf("issue: action = %+v, %v, want a prompt that asks", a, err)
	}
}

func TestDescribeAutoProblem(t *testing.T) {
	t.Setenv("GH_REPO", "")
	repo := branchRepo(t, "main")
	mustGit(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	writeFile(t, filepath.Join(repo, "body.md"), "Body.\n")
	const problem = `/r/plans/3.auto line 2: "nope" isn't a command that approval asks about`
	for _, tt := range []struct {
		name    string
		mode    string
		problem string
		args    []string
	}{
		{"plan", "build", problem, []string{"plan", "3"}},
		{"issue", "draft", problem, []string{"issue", "-t", "T", "-F", "body.md"}},
		{"plan without a problem", "build", "", []string{"plan", "3"}},
	} {
		resolve := func(string, []string) (Targets, error) {
			return Targets{AutoProblem: tt.problem}, nil
		}
		a, err := Describe(repo, tt.args, tt.mode, testCommands, resolve)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		has := strings.Contains(a.Prompt, "\nProblem: "+problem)
		if has != (tt.problem != "") || strings.Contains(a.Prompt, "Problem:") != has {
			t.Errorf("%s: prompt = %q, want the Problem line %v", tt.name, a.Prompt, tt.problem != "")
		}
	}
}
