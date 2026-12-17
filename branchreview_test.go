package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// branchReviewRepo is a repository with an origin and the branch feat/x,
// which adds one file. It returns the repository as git prints it, and
// HEAD's sha.
func branchReviewRepo(t *testing.T) (*env, string, string) {
	t.Helper()
	dir, _ := newOriginRepo(t)
	e := testEnv(t, dir)
	mustGit(t, dir, "checkout", "-q", "-b", "feat/x")
	writeFile(t, filepath.Join(dir, "a.txt"), "a\n")
	commitAll(t, dir, "feat: add a")
	setSessionsDir(t, e)
	// Start records the path that git prints, which may differ from the
	// temporary folder's short or linked form.
	top := filepath.FromSlash(strings.TrimSpace(mustGit(t, dir, "rev-parse", "--show-toplevel")))
	return e, top, strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
}

type fakeBranchReview struct {
	prs    []gh.BranchPR
	issues []int
	prompt string
	label  string
	dir    string
	// roborevArgs holds the flags for roborev run.
	roborevArgs []string
	queued      bool
}

func (f *fakeBranchReview) install(t *testing.T, e *env) {
	t.Helper()
	e.listBranchPRs = func(_ *env, _, _, branch string) ([]gh.BranchPR, error) {
		if branch != "feat/x" {
			t.Errorf("branch = %q, want feat/x", branch)
		}
		return f.prs, nil
	}
	e.fetchIssueTexts = func(_ *env, _, _ string, issues []int) ([]gh.IssueThread, error) {
		f.issues = issues
		var texts []gh.IssueThread
		for _, n := range issues {
			texts = append(texts, gh.IssueThread{Number: n, Title: "Title", Body: "Body"})
		}
		return texts, nil
	}
	e.enqueueRun = func(e *env, dir, prompt, label string) (int, error) {
		f.dir, f.prompt, f.label, f.roborevArgs, f.queued = dir, prompt, label, e.roborevArgs, true
		return 42, nil
	}
}

func runReviewBranchIn(t *testing.T, e *env, dir string, args ...string) (int, string, string) {
	t.Helper()
	e.moveTo(dir)
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"review-branch"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestBranchReviewPrompt(t *testing.T) {
	t.Parallel()
	withCriteria := gh.IssueThread{Number: 7, Title: "Export to CSV", Body: "Reports export to CSV.\n\n## Acceptance criteria\n\n- [ ] `report --csv` prints CSV.\n"}
	comment := gh.Comment{Body: "Quote every field."}
	comment.Author.Login = "octo"
	withCriteria.Comments = []gh.Comment{comment}
	withoutCriteria := gh.IssueThread{Number: 8, Title: "Fix a typo", Body: "The README spells receive as recieve."}
	pr := gh.BranchPR{Number: 30, Title: "feat: export reports to CSV", Body: "`report --csv` prints CSV.\n\nCloses #7\n"}
	got := branchReviewPrompt(pr, "feat/csv", []gh.IssueThread{withCriteria, withoutCriteria}, "origin/main", "abc123", "diff --git a/a.md b/a.md\n+````go\n+x\n+````")
	assertGolden(t, "branch-review-prompt", got)
}

func TestReviewBranchUsesThePullRequestsIssues(t *testing.T) {
	t.Parallel()
	e, dir, head := branchReviewRepo(t)
	addRecord(t, e, session.Session{Issue: 9, Mode: "build", Worktree: dir})
	f := &fakeBranchReview{prs: []gh.BranchPR{{Number: 30, Issues: []int{12, 14}}}}
	f.install(t, e)
	code, stdout, stderr := runReviewBranchIn(t, e, dir)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !slices.Equal(f.issues, []int{12, 14}) {
		t.Errorf("issues = %v, want [12 14]", f.issues)
	}
	if f.label != "branch-review:"+head {
		t.Errorf("label = %q, want branch-review:%s", f.label, head)
	}
	if !e.samePath(f.dir, dir) {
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

func TestReviewBranchRefusesWithoutPullRequest(t *testing.T) {
	t.Parallel()
	e, dir, _ := branchReviewRepo(t)
	addRecord(t, e, session.Session{Issue: 9, Mode: "build", Worktree: dir})
	f := &fakeBranchReview{}
	f.install(t, e)
	code, stdout, stderr := runReviewBranchIn(t, e, dir)
	if want := "bot-sessions review-branch: feat/x has no open pull request; run bot-sessions submit N first\n"; code != 1 || stdout != "" || stderr != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1 and %q", code, stdout, stderr, want)
	}
	if f.queued {
		t.Error("the review was queued")
	}
}

func TestReviewBranchAddsTheSessionsIssue(t *testing.T) {
	t.Parallel()
	e, dir, _ := branchReviewRepo(t)
	addRecord(t, e, session.Session{Issue: 8, Mode: "review", Worktree: dir})
	f := &fakeBranchReview{prs: []gh.BranchPR{{Number: 30, Title: "feat: x", Body: "Closes #7", Issues: []int{7}}}}
	f.install(t, e)
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runReviewBranchIn(t, e, sub); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !slices.Equal(f.issues, []int{7, 8}) {
		t.Errorf("issues = %v, want [7 8]", f.issues)
	}
	if want := "<pull-request number=\"30\" branch=\"feat/x\">\n# feat: x\n\nCloses #7\n</pull-request>\n"; !strings.Contains(f.prompt, want) {
		t.Errorf("prompt lacks %q:\n%s", want, f.prompt)
	}
}

func TestReviewBranchUsesTheSessionsIssueWhenThePullRequestClosesNone(t *testing.T) {
	t.Parallel()
	e, dir, _ := branchReviewRepo(t)
	addRecord(t, e, session.Session{Issue: 9, Mode: "review", Worktree: dir})
	f := &fakeBranchReview{prs: []gh.BranchPR{{Number: 30}}}
	f.install(t, e)
	if code, _, stderr := runReviewBranchIn(t, e, dir); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !slices.Equal(f.issues, []int{9}) {
		t.Errorf("issues = %v, want [9]", f.issues)
	}
}

func TestReviewBranchRoborevArgs(t *testing.T) {
	t.Parallel()
	e, dir, _ := branchReviewRepo(t)
	addRecord(t, e, session.Session{Issue: 9, Mode: "build", Worktree: dir})
	f := &fakeBranchReview{prs: []gh.BranchPR{{Number: 30, Issues: []int{9}}}}
	f.install(t, e)
	if code, _, stderr := runReviewBranchIn(t, e, dir); code != 0 || len(f.roborevArgs) != 0 {
		t.Fatalf("without the flag: exit code = %d, flags = %q, stderr:\n%s", code, f.roborevArgs, stderr)
	}
	if code, _, stderr := runReviewBranchIn(t, e, dir, "--roborev-args", "--agent codex"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := []string{"--agent", "codex"}; !slices.Equal(f.roborevArgs, want) {
		t.Errorf("flags = %q, want %q", f.roborevArgs, want)
	}
}

func TestReviewBranchRoborevArgsUnclosedQuote(t *testing.T) {
	t.Parallel()
	e, dir, _ := branchReviewRepo(t)
	addRecord(t, e, session.Session{Issue: 9, Mode: "build", Worktree: dir})
	f := &fakeBranchReview{prs: []gh.BranchPR{{Number: 30, Issues: []int{9}}}}
	f.install(t, e)
	code, _, stderr := runReviewBranchIn(t, e, dir, "--roborev-args", `--agent "codex`)
	if want := "bot-sessions review-branch: --roborev-args has an unclosed \" quote\n"; code != 2 || !strings.HasPrefix(stderr, want) {
		t.Errorf("exit code = %d, stderr = %q, want 2 and %q", code, stderr, want)
	}
	if f.queued {
		t.Error("the review was queued")
	}
}

func TestReviewBranchRefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T, dir string)
		prs     []gh.BranchPR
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
			name: "several pull requests",
			prs:  []gh.BranchPR{{Number: 30, Issues: []int{12}}, {Number: 31, Issues: []int{12}}},
			want: "bot-sessions review-branch: feat/x is the head of several open pull requests: #30, #31\n",
		},
		{
			name: "pull request without issues",
			prs:  []gh.BranchPR{{Number: 30}},
			want: "bot-sessions review-branch: PR #30 closes no issue in this repository; add Closes #N to its body\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, dir, _ := branchReviewRepo(t)
			if tc.prepare != nil {
				tc.prepare(t, dir)
			}
			f := &fakeBranchReview{prs: tc.prs}
			f.install(t, e)
			code, stdout, stderr := runReviewBranchIn(t, e, dir)
			if code != 1 || stdout != "" || !strings.HasSuffix(stderr, tc.want) {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1 and a stderr ending %q", code, stdout, stderr, tc.want)
			}
		})
	}
}
