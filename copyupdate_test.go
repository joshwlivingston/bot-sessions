package main

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
)

var aliasNumber = regexp.MustCompile(`n(\d+): issueOrPullRequest`)

// stubItems makes e's GraphQL queries answer each number with an open issue
// named after it, in whichever repository the query names.
func stubItems(e *env) {
	e.gh.GraphQL = func(_ context.Context, host, repo, query string, _ map[string]string) ([]byte, error) {
		fields := []string{`"nameWithOwner":"` + strings.TrimPrefix(repo, host+"/") + `"`}
		for _, m := range aliasNumber.FindAllStringSubmatch(query, -1) {
			fields = append(fields, `"n`+m[1]+`":{"__typename":"Issue","number":`+m[1]+`,"state":"OPEN","title":"Issue `+m[1]+`"}`)
		}
		return []byte(`{"data":{"repository":{` + strings.Join(fields, ",") + `}}}`), nil
	}
}

// copied lists the numbers that e's local copy holds for r, sorted.
func copied(t *testing.T, e *env, r ghcopy.Repo, numbers ...int) []int {
	t.Helper()
	db := openTestCopy(t, e)
	var held []int
	for _, n := range numbers {
		if _, ok, err := db.Item(r, n); err != nil {
			t.Fatal(err)
		} else if ok {
			held = append(held, n)
		}
	}
	return held
}

// recordUpdates makes e record the numbers that each write sends to the
// local copy, and returns them sorted.
func recordUpdates(e *env) func() []int {
	var numbers []int
	e.updateCopy = func(_ *env, _ string, targets []copyTarget) error {
		for _, t := range targets {
			numbers = append(numbers, t.numbers...)
		}
		return nil
	}
	return func() []int {
		got := slices.Clone(numbers)
		slices.Sort(got)
		return slices.Compact(got)
	}
}

var issueReplies = map[string]string{
	"api repos/o/r/issues/84 --jq .id":      "1084\n",
	"api repos/a/b/issues/12 --jq .id":      "2012\n",
	"api repos/o/r/issues/135 --jq .number": "135\n",
	"issue create --repo o/r --title Fix it --body-file body.md --label bug --label docs --label bot-sessions": "https://github.com/o/r/issues/140\n",
	"api repos/o/r/issues/140 --jq .id": "1140\n",
}

func TestIssueUpdatesCopy(t *testing.T) {
	t.Parallel()
	app, other := ghcopy.Repo{Host: "github.com", Name: "o/r"}, ghcopy.Repo{Host: "github.com", Name: "a/b"}
	for _, createFails := range []bool{false, true} {
		e := testEnv(t, t.TempDir())
		var failures map[string]string
		if createFails {
			failures = map[string]string{"issue create --repo o/r --title Fix it --body-file body.md --label bug --label docs --label bot-sessions": "HTTP 502"}
		}
		fakeGh(t, e, issueReplies, failures)
		e.updateCopy = defaultUpdateCopy
		stubItems(e)
		code, _, stderr := runIssueArgs(e, issueArgs...)
		wantApp := []int{84, 135, 140}
		if createFails {
			wantApp = []int{84, 135}
		}
		if wantCode := map[bool]int{false: 0, true: 1}[createFails]; code != wantCode || strings.Contains(stderr, "warning") {
			t.Errorf("create fails %v: exit code = %d, stderr = %q, want %d without a warning", createFails, code, stderr, wantCode)
		}
		if got := copied(t, e, app, 84, 135, 140); !slices.Equal(got, wantApp) {
			t.Errorf("create fails %v: copy of o/r holds %v, want %v", createFails, got, wantApp)
		}
		if got := copied(t, e, other, 12); !slices.Equal(got, []int{12}) {
			t.Errorf("create fails %v: copy of a/b holds %v, want [12]", createFails, got)
		}
	}
}

func TestIssueKeepsExitCodeWhenCopyUpdateFails(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	fakeGh(t, e, issueReplies, nil)
	e.updateCopy = defaultUpdateCopy
	e.gh.GraphQL = func(context.Context, string, string, string, map[string]string) ([]byte, error) {
		return nil, errors.New("HTTP 502")
	}
	code, stdout, stderr := runIssueArgs(e, issueArgs...)
	if code != 0 || !strings.Contains(stdout, "created #140") {
		t.Errorf("exit code = %d, stdout = %q, want 0 and the created issue", code, stdout)
	}
	if want := "bot-sessions issue: warning: updating the local copy: "; !strings.HasPrefix(stderr, want) || !strings.Contains(stderr, "HTTP 502") {
		t.Errorf("stderr = %q, want it to start with %q and name the failure", stderr, want)
	}
}

func TestSubmitUpdatesCopy(t *testing.T) {
	t.Parallel()
	e, f, root := submitRepo(t)
	updates := recordUpdates(e)
	writePRDraft(t, root, 12, "feat: add a\n\nAdds a.\n\nCloses #12.\n")
	if code, _, stderr := runSubmitCode(e, "12"); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if got := updates(); !slices.Equal(got, []int{12, 30}) {
		t.Errorf("after the create, updates = %v, want [12 30]", got)
	}
	f.prs[0].Issues = []int{12, 13}
	writePRDraft(t, root, 12, "feat: add a and b\n\nAdds a and b.\n\nCloses #12.\n")
	if code, _, stderr := runSubmitCode(e, "12"); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if got := updates(); !slices.Equal(got, []int{12, 13, 30}) {
		t.Errorf("after the edit, updates = %v, want [12 13 30]", got)
	}
}

func TestSubmitUpdatesCopyAfterFailedCreate(t *testing.T) {
	t.Parallel()
	e, _, root := submitRepo(t)
	updates := recordUpdates(e)
	e.createPR = func(*env, string, string, string, string, string, string) (int, error) {
		return 0, errors.New("gh pr create: HTTP 502")
	}
	e.fetchHeadPRs = func(_ *env, _, _, branch, owner string) ([]gh.HeadPR, error) {
		if branch != "feat/x" || owner != "me" {
			t.Errorf("head = %s:%s, want me:feat/x", owner, branch)
		}
		return []gh.HeadPR{{Number: 31, State: "OPEN"}}, nil
	}
	writePRDraft(t, root, 12, "feat: add a\n\nAdds a.\n\nCloses #12.\n")
	code, _, stderr := runSubmitCode(e, "12")
	if code != 1 || !strings.Contains(stderr, "HTTP 502") {
		t.Errorf("exit code = %d, stderr = %q, want 1 and the failure", code, stderr)
	}
	if got := updates(); !slices.Equal(got, []int{12, 31}) {
		t.Errorf("updates = %v, want [12 31]", got)
	}
}

func TestMergeUpdatesCopy(t *testing.T) {
	t.Parallel()
	for _, fails := range []bool{false, true} {
		var failing []int
		if fails {
			failing = []int{20}
		}
		e, _ := setMerge(t, map[int]gh.MergeTarget{12: {OpenPRs: []int{20}}, 20: {IsPR: true, State: "OPEN"}}, failing...)
		e.fetchNumbers = func(_ *env, _, _ string, numbers []int) (map[int][]int, error) {
			if !slices.Equal(numbers, []int{20}) {
				t.Errorf("closings asked for %v, want [20]", numbers)
			}
			return map[int][]int{20: {12, 13}}, nil
		}
		updates := recordUpdates(e)
		code, _, _ := runMergeCode(e, "12")
		if want := map[bool]int{false: 0, true: 1}[fails]; code != want {
			t.Errorf("merge fails %v: exit code = %d, want %d", fails, code, want)
		}
		if got := updates(); !slices.Equal(got, []int{12, 13, 20}) {
			t.Errorf("merge fails %v: updates = %v, want [12 13 20]", fails, got)
		}
	}
}
