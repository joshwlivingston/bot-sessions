package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
)

// branchReviewRepo is a repository with an origin and the branch feat/x,
// which adds one file. It returns the repository as git prints it, and
// HEAD's sha.
func branchReviewRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := newRepo(t)
	addOrigin(t, dir)
	mustGit(t, dir, "checkout", "-q", "-b", "feat/x")
	writeFile(t, filepath.Join(dir, "a.txt"), "a\n")
	commitAll(t, dir, "feat: add a")
	setSessionsDir(t)
	// Start records the path that git prints, which may differ from the
	// temporary folder's short or linked form.
	top := filepath.FromSlash(strings.TrimSpace(mustGit(t, dir, "rev-parse", "--show-toplevel")))
	return top, strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
}

type fakeBranchReview struct {
	prs    []branchPR
	issues []int
	prompt string
	label  string
	dir    string
}

func (f *fakeBranchReview) install(t *testing.T) {
	t.Helper()
	oldList, oldFetch, oldRun := listBranchPRs, fetchIssueTexts, enqueueRun
	t.Cleanup(func() { listBranchPRs, fetchIssueTexts, enqueueRun = oldList, oldFetch, oldRun })
	listBranchPRs = func(_, _, branch string) ([]branchPR, error) {
		if branch != "feat/x" {
			t.Errorf("branch = %q, want feat/x", branch)
		}
		return f.prs, nil
	}
	fetchIssueTexts = func(_, _ string, issues []int) ([]issueText, error) {
		f.issues = issues
		var texts []issueText
		for _, n := range issues {
			texts = append(texts, issueText{Number: n, Title: "Title", Body: "Body"})
		}
		return texts, nil
	}
	enqueueRun = func(dir, prompt, label string) (int, error) {
		f.dir, f.prompt, f.label = dir, prompt, label
		return 42, nil
	}
}

func runReviewBranchIn(t *testing.T, dir string) (int, string, string) {
	t.Helper()
	t.Chdir(dir)
	var stdout, stderr bytes.Buffer
	code := run([]string{"review-branch"}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestBranchReviewPrompt(t *testing.T) {
	withCriteria := issueText{Number: 7, Title: "Export to CSV", Body: "Reports export to CSV.\n\n## Acceptance criteria\n\n- [ ] `report --csv` prints CSV.\n"}
	comment := issueComment{Body: "Quote every field."}
	comment.Author.Login = "octo"
	withCriteria.Comments = []issueComment{comment}
	withoutCriteria := issueText{Number: 8, Title: "Fix a typo", Body: "The README spells receive as recieve."}
	got := branchReviewPrompt([]issueText{withCriteria, withoutCriteria}, "origin/main", "abc123", "diff --git a/a.md b/a.md\n+````go\n+x\n+````")
	assertGolden(t, "branch-review-prompt", got)
}

func TestParseBranchPRs(t *testing.T) {
	out := `[
		{"number": 30, "headRepositoryOwner": {"login": "Me"}, "closingIssuesReferences": [
			{"number": 12, "repository": {"name": "r", "owner": {"login": "o"}}},
			{"number": 5, "repository": {"name": "other", "owner": {"login": "o"}}}
		]},
		{"number": 31, "headRepositoryOwner": {"login": "someone"}, "closingIssuesReferences": [
			{"number": 14, "repository": {"name": "r", "owner": {"login": "o"}}}
		]}
	]`
	got, err := parseBranchPRs([]byte(out), "O/R", "me")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].number != 30 || !slices.Equal(got[0].issues, []int{12}) {
		t.Errorf("prs = %+v, want PR 30 closing [12]", got)
	}
}

func TestReviewBranchUsesThePullRequestsIssues(t *testing.T) {
	dir, head := branchReviewRepo(t)
	addRecord(t, sessionRecord{Issue: 9, Mode: "execute", Worktree: dir})
	f := &fakeBranchReview{prs: []branchPR{{number: 30, issues: []int{12, 14}}}}
	f.install(t)
	code, stdout, stderr := runReviewBranchIn(t, dir)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !slices.Equal(f.issues, []int{12, 14}) {
		t.Errorf("issues = %v, want [12 14]", f.issues)
	}
	if f.label != "branch-review:"+head {
		t.Errorf("label = %q, want branch-review:%s", f.label, head)
	}
	if !samePath(f.dir, dir) {
		t.Errorf("roborev ran in %q, want %q", f.dir, dir)
	}
	if !strings.Contains(f.prompt, "+a\n") || !strings.Contains(f.prompt, "## Diff from origin/main to "+head) {
		t.Errorf("prompt lacks the branch's diff:\n%s", f.prompt)
	}
	want := "queued branch review 42 of feat/x at " + head[:7] + " against #12, #14\nrun: roborev wait --job 42\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestReviewBranchWithoutPullRequestUsesTheSessionsIssue(t *testing.T) {
	dir, _ := branchReviewRepo(t)
	addRecord(t, sessionRecord{Issue: 9, Mode: "execute", Worktree: dir})
	f := &fakeBranchReview{}
	f.install(t)
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runReviewBranchIn(t, sub); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !slices.Equal(f.issues, []int{9}) {
		t.Errorf("issues = %v, want [9]", f.issues)
	}
}

func TestReviewBranchRefuses(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T, dir string)
		prs     []branchPR
		want    string
	}{
		{
			name:    "detached HEAD",
			prepare: func(t *testing.T, dir string) { mustGit(t, dir, "checkout", "-q", "--detach") },
			want:    "bot-sessions review-branch: HEAD is detached; check out the issue's branch, because roborev files each review under a branch\n",
		},
		{
			name:    "uncommitted changes",
			prepare: func(t *testing.T, dir string) { writeFile(t, filepath.Join(dir, "a.txt"), "b\n") },
			want:    "bot-sessions review-branch: the worktree has uncommitted changes; commit each fix first, because the review covers commits only\n",
		},
		{
			name: "no pull request or session",
			want: "has no recorded session; open a pull request that closes the issue\n",
		},
		{
			name: "several pull requests",
			prs:  []branchPR{{number: 30, issues: []int{12}}, {number: 31, issues: []int{12}}},
			want: "bot-sessions review-branch: feat/x is the head of several open pull requests: #30, #31\n",
		},
		{
			name: "pull request without issues",
			prs:  []branchPR{{number: 30}},
			want: "bot-sessions review-branch: PR #30 closes no issue in this repository; add Closes #N to its body\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _ := branchReviewRepo(t)
			if tc.prepare != nil {
				tc.prepare(t, dir)
			}
			f := &fakeBranchReview{prs: tc.prs}
			f.install(t)
			code, stdout, stderr := runReviewBranchIn(t, dir)
			if code != 1 || stdout != "" || !strings.HasSuffix(stderr, tc.want) {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1 and a stderr ending %q", code, stdout, stderr, tc.want)
			}
		})
	}
}

func TestGhJSONQuotesExitStatusAndStderr(t *testing.T) {
	dir := newRepo(t)
	mustGit(t, dir, "remote", "add", "origin", "https://github.com/o/r.git")
	old := gh.Command
	t.Cleanup(func() { gh.Command = old })
	gh.Command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "nosuchref")
		cmd.Dir = dir
		return cmd
	}
	var v []int
	err := ghJSON(dir, "origin", &v, "pr", "list")
	if want := "gh pr list: exit status 128: fatal: Needed a single revision"; err == nil || err.Error() != want {
		t.Errorf("ghJSON = %v, want %q", err, want)
	}
	gh.Command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "git", "-c", "x.y=[1]", "config", "x.y")
	}
	if err := ghJSON(dir, "origin", &v, "pr", "list"); err != nil || len(v) != 1 || v[0] != 1 {
		t.Errorf("ghJSON on success = %v, %v, want [1]", v, err)
	}
}
