package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// fakeSubmit stands in for GitHub: it lists the branch's open pull
// requests, and records each one that submit opens or edits.
type fakeSubmit struct {
	prs   []gh.BranchPR
	calls []string
}

// submitRepo is a repository with an origin and issue 12's worktree on
// feat/x, which has one commit. It returns the main worktree as git prints
// it.
func submitRepo(t *testing.T) (*env, *fakeSubmit, string) {
	t.Helper()
	dir, _ := newOriginRepo(t)
	e := testEnv(t, dir)
	fakeStatusTools(t, e)
	setSessionsDir(t, e)
	root := filepath.FromSlash(strings.TrimSpace(mustGit(t, dir, "rev-parse", "--show-toplevel")))
	wt := session.IssueDir(root, 12)
	mustGit(t, root, "worktree", "add", "-q", "-b", "feat/x", wt)
	writeFile(t, filepath.Join(wt, "a.txt"), "a\n")
	commitAll(t, wt, "feat: add a")
	f := &fakeSubmit{}
	e.pushRepository = func(*env, string) (string, string, error) { return "origin", "me/app", nil }
	e.listBranchPRs = func(_ *env, _, _, branch string) ([]gh.BranchPR, error) {
		if branch != "feat/x" {
			t.Errorf("branch = %q, want feat/x", branch)
		}
		return f.prs, nil
	}
	e.createPR = func(_ *env, _, _, base, head, title, body string) (int, error) {
		f.calls = append(f.calls, "create "+base+" "+head+" "+title+" "+body)
		f.prs = append(f.prs, gh.BranchPR{Number: 30, Title: title, Body: body + "\n"})
		return 30, nil
	}
	e.editPR = func(_ *env, _, _ string, pr int, title, body string) error {
		f.calls = append(f.calls, "edit "+title+" "+body)
		f.prs[0].Title, f.prs[0].Body = title, body
		return nil
	}
	return e, f, root
}

func writePRDraft(t *testing.T, root string, n int, text string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(prDraftFile(n)))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, text)
}

func runSubmitCode(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"submit"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// remoteHead is the commit that origin's branch points at, or "" when origin
// lacks the branch.
func remoteHead(t *testing.T, root, branch string) string {
	t.Helper()
	sha, _, _ := strings.Cut(mustGit(t, root, "ls-remote", "origin", "refs/heads/"+branch), "\t")
	return sha
}

func TestSubmit(t *testing.T) {
	t.Parallel()
	e, f, root := submitRepo(t)
	wt := session.IssueDir(root, 12)
	writePRDraft(t, root, 12, "feat: add a\r\n\r\nAdds a.\r\n\r\nCloses #12.\r\n")

	step := func(name, wantStdout string, wantCalls ...string) {
		t.Helper()
		f.calls = nil
		code, stdout, stderr := runSubmitCode(e, "12")
		if code != 0 || stderr != "" {
			t.Fatalf("%s: exit code = %d, stderr = %q", name, code, stderr)
		}
		if stdout != wantStdout {
			t.Errorf("%s: stdout = %q, want %q", name, stdout, wantStdout)
		}
		if !slices.Equal(f.calls, wantCalls) {
			t.Errorf("%s: gh calls = %q, want %q", name, f.calls, wantCalls)
		}
		if got, want := remoteHead(t, root, "feat/x"), strings.TrimSpace(mustGit(t, wt, "rev-parse", "HEAD")); got != want {
			t.Errorf("%s: origin's feat/x = %q, want HEAD %q", name, got, want)
		}
	}

	step("first run", "pushed feat/x to origin for #12\nopened PR #30 for #12 from feat/x\n",
		"create main me:feat/x feat: add a Adds a.\n\nCloses #12.")
	writeFile(t, filepath.Join(wt, "b.txt"), "b\n")
	commitAll(t, wt, "feat: add b")
	step("new commit", "pushed feat/x to origin for #12\nPR #30 for #12 keeps its title and body\n")
	writePRDraft(t, root, 12, "feat: add a and b\n\nAdds a and b.\n\nCloses #12.\n")
	step("changed draft", "updated PR #30's title and body for #12 from feat/x\n",
		"edit feat: add a and b Adds a and b.\n\nCloses #12.")
	step("nothing new", "PR #30 for #12 is up to date with feat/x\n")
}

func TestSubmitFromRecordedSessionWorktree(t *testing.T) {
	t.Parallel()
	e, f, root := submitRepo(t)
	wt := session.IssueDir(root, 75)
	mustGit(t, root, "worktree", "move", session.IssueDir(root, 12), wt)
	addRecord(t, e, session.Session{Issue: 14, Mode: "review", Worktree: wt, Started: time.Now()})
	writePRDraft(t, root, 14, "feat: add a\n\nAdds a.\n\nCloses #14.\n")
	writePRDraft(t, root, 16, "feat: add c\n\nAdds c.\n\nCloses #16.\n")

	code, stdout, stderr := runSubmitCode(e, "14")
	if want := "pushed feat/x to origin for #14\nopened PR #30 for #14 from feat/x\n"; code != 0 || stdout != want || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if want := []string{"create main me:feat/x feat: add a Adds a.\n\nCloses #14."}; !slices.Equal(f.calls, want) {
		t.Errorf("gh calls = %q, want %q", f.calls, want)
	}
	if got, want := remoteHead(t, root, "feat/x"), strings.TrimSpace(mustGit(t, wt, "rev-parse", "HEAD")); got != want {
		t.Errorf("origin's feat/x = %q, want #75's worktree HEAD %q", got, want)
	}

	code, stdout, stderr = runSubmitCode(e, "16")
	if want := "bot-sessions submit: #16 has no worktree: " + session.IssueDir(root, 16) + " is missing\n"; code != 1 || stdout != "" || stderr != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1 and %q", code, stdout, stderr, want)
	}
}

func TestSubmitWithoutDraft(t *testing.T) {
	t.Parallel()
	e, f, root := submitRepo(t)
	code, stdout, stderr := runSubmitCode(e, "12")
	want := "bot-sessions submit: #12 has no pull request draft: plans/12.pr.md is missing\n"
	if code != 1 || stdout != "" || stderr != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1 and %q", code, stdout, stderr, want)
	}
	if got := remoteHead(t, root, "feat/x"); got != "" {
		t.Errorf("origin's feat/x = %q, want it missing", got)
	}
	if f.calls != nil {
		t.Errorf("gh calls = %q, want none", f.calls)
	}
}

func TestSubmitAllPicksBuildAndReviewSessionsWithDraft(t *testing.T) {
	t.Parallel()
	e, _, root := submitRepo(t)
	for n, mode := range map[int]string{12: "build", 14: "review", 16: "plan", 18: "review"} {
		addRecord(t, e, session.Session{Issue: n, Mode: mode, Worktree: session.IssueDir(root, n), Started: time.Now()})
	}
	for _, n := range []int{12, 14, 16} {
		writePRDraft(t, root, n, "feat: add a\n\nCloses #"+strconv.Itoa(n)+".\n")
	}
	cands, err := submitCandidates(e)
	if err != nil {
		t.Fatal(err)
	}
	var issues []int
	for _, c := range cands {
		issues = append(issues, c.issue)
	}
	slices.Sort(issues)
	if !slices.Equal(issues, []int{12, 14}) {
		t.Errorf("candidates = %v, want [12 14]", issues)
	}
}

func TestSubmitAllSubmitsABuildSessionsDraft(t *testing.T) {
	t.Parallel()
	e, _, root := submitRepo(t)
	addRecord(t, e, session.Session{Issue: 12, Mode: "build", Worktree: session.IssueDir(root, 12), Started: time.Now()})
	writePRDraft(t, root, 12, "feat: add a\n\nCloses #12.\n")
	code, stdout, stderr := runSubmitCode(e, "--all")
	if want := "pushed feat/x to origin for #12\nopened PR #30 for #12 from feat/x\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
}

func TestSubmitErrorLeavesOtherIssues(t *testing.T) {
	t.Parallel()
	e, f, root := submitRepo(t)
	writePRDraft(t, root, 12, "feat: add a\n\nCloses #12.\n")
	code, stdout, stderr := runSubmitCode(e, "11", "12")
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if want := "pushed feat/x to origin for #12\nopened PR #30 for #12 from feat/x\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if want := "bot-sessions submit: #11 has no pull request draft: plans/11.pr.md is missing\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if len(f.calls) != 1 {
		t.Errorf("gh calls = %q, want one create", f.calls)
	}
}

func TestSubmitSeveralPRs(t *testing.T) {
	t.Parallel()
	e, f, root := submitRepo(t)
	writePRDraft(t, root, 12, "feat: add a\n\nCloses #12.\n")
	f.prs = []gh.BranchPR{{Number: 30}, {Number: 31}}
	code, stdout, stderr := runSubmitCode(e, "12")
	want := "bot-sessions submit: #12's branch feat/x has several open pull requests: #30, #31\n"
	if code != 1 || stdout != "pushed feat/x to origin for #12\n" || stderr != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1, the push and %q", code, stdout, stderr, want)
	}
	if f.calls != nil {
		t.Errorf("gh calls = %q, want none", f.calls)
	}
}
