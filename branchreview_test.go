package main

import (
	"bytes"
	"errors"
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
	isolateRuleLevels(t, e)
	// Start records the path that git prints, which may differ from the
	// temporary folder's short or linked form.
	top := filepath.FromSlash(strings.TrimSpace(mustGit(t, dir, "rev-parse", "--show-toplevel")))
	return e, top, strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
}

type fakeBranchReview struct {
	prs    []gh.BranchPR
	issues []int
	// runs holds each queued roborev task, in order.
	runs []queuedRun
	// failLabel makes queuing a task fail when its label starts with it.
	failLabel string
}

type queuedRun struct {
	dir, prompt, label string
	// reviewerArgs holds the flags for roborev run.
	reviewerArgs []string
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
		if f.failLabel != "" && strings.HasPrefix(label, f.failLabel) {
			return 0, errors.New("roborev run: daemon not running")
		}
		f.runs = append(f.runs, queuedRun{dir, prompt, label, e.reviewerArgs})
		return 41 + len(f.runs), nil
	}
}

// run returns the queued task whose label starts with prefix.
func (f *fakeBranchReview) run(t *testing.T, prefix string) queuedRun {
	t.Helper()
	for _, r := range f.runs {
		if strings.HasPrefix(r.label, prefix) {
			return r
		}
	}
	t.Fatalf("no task labeled %s* was queued; queued %v", prefix, f.runs)
	return queuedRun{}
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
	pr := gh.BranchPR{Number: 30, Title: "feat: export reports to CSV", Body: "`report --csv` prints CSV.\n\n## Deviations\n\n- The CSV export also writes a header row, which the issue leaves out. Spreadsheets need it to name the columns.\n\nCloses #7\n"}
	got := branchReviewPrompt(pr, "feat/csv", []gh.IssueThread{withCriteria, withoutCriteria}, "origin/main", "abc123", "diff --git a/a.md b/a.md\n+````go\n+x\n+````")
	assertGolden(t, "branch-review-prompt", got)
}

func TestPRReviewPrompt(t *testing.T) {
	t.Parallel()
	issue := gh.IssueThread{Number: 7, Title: "Export to CSV", Body: "Reports export to CSV.\n\n## Acceptance criteria\n\n- [ ] `report --csv` prints CSV.\n"}
	pr := gh.BranchPR{Number: 30, Title: "feat: export reports to CSV", Body: "`report --csv` prints CSV.\n\n- `report --csv` quotes every field.\n\nCloses #7\n"}
	rules := "### Pull requests\n\n- The title uses conventional commit format."
	got := prReviewPrompt(pr, "feat/csv", []gh.IssueThread{issue}, rules, "origin/main", "abc123", "diff --git a/r.go b/r.go\n+func csv() {}")
	assertGolden(t, "pr-review-prompt", got)
}

func TestPullRequestRules(t *testing.T) {
	t.Parallel()
	e, dir, _ := branchReviewRepo(t)
	got, err := e.pullRequestRules(dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "### Pull requests\n") || strings.Contains(got, "### Commits") || !strings.Contains(got, "Measure deviations against the issue") {
		t.Errorf("rules = %q, want the Pull requests section alone", got)
	}
}
func TestReviewBranchUsesThePullRequestsIssues(t *testing.T) {
	t.Parallel()
	e, dir, head := branchReviewRepo(t)
	f := &fakeBranchReview{prs: []gh.BranchPR{{Number: 30, Issues: []int{12, 14}}}}
	f.install(t, e)
	code, stdout, stderr := runReviewBranchIn(t, e, dir)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !slices.Equal(f.issues, []int{12, 14}) {
		t.Errorf("issues = %v, want [12 14]", f.issues)
	}
	var labels []string
	for _, r := range f.runs {
		labels = append(labels, r.label)
		if !e.samePath(r.dir, dir) {
			t.Errorf("roborev ran %s in %q, want %q", r.label, r.dir, dir)
		}
		if !strings.Contains(r.prompt, "+a\n") || !strings.Contains(r.prompt, "## Diff from origin/main to "+head) {
			t.Errorf("%s prompt lacks the branch's diff:\n%s", r.label, r.prompt)
		}
	}
	if want := []string{"branch-review:" + head, "pr-review:" + head}; !slices.Equal(labels, want) {
		t.Errorf("labels = %q, want %q", labels, want)
	}
	if pr := f.run(t, "pr-review:").prompt; !strings.Contains(pr, "<rules>\n### Pull requests\n") {
		t.Errorf("pull request review prompt lacks the Pull requests rules:\n%s", pr)
	}
	want := "queued branch review 42 of feat/x at " + head[:7] + " against #12, #14\nrun: roborev wait --job 42\nqueued pull request review 43 of PR #30 at " + head[:7] + "\nrun: roborev wait --job 43\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestReviewBranchPrintsTheWaitCommandWhenTheSecondReviewFails(t *testing.T) {
	t.Parallel()
	e, dir, head := branchReviewRepo(t)
	f := &fakeBranchReview{prs: []gh.BranchPR{{Number: 30, Issues: []int{12}}}, failLabel: "pr-review:"}
	f.install(t, e)
	code, stdout, stderr := runReviewBranchIn(t, e, dir)
	if want := "queued branch review 42 of feat/x at " + head[:7] + " against #12\nrun: roborev wait --job 42\n"; code != 1 || stdout != want {
		t.Errorf("exit code = %d, stdout = %q, want 1 and %q", code, stdout, want)
	}
	if want := "bot-sessions review-branch: roborev run: daemon not running\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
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
	if len(f.runs) > 0 {
		t.Errorf("queued %v", f.runs)
	}
}

func TestReviewBranchRefusesRulesWithoutPullRequestsSection(t *testing.T) {
	t.Parallel()
	e, dir, _ := branchReviewRepo(t)
	_, machine := isolateRuleLevels(t, e)
	writeRule(t, machine, "override", "issues-plans-prs-commits", "## Issues, plans, PRs and commits\n\n### Commits\n\n- Write short commits.\n")
	f := &fakeBranchReview{prs: []gh.BranchPR{{Number: 30, Issues: []int{9}}}}
	f.install(t, e)
	code, _, stderr := runReviewBranchIn(t, e, dir)
	if want := "bot-sessions review-branch: the issues-plans-prs-commits rules topic lacks a \"### Pull requests\" section; the pull request review measures the title and body against it\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if len(f.runs) > 0 {
		t.Errorf("queued %v", f.runs)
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
	if want := "<pull-request number=\"30\" branch=\"feat/x\">\n# feat: x\n\nCloses #7\n</pull-request>\n"; !strings.Contains(f.run(t, "branch-review:").prompt, want) {
		t.Errorf("branch review prompt lacks %q:\n%s", want, f.run(t, "branch-review:").prompt)
	}
}

func TestReviewBranchReadsOneSessionRecord(t *testing.T) {
	t.Parallel()
	e, dir, _ := branchReviewRepo(t)
	addRecord(t, e, session.Session{Issue: 7, Mode: "review", Worktree: dir})
	addRecord(t, e, session.Session{Issue: 8, Mode: "build", Worktree: dir})
	f := &fakeBranchReview{prs: []gh.BranchPR{{Number: 30, Issues: []int{7}}}}
	f.install(t, e)
	if code, _, stderr := runReviewBranchIn(t, e, dir); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if !slices.Equal(f.issues, []int{7}) {
		t.Errorf("issues = %v, want [7]", f.issues)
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

func TestReviewBranchReviewerArgs(t *testing.T) {
	t.Parallel()
	e, dir, _ := branchReviewRepo(t)
	addRecord(t, e, session.Session{Issue: 9, Mode: "build", Worktree: dir})
	f := &fakeBranchReview{prs: []gh.BranchPR{{Number: 30, Issues: []int{9}}}}
	f.install(t, e)
	if code, _, stderr := runReviewBranchIn(t, e, dir); code != 0 || len(f.runs) != 2 {
		t.Fatalf("without the flag: exit code = %d, runs = %v, stderr:\n%s", code, f.runs, stderr)
	}
	for _, r := range f.runs {
		if want := []string{"--agent", "claude-code"}; !slices.Equal(r.reviewerArgs, want) {
			t.Errorf("without the flag: %s flags = %q, want the built-in default %q", r.label, r.reviewerArgs, want)
		}
	}
	f.runs = nil
	if code, _, stderr := runReviewBranchIn(t, e, dir, "--reviewer-args", "--agent codex"); code != 0 || len(f.runs) != 2 {
		t.Fatalf("exit code = %d, runs = %v, stderr:\n%s", code, f.runs, stderr)
	}
	want := []string{"--agent", "codex"}
	for _, r := range f.runs {
		if !slices.Equal(r.reviewerArgs, want) {
			t.Errorf("%s flags = %q, want %q", r.label, r.reviewerArgs, want)
		}
	}
}

func TestReviewerAgent(t *testing.T) {
	t.Parallel()
	e, dir, _ := branchReviewRepo(t)
	addRecord(t, e, session.Session{Issue: 9, Mode: "build", Worktree: dir, Agent: "codex"})
	f := &fakeBranchReview{prs: []gh.BranchPR{{Number: 30, Issues: []int{9}}}}
	f.install(t, e)
	for _, tc := range []struct{ agent, args, problem string }{
		{"other", "", "choose claude or codex"},
		{"claude", "--agent=codex", "either --reviewer-agent"},
	} {
		if code, _, stderr := runReviewBranchIn(t, e, dir, "--reviewer-agent", tc.agent, "--reviewer-args", tc.args); code == 0 || !strings.Contains(stderr, tc.problem) || len(f.runs) != 0 {
			t.Fatalf("runs %v, stderr %q", f.runs, stderr)
		}
	}
	for _, args := range []string{"--agent codex", "--agent=codex"} {
		f.runs = nil
		if code, _, stderr := runReviewBranchIn(t, e, dir, "--reviewer-agent", "codex", "--reviewer-args", args); code != 0 || len(f.runs) != 2 {
			t.Fatalf("runs %v, stderr %q", f.runs, stderr)
		}
		for _, r := range f.runs {
			if !slices.Equal(r.reviewerArgs, strings.Fields(args)) {
				t.Errorf("%s flags = %q", r.label, r.reviewerArgs)
			}
		}
	}
	for choice, name := range map[string]string{"claude": "claude-code", "codex": "codex"} {
		f.runs = nil
		if code, _, stderr := runReviewBranchIn(t, e, dir, "--reviewer-agent", choice, "--reviewer-args", "--model test"); code != 0 || len(f.runs) != 2 {
			t.Fatalf("runs %v, stderr %q", f.runs, stderr)
		}
		for _, r := range f.runs {
			if !slices.Equal(r.reviewerArgs, []string{"--agent", name, "--model", "test"}) {
				t.Errorf("%s flags = %q", r.label, r.reviewerArgs)
			}
		}
	}
}

func TestReviewBranchReviewerDefaults(t *testing.T) {
	t.Parallel()
	e, dir, _ := branchReviewRepo(t)
	writeDefaultsFile(t, repoDefaultsFile(dir), `{"diff-review": {"agent": "codex", "model": "gpt-5", "effort": "high"}, "pr-review": {"agent": "claude", "model": "opus"}}`)
	commitAll(t, dir, "chore: set the reviewers' defaults")
	f := &fakeBranchReview{prs: []gh.BranchPR{{Number: 30, Issues: []int{9}}}}
	f.install(t, e)
	if code, _, stderr := runReviewBranchIn(t, e, dir); code != 0 || len(f.runs) != 2 {
		t.Fatalf("exit code = %d, runs = %v, stderr:\n%s", code, f.runs, stderr)
	}
	if got, want := f.run(t, "branch-review").reviewerArgs, []string{"--agent", "codex", "--model", "gpt-5", "--reasoning", "high"}; !slices.Equal(got, want) {
		t.Errorf("diff review flags = %q, want %q", got, want)
	}
	if got, want := f.run(t, "pr-review").reviewerArgs, []string{"--agent", "claude-code", "--model", "opus"}; !slices.Equal(got, want) {
		t.Errorf("PR review flags = %q, want %q", got, want)
	}
	f.runs = nil
	if code, _, stderr := runReviewBranchIn(t, e, dir, "--reviewer-agent", "codex"); code != 0 || len(f.runs) != 2 {
		t.Fatalf("exit code = %d, runs = %v, stderr:\n%s", code, f.runs, stderr)
	}
	for _, r := range f.runs {
		if want := []string{"--agent", "codex"}; !slices.Equal(r.reviewerArgs, want) {
			t.Errorf("--reviewer-agent codex: %s flags = %q, want %q", r.label, r.reviewerArgs, want)
		}
	}
}

func TestReviewBranchReviewerArgsUnclosedQuote(t *testing.T) {
	t.Parallel()
	e, dir, _ := branchReviewRepo(t)
	addRecord(t, e, session.Session{Issue: 9, Mode: "build", Worktree: dir})
	f := &fakeBranchReview{prs: []gh.BranchPR{{Number: 30, Issues: []int{9}}}}
	f.install(t, e)
	code, _, stderr := runReviewBranchIn(t, e, dir, "--reviewer-args", `--agent "codex`)
	if want := "bot-sessions review-branch: --reviewer-args has an unclosed \" quote\n"; code != 2 || !strings.HasPrefix(stderr, want) {
		t.Errorf("exit code = %d, stderr = %q, want 2 and %q", code, stderr, want)
	}
	if len(f.runs) > 0 {
		t.Errorf("queued %v", f.runs)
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
