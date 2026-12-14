package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// setMerge makes fetchMergeTargets return targets, and records each pull
// request that mergePR merges. Merging a pull request in failing fails.
func setMerge(t *testing.T, targets map[int]mergeTarget, failing ...int) *[]int {
	t.Helper()
	newRepo(t)
	fakeStatusTools(t)
	writeRoborevHook(t, ".git/hooks")
	oldFetch, oldMerge, oldHead, oldList := fetchMergeTargets, mergePR, fetchPRHead, listReviews
	t.Cleanup(func() { fetchMergeTargets, mergePR, fetchPRHead, listReviews = oldFetch, oldMerge, oldHead, oldList })
	fetchMergeTargets = func(_, _ string, numbers []int) (map[int]mergeTarget, error) {
		return targets, nil
	}
	// Each pull request's head is a commit named after it, with a closed
	// branch review.
	fetchPRHead = func(_, _ string, pr int) (prHead, error) {
		return prHead{branch: fmt.Sprintf("feat/%d", pr), sha: fmt.Sprintf("sha%d", pr)}, nil
	}
	setBranchReviews(t, func(branch string) string {
		pr := strings.TrimPrefix(branch, "feat/")
		return `[{"id":1,"status":"done","closed":true,"git_ref":"branch-review:sha` + pr + `"}]`
	})
	var merged []int
	mergePR = func(_, _ string, pr int, head string, stdout, _ io.Writer) error {
		if want := fmt.Sprintf("sha%d", pr); head != want {
			t.Errorf("PR #%d merged at head %q, want the checked head %q", pr, head, want)
		}
		if slices.Contains(failing, pr) {
			return errors.New("exit status 1")
		}
		merged = append(merged, pr)
		return nil
	}
	return &merged
}

func runMergeCode(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"merge"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestMerge(t *testing.T) {
	targets := map[int]mergeTarget{
		12: {openPRs: []int{20}},
		14: {openPRs: []int{21}},
		20: {isPR: true, state: "OPEN"},
		21: {isPR: true, state: "OPEN"},
		22: {isPR: true, state: "OPEN"},
	}
	for _, tc := range []struct {
		name       string
		args       []string
		stdout     string
		wantMerged []int
	}{
		{"issue", []string{"12"}, "PR #20 closes #12\nmerging PR #20\n", []int{20}},
		{"pull request", []string{"22"}, "merging PR #22\n", []int{22}},
		{"issue and its pull request", []string{"12", "20", "14"}, "PR #20 closes #12\nPR #21 closes #14\nmerging PR #20\nmerging PR #21\n", []int{20, 21}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			merged := setMerge(t, targets)
			code, stdout, stderr := runMergeCode(tc.args...)
			if code != 0 || stderr != "" {
				t.Fatalf("exit code = %d, stderr = %q", code, stderr)
			}
			if stdout != tc.stdout {
				t.Errorf("stdout = %q, want %q", stdout, tc.stdout)
			}
			if !slices.Equal(*merged, tc.wantMerged) {
				t.Errorf("merged = %v, want %v", *merged, tc.wantMerged)
			}
		})
	}
}

func TestMergeResolveFails(t *testing.T) {
	targets := map[int]mergeTarget{
		12: {openPRs: []int{20}},
		14: {},
		16: {openPRs: []int{21, 23}},
		20: {isPR: true, state: "OPEN"},
		22: {isPR: true, state: "MERGED"},
		24: {isPR: true, state: "CLOSED"},
	}
	for _, tc := range []struct {
		name, arg, stderr string
	}{
		{"no pull request", "14", "bot-sessions merge: #14 has no open pull request that closes it\n"},
		{"several pull requests", "16", "bot-sessions merge: #16 has several open pull requests that close it: #21, #23\n"},
		{"merged pull request", "22", "bot-sessions merge: PR #22 is merged\n"},
		{"closed pull request", "24", "bot-sessions merge: PR #24 is closed\n"},
		{"nothing", "99", "bot-sessions merge: #99 names no issue or pull request in this repository\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			merged := setMerge(t, targets)
			code, _, stderr := runMergeCode("12", tc.arg, "20")
			if want := tc.stderr + "bot-sessions merge: merged nothing\n"; code != 1 || stderr != want {
				t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
			}
			if len(*merged) != 0 {
				t.Errorf("merged = %v, want none", *merged)
			}
		})
	}
}

func TestMergeStopsAtFailedMerge(t *testing.T) {
	merged := setMerge(t, map[int]mergeTarget{
		20: {isPR: true, state: "OPEN"},
		21: {isPR: true, state: "OPEN"},
		22: {isPR: true, state: "OPEN"},
	}, 21)
	code, _, stderr := runMergeCode("20", "21", "22")
	want := "bot-sessions merge: PR #21: exit status 1\nbot-sessions merge: left unmerged: #21, #22\n"
	if code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if !slices.Equal(*merged, []int{20}) {
		t.Errorf("merged = %v, want [20]", *merged)
	}
}

// setBranchReviews makes roborev list, run with --branch, print jobs(branch).
func setBranchReviews(t *testing.T, jobs func(branch string) string) {
	t.Helper()
	listReviews = func(_ string, args ...string) ([]byte, error) {
		if len(args) != 2 || args[0] != "--branch" {
			t.Errorf("roborev list args = %q, want --branch and a branch", args)
			return []byte("[]"), nil
		}
		return []byte(jobs(args[1])), nil
	}
}

func TestMergeChecksBranchReviews(t *testing.T) {
	targets := map[int]mergeTarget{
		20: {isPR: true, state: "OPEN"},
		21: {isPR: true, state: "OPEN"},
	}
	for _, tc := range []struct {
		name, jobs, stderr string
	}{
		{"open review of the head", `[{"id":5,"status":"done","git_ref":"branch-review:sha21"}]`, "PR #21 at sha21 has branch review job 5, which is open; run bot-sessions review 21"},
		{"failed review of the head", `[{"id":4,"status":"done","closed":true,"git_ref":"branch-review:sha21"},{"id":5,"status":"failed","closed":true,"git_ref":"branch-review:sha21"}]`, "PR #21 at sha21 has branch review job 5 with status failed; run bot-sessions review 21"},
		{"review of an older commit", `[{"id":5,"status":"done","closed":true,"git_ref":"branch-review:old"}]`, "PR #21 at sha21 lacks a branch review; run bot-sessions review 21"},
		{"commit review only", `[{"id":5,"status":"done","closed":true,"git_ref":"sha21"}]`, "PR #21 at sha21 lacks a branch review; run bot-sessions review 21"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			merged := setMerge(t, targets)
			setBranchReviews(t, func(branch string) string {
				if branch == "feat/21" {
					return tc.jobs
				}
				return `[{"id":1,"status":"done","closed":true,"git_ref":"branch-review:sha20"}]`
			})
			code, _, stderr := runMergeCode("20", "21")
			want := "bot-sessions merge: " + tc.stderr + "\nbot-sessions merge: merged nothing\n"
			if code != 1 || stderr != want {
				t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
			}
			if len(*merged) != 0 {
				t.Errorf("merged = %v, want none", *merged)
			}
		})
	}
}

func TestDashCMergeChecksBranchReviews(t *testing.T) {
	setMerge(t, map[int]mergeTarget{21: {isPR: true, state: "OPEN"}})
	setBranchReviews(t, func(string) string { return "[]" })
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runFrom(t, t.TempDir(), "-C", dir, "merge", "21")
	want := "bot-sessions merge: PR #21 at sha21 lacks a branch review; run bot-sessions -C " + shellQuote(dir) + " review 21\n"
	if code != 1 || !strings.HasPrefix(stderr, want) {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
}

func TestMergeBranchReviewLookupFails(t *testing.T) {
	targets := map[int]mergeTarget{20: {isPR: true, state: "OPEN"}}
	for _, tc := range []struct {
		name    string
		prepare func()
		stderr  string
	}{
		{"pull request head", func() {
			fetchPRHead = func(string, string, int) (prHead, error) { return prHead{}, errors.New("gh pr view: exit status 1") }
		}, "PR #20: gh pr view: exit status 1"},
		{"roborev list", func() {
			listReviews = func(string, ...string) ([]byte, error) { return nil, errors.New("daemon not running") }
		}, "PR #20: roborev list: daemon not running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			merged := setMerge(t, targets)
			tc.prepare()
			code, _, stderr := runMergeCode("20")
			want := "bot-sessions merge: " + tc.stderr + "\nbot-sessions merge: merged nothing\n"
			if code != 1 || stderr != want {
				t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
			}
			if len(*merged) != 0 {
				t.Errorf("merged = %v, want none", *merged)
			}
		})
	}
}

func TestMergeRejectsWord(t *testing.T) {
	merged := setMerge(t, nil)
	code, _, stderr := runMergeCode("12", "x")
	if want := "bot-sessions merge: \"x\" is not an issue or pull request number\n"; code != 2 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 2 and %q", code, stderr, want)
	}
	if len(*merged) != 0 {
		t.Errorf("merged = %v, want none", *merged)
	}
}

func TestParseMergeTargets(t *testing.T) {
	// gh prints this, and exits with status 1, when one number names nothing.
	out := `{"data":{"repository":{"nameWithOwner":"o/app",` +
		`"n12":{"__typename":"Issue","closedByPullRequestsReferences":{"nodes":[` +
		`{"number":20,"state":"OPEN","repository":{"nameWithOwner":"O/App"}},` +
		`{"number":21,"state":"CLOSED","repository":{"nameWithOwner":"o/app"}},` +
		`{"number":23,"state":"MERGED","repository":{"nameWithOwner":"o/app"}},` +
		`{"number":5,"state":"OPEN","repository":{"nameWithOwner":"me/app"}}]}},` +
		`"n14":{"__typename":"Issue","closedByPullRequestsReferences":{"nodes":[]}},` +
		`"n22":{"__typename":"PullRequest","state":"MERGED"},"n99999":null}},` +
		`"errors":[{"type":"NOT_FOUND","path":["repository","n99999"],"message":"Could not resolve to an issue or pull request with the number of 99999."}]}`
	got, err := parseMergeTargets([]byte(out), []int{12, 14, 22, 99999})
	want := map[int]mergeTarget{
		12: {openPRs: []int{20}},
		14: {},
		22: {isPR: true, state: "MERGED"},
	}
	if err != nil || !maps.EqualFunc(got, want, func(a, b mergeTarget) bool { return reflect.DeepEqual(a, b) }) {
		t.Errorf("parseMergeTargets = %+v, %v, want %+v", got, err, want)
	}
	forbidden := `{"data":{"repository":{"nameWithOwner":"o/app","n20":null}},"errors":[{"type":"FORBIDDEN","path":["repository","n20"],"message":"Resource not accessible by integration"}]}`
	if got, err := parseMergeTargets([]byte(forbidden), []int{20}); err == nil || err.Error() != "gh api graphql: Resource not accessible by integration" {
		t.Errorf("parseMergeTargets = %v, %v, want the FORBIDDEN error", got, err)
	}
}
