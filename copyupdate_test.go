package main

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
	"github.com/joshwlivingston/bot-sessions/internal/session"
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
		// The selection asks whether #12 names a pull request, and the copy
		// update asks which issues #20 closes.
		askedClosings := false
		e.fetchNumbers = func(_ *env, _, _ string, numbers []int) (map[int][]int, error) {
			if slices.Equal(numbers, []int{20}) {
				askedClosings = true
				return map[int][]int{20: {12, 13}}, nil
			}
			return nil, nil
		}
		updates := recordUpdates(e)
		code, _, _ := runMergeCode(e, "12")
		if want := map[bool]int{false: 0, true: 1}[fails]; code != want {
			t.Errorf("merge fails %v: exit code = %d, want %d", fails, code, want)
		}
		if !askedClosings {
			t.Errorf("merge fails %v: closings of [20] stayed unasked", fails)
		}
		if got := updates(); !slices.Equal(got, []int{12, 13, 20}) {
			t.Errorf("merge fails %v: updates = %v, want [12 13 20]", fails, got)
		}
	}
}

// The feeds of o/r, as the refresh asks for them.
const (
	issuesFeed = "repos/o/r/issues?state=all&sort=updated&direction=desc&per_page=100"
	eventsFeed = "repos/o/r/issues/events?per_page=100"
	runsFeed   = "repos/o/r/actions/runs?per_page=100"
)

// fillCopyWithFeeds fills o/r's copy with items, with each feed's ETag e1.
func fillCopyWithFeeds(t *testing.T, e *env, items ...ghcopy.Item) {
	t.Helper()
	r := ghcopy.Repo{Host: "github.com", Name: "o/r"}
	db := openTestCopy(t, e)
	if err := db.Track(r); err != nil {
		t.Fatal(err)
	}
	var feeds []ghcopy.Feed
	for name, url := range map[string]string{ghcopy.IssuesFeed: issuesFeed, ghcopy.EventsFeed: eventsFeed, ghcopy.RunsFeed: runsFeed} {
		feeds = append(feeds, ghcopy.Feed{Name: name, URL: url, ETag: "e1"})
	}
	if err := db.Save(r, items, nil, &ghcopy.Refresh{Feeds: feeds, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

// stubFeeds makes e's gh answer each feed request that changed names, keyed
// by its URL, with 200 and the body, and every other feed request with 304.
// GraphQL answers each number with nodes[number].
func stubFeeds(e *env, changed map[string]string, nodes map[int]string) {
	e.gh.Command = func(_ context.Context, _ string, args ...string) *exec.Cmd {
		if body, ok := changed[args[len(args)-1]]; ok {
			return helperCommand("stdout", "HTTP/2.0 200 OK\r\nEtag: e2\r\n\r\n"+body)
		}
		return helperCommand("stdout", "HTTP/2.0 304 Not Modified\r\n")
	}
	e.gh.GraphQL = func(_ context.Context, _, _, query string, _ map[string]string) ([]byte, error) {
		fields := []string{`"nameWithOwner":"o/r"`}
		for _, m := range aliasNumber.FindAllStringSubmatch(query, -1) {
			n, _ := strconv.Atoi(m[1])
			fields = append(fields, `"n`+m[1]+`":`+nodes[n])
		}
		return []byte(`{"data":{"repository":{` + strings.Join(fields, ",") + `}}}`), nil
	}
}

func TestMergeDecidesFromRefreshedCopy(t *testing.T) {
	t.Parallel()
	for _, closed := range []bool{false, true} {
		e, merged := setMerge(t, nil)
		stubGhRepo(t, e)
		e.fetchMergeTargets = defaultFetchMergeTargets
		e.checkCopy = defaultCheckCopy
		// #12's blocker sits in o/x, which the check leaves to the
		// background refresh.
		fillCopyWithFeeds(t, e,
			ghcopy.Item{Number: 12, State: "OPEN", BlockedBy: []gh.IssueRef{refIn("o/x", 1, "OPEN")}},
			ghcopy.Item{Number: 20, IsPR: true, State: "OPEN", Closes: []gh.IssueRef{ref(12, "OPEN")}, Head: gh.Head{Branch: "feat/20"}},
		)
		changed := map[string]string{}
		if closed {
			changed[eventsFeed] = `[{"id":9,"event":"closed","issue":{"number":20}}]`
		}
		stubFeeds(e, changed, map[int]string{20: `{"__typename":"PullRequest","number":20,"state":"CLOSED"}`})
		inner := e.gh.Command
		e.gh.Command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
			if strings.Contains(args[len(args)-1], "repos/o/x/") {
				t.Errorf("asked o/x's feed %s", args[len(args)-1])
			}
			return inner(ctx, dir, args...)
		}
		code, _, stderr := runMergeCode(e, "20")
		switch {
		case closed && (code != 1 || !strings.Contains(stderr, "PR #20 is closed")):
			t.Errorf("closed on GitHub: exit code = %d, stderr = %q, want 1 and PR #20 is closed", code, stderr)
		case !closed && (code != 0 || !slices.Equal(*merged, []int{20})):
			t.Errorf("unchanged on GitHub: exit code = %d, stderr = %q, merged %v, want #20 merged", code, stderr, *merged)
		}
	}
}

func TestMergeRereadsUnknownMergeable(t *testing.T) {
	t.Parallel()
	for _, mergeable := range []string{"MERGEABLE", "UNKNOWN"} {
		e, merged := setMerge(t, nil)
		stubGhRepo(t, e)
		e.fetchMergeTargets = defaultFetchMergeTargets
		e.checkCopy = defaultCheckCopy
		e.fetchPRHead = defaultFetchPRHead
		fillCopyWithFeeds(t, e,
			ghcopy.Item{Number: 12, State: "OPEN"},
			ghcopy.Item{Number: 20, IsPR: true, State: "OPEN", Closes: []gh.IssueRef{ref(12, "OPEN")}, Head: gh.Head{Branch: "feat/20", SHA: "sha20", Base: "main",
				Mergeable: "UNKNOWN", Checks: []gh.Check{{Name: "test", Status: "COMPLETED", Conclusion: "SUCCESS"}}}},
		)
		stubFeeds(e, nil, map[int]string{20: `{"__typename":"PullRequest","number":20,"state":"OPEN","headRefName":"feat/20","headRefOid":"sha20",` +
			`"baseRefName":"main","mergeable":"` + mergeable + `","closingIssuesReferences":{"nodes":[{"number":12,"state":"OPEN","repository":{"nameWithOwner":"o/r"}}]},` +
			`"commits":{"nodes":[{"commit":{"statusCheckRollup":{"contexts":{"nodes":[{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"SUCCESS"}]}}}}]}}`})
		code, _, stderr := runMergeCode(e, "20")
		switch {
		case mergeable == "MERGEABLE" && (code != 0 || !slices.Equal(*merged, []int{20})):
			t.Errorf("MERGEABLE on GitHub: exit code = %d, stderr = %q, merged %v, want #20 merged", code, stderr, *merged)
		case mergeable == "UNKNOWN" && (code != 1 || !strings.Contains(stderr, "GitHub is still checking PR #20 for conflicts with main")):
			t.Errorf("UNKNOWN on GitHub: exit code = %d, stderr = %q, want 1 and GitHub is still checking PR #20", code, stderr)
		}
	}
}

func TestReviewGateSeesNewFailedRun(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "feat/x")
	head := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	addRecord(t, e, session.Session{Issue: 14, Mode: "review", Worktree: dir, Started: time.Now()})
	stubGhRepo(t, e)
	e.checkCopy = defaultCheckCopy
	e.fetchPRHead = defaultFetchPRHead
	e.listBranchPRs = func(*env, string, string, string) ([]gh.BranchPR, error) { return []gh.BranchPR{{Number: 20}}, nil }
	fillCopyWithFeeds(t, e, ghcopy.Item{Number: 20, IsPR: true, State: "OPEN",
		Head: gh.Head{Branch: "feat/x", SHA: head, Base: "main", Mergeable: "MERGEABLE"}})
	stubFeeds(e, map[string]string{runsFeed: `{"workflow_runs":[{"head_sha":"` + head + `","updated_at":"2026-01-01T00:00:00Z"}]}`},
		map[int]string{20: `{"__typename":"PullRequest","number":20,"state":"OPEN","headRefName":"feat/x","headRefOid":"` + head + `",` +
			`"baseRefName":"main","mergeable":"MERGEABLE","commits":{"nodes":[{"commit":{"statusCheckRollup":{"contexts":{"nodes":[` +
			`{"__typename":"CheckRun","name":"check (windows-latest)","status":"COMPLETED","conclusion":"FAILURE","detailsUrl":"https://github.com/o/r/actions/runs/77/job/8"}]}}}}]}}`})
	jobs := `[{"id":1,"status":"done","closed":true,"git_ref":"branch-review:` + head + `"},{"id":2,"status":"done","closed":true,"git_ref":"pr-review:` + head + `"}]`
	stdout, stderr := runGate(t, e, dir, jobs, "--branch")
	if want := "failed: check (windows-latest)"; stderr != "" || !strings.Contains(stdout, want) {
		t.Errorf("stdout = %q, stderr = %q, want a block naming %q", stdout, stderr, want)
	}
}

func TestSubmitFailsWhenCheckFails(t *testing.T) {
	t.Parallel()
	e, f, root := submitRepo(t)
	e.checkCopy = func(*env, string, string) error { return errors.New("checking GitHub for changes: HTTP 502") }
	writePRDraft(t, root, 12, "feat: add a\n\nAdds a.\n\nCloses #12.\n")
	code, _, stderr := runSubmitCode(e, "12")
	if want := "#12: checking GitHub for changes: HTTP 502"; code != 1 || !strings.Contains(stderr, want) {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if len(f.calls) != 0 {
		t.Errorf("gh calls = %q, want none", f.calls)
	}
	if head := remoteHead(t, root, "feat/x"); head != "" {
		t.Errorf("origin's feat/x = %q, want the branch unpushed", head)
	}
}

func TestCheckCopyFillsNewRepositoryOnce(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	stubGhRepo(t, e)
	stubGitHub(e)
	inner := e.gh.Command
	var requests []string
	e.gh.Command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		requests = append(requests, args[len(args)-1])
		return inner(ctx, dir, args...)
	}
	if err := defaultCheckCopy(e, e.dir, "origin"); err != nil {
		t.Fatal(err)
	}
	slices.Sort(requests)
	if want := []string{runsFeed, eventsFeed, issuesFeed}; !slices.Equal(requests, want) {
		t.Errorf("requests = %q, want each feed once: %q", requests, want)
	}
}

func TestUpdateCopyReadsIssuesThatPullRequestCloses(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	stubGhRepo(t, e)
	r := ghcopy.Repo{Host: "github.com", Name: "o/r"}
	fillCopy(t, e, r, ghcopy.Item{Number: 30, IsPR: true, State: "OPEN", Closes: []gh.IssueRef{ref(13, "OPEN")}})
	var reads []string
	stubFeeds(e, nil, map[int]string{
		30: `{"__typename":"PullRequest","number":30,"state":"OPEN","closingIssuesReferences":{"nodes":[{"number":14,"state":"OPEN","repository":{"nameWithOwner":"o/r"}}]}}`,
		14: `{"__typename":"Issue","number":14,"state":"OPEN","title":"Issue 14"}`,
	})
	inner := e.gh.GraphQL
	e.gh.GraphQL = func(ctx context.Context, host, repo, query string, vars map[string]string) ([]byte, error) {
		for _, m := range aliasNumber.FindAllStringSubmatch(query, -1) {
			reads = append(reads, m[1])
		}
		return inner(ctx, host, repo, query, vars)
	}
	if err := defaultUpdateCopy(e, e.dir, []copyTarget{{numbers: []int{30}}}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"30", "14"}; !slices.Equal(reads, want) {
		t.Errorf("reads = %v, want %v", reads, want)
	}
	if got := copied(t, e, r, 14); !slices.Equal(got, []int{14}) {
		t.Errorf("copy holds %v, want #14", got)
	}
}

func TestUpdateCopyReportsMissingUpstreamOnce(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	err := defaultUpdateCopy(e, "", []copyTarget{{numbers: []int{1}}, {numbers: []int{2}}})
	if err == nil || strings.Count(err.Error(), "no clone names the repository") != 1 {
		t.Errorf("error = %v, want the missing upstream once", err)
	}
}

func TestReviewGateBlocksWhenCheckFails(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "feat/x")
	head := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	addRecord(t, e, session.Session{Issue: 14, Mode: "review", Worktree: dir, Started: time.Now()})
	e.checkCopy = func(*env, string, string) error { return errors.New("checking GitHub for changes: HTTP 502") }
	e.listBranchPRs = func(*env, string, string, string) ([]gh.BranchPR, error) {
		t.Error("read the pull requests after a failed check")
		return nil, nil
	}
	jobs := `[{"id":1,"status":"done","closed":true,"git_ref":"branch-review:` + head + `"},{"id":2,"status":"done","closed":true,"git_ref":"pr-review:` + head + `"}]`
	stdout, stderr := runGate(t, e, dir, jobs, "--branch")
	var got struct{ Decision, Reason string }
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout %q, stderr %q: %v", stdout, stderr, err)
	}
	if want := "bot-sessions can't check GitHub for changes to this branch's pull request: checking GitHub for changes: HTTP 502."; got.Decision != "block" || !strings.Contains(got.Reason, want) {
		t.Errorf("decision = %q, reason = %q, want block and %q", got.Decision, got.Reason, want)
	}
}
