package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
)

// stubGhCommand makes e's gh print out and exit with gh's code 0, or fail
// with code 1 when fail is set. It returns the argument lists that gh got.
func stubGhCommand(e *env, out string, fail bool) *[][]string {
	var calls [][]string
	e.gh.Command = func(_ context.Context, _ string, args ...string) *exec.Cmd {
		calls = append(calls, args)
		if fail {
			return helperCommand("stderr", "HTTP 502")
		}
		return helperCommand("stdout", out)
	}
	return &calls
}

// recordUpdateCalls makes e record the numbers of each update of the local
// copy, one list per update, in order. save runs before each update.
func recordUpdateCalls(e *env, save func(call int)) *[][]int {
	var calls [][]int
	e.updateCopy = func(_ *env, _ string, targets []copyTarget) error {
		if save != nil {
			save(len(calls))
		}
		var numbers []int
		for _, t := range targets {
			numbers = append(numbers, t.numbers...)
		}
		calls = append(calls, numbers)
		return nil
	}
	return &calls
}

func runGhArgs(e *env, line string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"gh"}, strings.Fields(line)...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestGhUpdatesCopyAfterWrite(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		e := testEnv(t, t.TempDir())
		calls := stubGhCommand(e, "done", fail)
		updates := recordUpdateCalls(e, nil)
		line := "issue comment 12 --body x"
		if fail {
			line = "issue close 12"
		}
		code, stdout, stderr := runGhArgs(e, line)
		if want := map[bool]int{false: 0, true: 1}[fail]; code != want {
			t.Errorf("%s: exit code = %d, stderr = %q, want %d", line, code, stderr, want)
		}
		if !fail && stdout != "done\n" {
			t.Errorf("%s: stdout = %q, want gh's output", line, stdout)
		}
		if fail && stderr != "HTTP 502\n" {
			t.Errorf("%s: stderr = %q, want gh's error", line, stderr)
		}
		if len(*calls) != 1 || strings.Join((*calls)[0], " ") != line {
			t.Errorf("%s: gh got %q, want the same arguments once", line, *calls)
		}
		if !slices.EqualFunc(*updates, [][]int{{12}}, slices.Equal) {
			t.Errorf("%s: updates = %v, want [[12]]", line, *updates)
		}
	}
}

func TestGhUpdatesLinkedIssues(t *testing.T) {
	t.Parallel()
	r := ghcopy.Repo{Host: "github.com", Name: "o/r"}
	for _, tt := range []struct {
		name, line string
		// saveAt is the update that saves #5's links, or -1 to save them
		// before the write.
		saveAt int
		item   ghcopy.Item
		want   []int
	}{
		{"new blocker", "api --method POST repos/o/r/issues/5/dependencies/blocked_by -F issue_id=1009", 0,
			ghcopy.Item{Number: 5, State: "OPEN", BlockedBy: []ghcopy.Ref{gh.Ref("o/r", 9, "OPEN")}}, []int{9}},
		{"removed sub-issue", "api --method DELETE repos/o/r/issues/5/sub_issue -F sub_issue_id=1007", -1,
			ghcopy.Item{Number: 5, State: "OPEN", SubIssues: []ghcopy.Ref{gh.Ref("o/r", 7, "OPEN")}}, []int{7}},
	} {
		e := testEnv(t, t.TempDir())
		stubGhCommand(e, "{}", false)
		db := openTestCopy(t, e)
		save := func() {
			if err := db.Save(r, []ghcopy.Item{tt.item}, nil, nil); err != nil {
				t.Fatal(err)
			}
		}
		if tt.saveAt < 0 {
			save()
		}
		updates := recordUpdateCalls(e, func(call int) {
			if call == tt.saveAt {
				save()
			}
		})
		if code, _, stderr := runGhArgs(e, tt.line); code != 0 || stderr != "" {
			t.Errorf("%s: exit code = %d, stderr = %q", tt.name, code, stderr)
		}
		if want := [][]int{{5}, tt.want}; !slices.EqualFunc(*updates, want, slices.Equal) {
			t.Errorf("%s: updates = %v, want %v", tt.name, *updates, want)
		}
	}
}

func TestGhUpdatesCreatedAndCurrentNumbers(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		line, out string
		want      int
	}{
		{"issue create --title T --body B", "https://github.com/o/r/issues/40", 40},
		{"pr create --title T --body B", "https://github.com/o/r/pull/41", 41},
		{"pr edit --title T", "https://github.com/o/r/pull/33", 33},
	} {
		e := testEnv(t, t.TempDir())
		views := fakeGh(t, e, map[string]string{"pr view --json number --jq .number": "33\n"}, nil)
		stubGhCommand(e, tt.out, false)
		updates := recordUpdateCalls(e, nil)
		code, stdout, stderr := runGhArgs(e, tt.line)
		if code != 0 || stderr != "" || stdout != tt.out+"\n" {
			t.Errorf("%s: exit code = %d, stdout = %q, stderr = %q, want 0 and gh's output", tt.line, code, stdout, stderr)
		}
		if !slices.EqualFunc(*updates, [][]int{{tt.want}}, slices.Equal) {
			t.Errorf("%s: updates = %v, want [[%d]]", tt.line, *updates, tt.want)
		}
		if wantViews := tt.want == 33; (len(*views) == 1) != wantViews {
			t.Errorf("%s: gh pr view calls = %q", tt.line, *views)
		}
	}
}

func TestGhReadRunsGhOnly(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	calls := stubGhCommand(e, "#12", false)
	updates := recordUpdateCalls(e, nil)
	code, stdout, _ := runGhArgs(e, "issue view 12 --json title")
	if code != 0 || stdout != "#12\n" {
		t.Errorf("exit code = %d, stdout = %q, want 0 and gh's output", code, stdout)
	}
	if len(*calls) != 1 || strings.Join((*calls)[0], " ") != "issue view 12 --json title" {
		t.Errorf("gh got %q, want the same arguments once", *calls)
	}
	if len(*updates) != 0 {
		t.Errorf("updates = %v, want none", *updates)
	}
}

func TestGhSendsApprovedFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e := testEnv(t, dir)
	recordUpdateCalls(e, nil)
	body := filepath.Join(dir, "c.md")
	writeFile(t, body, "first")
	args := []string{"issue", "comment", "12", "--repo", "o/r", "--body-file", "c.md"}
	a, err := approval.Describe(dir, append([]string{"gh"}, args...), "build", approvalCommands(), nil)
	if err != nil {
		t.Fatal(err)
	}
	e.approved = &a
	writeFile(t, body, "changed")
	calls := stubGhCommand(e, "done", false)
	var stderr bytes.Buffer
	if code := e.runGhCommand(args, io.Discard, &stderr); code != 1 || stderr.String() != broker.ErrChanged.Error()+"\n" || len(*calls) != 0 {
		t.Errorf("changed file: exit code = %d, stderr = %q, gh calls %q, want ErrChanged without a gh run", code, stderr.String(), *calls)
	}
	writeFile(t, body, "first")
	var got []string
	e.gh.Command = func(_ context.Context, _ string, args ...string) *exec.Cmd {
		got = args
		// The helper fails unless standard input holds the approved bytes.
		return helperCommand("issue-stdin", "first")
	}
	stderr.Reset()
	if code := e.runGhCommand(args, io.Discard, &stderr); code != 0 {
		t.Errorf("unchanged file: exit code = %d, stderr = %q, want 0", code, stderr.String())
	}
	if want := "issue comment 12 --repo o/r --body-file -"; strings.Join(got, " ") != want {
		t.Errorf("unchanged file: gh got %q, want %q", got, want)
	}
}

// viewEnv is an env in a clone of o/r whose background refresh runs.
// fillViewCopy fills its copy.
func viewEnv(t *testing.T) (*env, string) {
	t.Helper()
	e, wt := localStatusEnv(t, "https://github.com/o/r.git")
	holdRefreshLock(t, e)
	return e, wt
}

// runCheck is a check run of the CI workflow on 2026-01-02, from start to
// end, in the Actions job at o/r's runs/JOB.
func runCheck(name, start, end, conclusion, job string) gh.Check {
	c := gh.Check{Name: name, Workflow: "CI", Event: "pull_request", StartedAt: "2026-01-02T" + start + "Z", Status: "COMPLETED", Conclusion: conclusion,
		URL: "https://github.com/o/r/actions/runs/" + job}
	if end != "" {
		c.CompletedAt = "2026-01-02T" + end + "Z"
	}
	return c
}

// fillViewCopy fills the copy with issue #9 and pull request #30, with the
// fields that gh issue view and gh pr view print.
func fillViewCopy(t *testing.T, e *env) {
	t.Helper()
	fillCopy(t, e, infoRepo,
		ghcopy.Item{Number: 9, State: "OPEN", Title: "Nine", Body: "Body of nine.", Author: "ann", URL: "https://github.com/o/r/issues/9",
			Labels: []string{"feat", "Bot-sessions"}, Assignees: []string{"bob", "cy"}, Milestone: "v1", CommentCount: 2, UpdatedAt: infoAt(9, 0)},
		ghcopy.Item{Number: 8, State: "CLOSED", Title: "  Eight \n done ", Labels: []string{"zeta", "alpha"}, UpdatedAt: infoAt(8, 0)},
		ghcopy.Item{Number: 7, State: "OPEN", Title: "Seven", UpdatedAt: infoAt(7, 0)},
		ghcopy.Item{Number: 28, IsPR: true, State: "MERGED", Title: "Merged", CreatedAt: infoAt(1, 0), Head: gh.Head{Branch: "feat/old", Repo: "o/r"}},
		ghcopy.Item{Number: 30, IsPR: true, State: "OPEN", Title: "Fix nine", Body: "Closes #9.", Author: "ann", URL: "https://github.com/o/r/pull/30",
			CreatedAt: infoAt(3, 0), Head: gh.Head{Branch: "feat/nine", Repo: "o/r", Base: "main", Checks: []gh.Check{
				runCheck("test", "05:00:00", "05:01:30", "SUCCESS", "1/job/1"),
				runCheck("test", "04:00:00", "04:01:00", "FAILURE", "0/job/1"),
				runCheck("lint", "05:00:00", "05:00:00", "SKIPPED", "1/job/2"),
			}}},
		ghcopy.Item{Number: 31, IsPR: true, State: "OPEN", IsDraft: true, Title: "Draft nine", Body: "Draft body.", Author: "ann", URL: "https://github.com/o/r/pull/31",
			Labels: []string{"feat", "Bot-sessions"}, Assignees: []string{"bob"}, Milestone: "v1", Additions: 10, Deletions: 3, CreatedAt: infoAt(3, 1),
			AutoMerge:      &gh.AutoMerge{EnabledBy: "ann", Method: "SQUASH"},
			ReviewRequests: []string{"o/core", "dee"},
			Reviews:        []gh.Review{{Author: "eve", State: "COMMENTED"}, {Author: "ann", State: "COMMENTED"}, {Author: "eve", State: "APPROVED"}, {State: "COMMENTED"}, {Author: "fay", State: "PENDING"}},
			Head: gh.Head{Branch: "feat/draft", Repo: "me/r", Base: "main", Checks: []gh.Check{
				runCheck("vet", "05:00:00", "05:02:00", "FAILURE", "2/job/3"),
				runCheck("test", "05:00:00", "05:01:00", "SUCCESS", "2/job/4"),
				runCheck("deploy", "05:00:00", "", "CANCELLED", "2/job/5"),
			}}},
		ghcopy.Item{Number: 29, IsPR: true, State: "CLOSED", Title: "Old nine", CreatedAt: infoAt(2, 0), Head: gh.Head{Branch: "feat/nine", Repo: "o/r", Base: "main"}},
		ghcopy.Item{Number: 26, IsPR: true, State: "OPEN", Title: "Older open", CreatedAt: infoAt(0, 1), Head: gh.Head{Branch: "feat/reopened", Repo: "o/r", Checks: []gh.Check{
			{Name: "test", Workflow: "CI", Event: "push", StartedAt: "2026-01-02T05:00:00Z", Status: "IN_PROGRESS", URL: "https://github.com/o/r/actions/runs/3/job/6"},
			{Name: "build", Workflow: "CI", Event: "push", Status: "QUEUED", URL: "https://github.com/o/r/actions/runs/3/job/7"},
		}}},
		ghcopy.Item{Number: 25, IsPR: true, State: "OPEN", Title: "Status", Head: gh.Head{Branch: "feat/status", Repo: "o/r", Checks: []gh.Check{
			runCheck("test", "05:00:00", "05:01:00", "SUCCESS", "4/job/8"),
			{Name: "cla", State: "SUCCESS", URL: "https://cla.example/1", Description: "signed"},
		}}},
		ghcopy.Item{Number: 24, IsPR: true, State: "OPEN", Title: "App", Head: gh.Head{Branch: "feat/app", Repo: "o/r", Checks: []gh.Check{
			{Name: "scan", Status: "COMPLETED", Conclusion: "SUCCESS", URL: "https://app.example/1"},
		}}},
		ghcopy.Item{Number: 27, IsPR: true, State: "CLOSED", Title: "Newer closed", CreatedAt: infoAt(0, 2), Head: gh.Head{Branch: "feat/reopened", Repo: "o/r"}},
	)
}

func TestGhIssueViewFromCopy(t *testing.T) {
	t.Parallel()
	e, _ := viewEnv(t)
	fillViewCopy(t, e)
	calls := stubGhCommand(e, "from gh", false)
	for _, line := range []string{"issue view 9", "issue view #9", "issue view 9 --repo o/r", "issue view https://github.com/o/r/issues/9"} {
		code, stdout, stderr := runGhArgs(e, line)
		if code != 0 || stderr != "" {
			t.Errorf("%s: exit code = %d, stderr = %q, want 0", line, code, stderr)
		}
		assertGolden(t, "gh-issue-view", stdout)
	}
	if len(*calls) != 0 {
		t.Errorf("gh got %q, want no gh run", *calls)
	}
	if err := openTestCopy(t, e).Save(ghcopy.Repo{Host: "github.com", Name: "o/lib"}, []ghcopy.Item{{Number: 40, State: "OPEN", Title: "referenced"}}, nil, &ghcopy.Refresh{At: infoAt(9, 0)}); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"issue view 9 --json title", "issue view 9 --jq .title", "issue view 9 --web", "issue view 99", "issue view 30", "issue view 9 --repo o/other", "issue view 40 --repo o/lib", "terminal"} {
		*calls = nil
		args := line
		if line == "terminal" {
			args = "issue view 9"
			e.isTerminal = func(io.Writer) bool { return true }
		}
		assertGhAnswers(t, e, calls, line, args)
	}
	stopped, _ := localStatusEnv(t, "https://github.com/o/r.git")
	fillViewCopy(t, stopped)
	assertGhAnswers(t, stopped, stubGhCommand(stopped, "from gh", false), "refresh stopped", "issue view 9")
	for _, config := range []string{"remote.origin.gh-resolved", "remote.github.url"} {
		resolved, _ := viewEnv(t)
		fillViewCopy(t, resolved)
		mustGit(t, resolved.dir, "config", config, "base")
		assertGhAnswers(t, resolved, stubGhCommand(resolved, "from gh", false), config, "issue view 9")
	}
}

// assertGhAnswers runs the gh command line args in e, and checks that gh
// answered it once. name names the case.
func assertGhAnswers(t *testing.T, e *env, calls *[][]string, name, args string) {
	t.Helper()
	code, stdout, _ := runGhArgs(e, args)
	if code != 0 || stdout != "from gh\n" || len(*calls) != 1 || strings.Join((*calls)[0], " ") != args {
		t.Errorf("%s: exit code = %d, stdout = %q, gh got %q, want gh's answer to %q", name, code, stdout, *calls, args)
	}
}

func TestGhPRViewFromCopy(t *testing.T) {
	t.Parallel()
	e, _ := viewEnv(t)
	fillViewCopy(t, e)
	calls := stubGhCommand(e, "from gh", false)
	for line, golden := range map[string]string{
		"pr view 30":                             "gh-pr-view",
		"pr view #30":                            "gh-pr-view",
		"pr view https://github.com/o/r/pull/30": "gh-pr-view",
		"pr view feat/nine":                      "gh-pr-view",
		"pr view 31":                             "gh-pr-view-draft",
		"pr view me:feat/draft":                  "gh-pr-view-draft",
	} {
		code, stdout, stderr := runGhArgs(e, line)
		if code != 0 || stderr != "" {
			t.Errorf("%s: exit code = %d, stderr = %q, want 0", line, code, stderr)
		}
		assertGolden(t, golden, stdout)
	}
	if len(*calls) != 0 {
		t.Errorf("gh got %q, want no gh run", *calls)
	}
	for _, line := range []string{"pr view", "pr view 9", "pr view feat/draft", "pr view feat/none", "pr view feat/reopened", "pr view 30 --json title", "pr view 30 --comments"} {
		*calls = nil
		assertGhAnswers(t, e, calls, line, line)
	}
}

func TestGhListFromCopy(t *testing.T) {
	t.Parallel()
	e, _ := viewEnv(t)
	fillViewCopy(t, e)
	calls := stubGhCommand(e, "from gh", false)
	for golden, lines := range map[string][]string{
		"gh-issue-list": {"issue list", "issue list --state closed", "issue list -L 1", "issue list --state=all --limit 2"},
		"gh-pr-list":    {"pr list", "pr list -s closed", "pr list --state merged", "pr list --limit 1"},
	} {
		var got strings.Builder
		for _, line := range lines {
			code, stdout, stderr := runGhArgs(e, line)
			if code != 0 || stderr != "" {
				t.Errorf("%s: exit code = %d, stderr = %q, want 0", line, code, stderr)
			}
			got.WriteString("$ " + line + "\n" + stdout)
		}
		assertGolden(t, golden, got.String())
	}
	if len(*calls) != 0 {
		t.Errorf("gh got %q, want no gh run", *calls)
	}
	if err := openTestCopy(t, e).Save(ghcopy.Repo{Host: "github.com", Name: "o/lib"}, []ghcopy.Item{{Number: 40, State: "OPEN", Title: "referenced"}}, nil, &ghcopy.Refresh{At: infoAt(9, 0)}); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"issue list --search x", "issue list --json number", "issue list --label bug", "issue list --state bogus", "issue list --limit 0", "pr list --author ann", "pr list --draft", "issue list --repo o/lib"} {
		*calls = nil
		assertGhAnswers(t, e, calls, line, line)
	}
}

func TestGhPRChecksFromCopy(t *testing.T) {
	t.Parallel()
	e, _ := viewEnv(t)
	fillViewCopy(t, e)
	calls := stubGhCommand(e, "from gh", false)
	var got strings.Builder
	for _, line := range []string{"pr checks 30", "pr checks feat/nine", "pr checks 31", "pr checks 26"} {
		code, stdout, stderr := runGhArgs(e, line)
		if stderr != "" {
			t.Errorf("%s: stderr = %q, want none", line, stderr)
		}
		fmt.Fprintf(&got, "$ %s\n%sexit %d\n", line, stdout, code)
	}
	assertGolden(t, "gh-pr-checks", got.String())
	if len(*calls) != 0 {
		t.Errorf("gh got %q, want no gh run", *calls)
	}
	full := ghcopy.Item{Number: 23, IsPR: true, State: "OPEN", Title: "Full page", Head: gh.Head{Branch: "feat/full", Repo: "o/r"}}
	for i := range gh.CheckPage {
		full.Head.Checks = append(full.Head.Checks, runCheck(fmt.Sprint("test ", i), "05:00:00", "05:01:00", "SUCCESS", "5/job/1"))
	}
	if err := openTestCopy(t, e).Save(infoRepo, []ghcopy.Item{full}, nil, &ghcopy.Refresh{At: infoAt(9, 0)}); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"pr checks", "pr checks 23", "pr checks 28", "pr checks 25", "pr checks 24", "pr checks 30 --watch", "pr checks 30 --required", "pr checks 30 --json name"} {
		*calls = nil
		assertGhAnswers(t, e, calls, line, line)
	}
}

func TestGhRunLogFromCopy(t *testing.T) {
	t.Parallel()
	e, _ := viewEnv(t)
	fillViewCopy(t, e)
	text := "test\tgo test\tFAIL TestNine\n"
	if err := openTestCopy(t, e).SaveLog(infoRepo, "77", ghcopy.RunLog{Attempt: "2026-01-02T05:00:00Z", Text: text}); err != nil {
		t.Fatal(err)
	}
	calls := stubGhCommand(e, "from gh", false)
	code, stdout, stderr := runGhArgs(e, "run view 77 --log-failed")
	if code != 0 || stdout != text || stderr != "" || len(*calls) != 0 {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, gh got %q, want the saved log without a gh run", code, stdout, stderr, *calls)
	}
	for _, line := range []string{"run view 78 --log-failed", "run view 77", "run view 77 --log", "run view 77 --log-failed --job 5"} {
		*calls = nil
		assertGhAnswers(t, e, calls, line, line)
	}
}
