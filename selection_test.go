package main

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
)

// setRangeIssues makes rangeIssues list the issues among issues from first
// to last, and returns the lookups it received.
func setRangeIssues(t *testing.T, e *env, issues ...int) *[][2]int {
	t.Helper()
	e.rangePRs = func(*env, int, int) ([]int, error) { return nil, nil }
	var lookups [][2]int
	e.rangeIssues = func(_ *env, first, last int) ([]int, error) {
		lookups = append(lookups, [2]int{first, last})
		var inside []int
		for _, n := range issues {
			if first <= n && n <= last {
				inside = append(inside, n)
			}
		}
		return inside, nil
	}
	return &lookups
}

// setRangeAnswer makes stdin a terminal that answers answer, or with an empty
// answer not a terminal.
func setRangeAnswer(t *testing.T, e *env, answer string) {
	t.Helper()
	e.stdinIsTerminal = func() bool { return answer != "" }
	e.stdin = strings.NewReader(answer + "\n")
}

// setPicker makes stdin and stdout terminals, and makes the picker read
// keys from the key bytes in input.
func setPicker(e *env, input string) {
	e.stdinIsTerminal = func() bool { return true }
	e.isTerminal = func(io.Writer) bool { return true }
	e.termWidth = func(io.Writer) int { return 0 }
	e.termHeight = func(io.Writer) int { return 0 }
	e.pickInput = func() (io.Reader, func(), error) { return strings.NewReader(input), func() {}, nil }
}

func TestExpandRanges(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	eleven := []int{20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30}
	note := "bot-sessions: 20:30 covers 11 issues and pull requests in every state, from #20 to #30. bot-sessions N acts only on each issue with a next step.\n"
	for _, tc := range []struct {
		name        string
		sel         string
		kinds       kindFlags
		args        []string
		issues      []int
		answer      string
		want        selection
		code        int
		ok          bool
		stdout      string
		stderr      string
		wantLookups [][2]int
	}{
		{name: "mixed and repeated", args: []string{"380", "12:16", "13"}, issues: []int{12, 13, 14, 16, 380},
			want: selection{issues: []int{380, 12, 13, 14, 16}}, ok: true, wantLookups: [][2]int{{12, 16}}},
		{name: "two ranges", args: []string{"12:13", "15:16"}, issues: []int{12, 13, 14, 15, 16},
			want: selection{issues: []int{12, 13, 15, 16}}, ok: true, wantLookups: [][2]int{{12, 16}}},
		{name: "huge range", args: []string{"1:9223372036854775807"}, issues: []int{3, 5},
			want: selection{issues: []int{3, 5}}, ok: true, wantLookups: [][2]int{{1, 9223372036854775807}}},
		{name: "plain numbers", args: []string{"3", "draft-1", "3"}, issues: []int{3},
			want: selection{issues: []int{3}, labels: []string{"draft-1"}}, ok: true},
		{name: "no issue", args: []string{"20:30"}, issues: []int{5},
			code: 1, stderr: "bot-sessions: \"20:30\" names no issue or pull request\n", wantLookups: [][2]int{{20, 30}}},
		{name: "large range without a terminal", args: []string{"20:30"}, issues: eleven,
			want: selection{issues: eleven}, ok: true, stderr: note, wantLookups: [][2]int{{20, 30}}},
		{name: "large range declined", args: []string{"20:30"}, issues: eleven, answer: "n",
			stdout: "Continue? [y/N] ran no command\n", stderr: note, wantLookups: [][2]int{{20, 30}}},
		{name: "large range accepted", args: []string{"20:30"}, issues: eleven, answer: "y",
			want: selection{issues: eleven}, ok: true, stdout: "Continue? [y/N] ", stderr: note, wantLookups: [][2]int{{20, 30}}},
		{name: "large range of issues only", kinds: kindFlags{issuesOnly: true}, args: []string{"20:30"}, issues: eleven,
			want: selection{issues: eleven}, ok: true, stderr: "bot-sessions: 20:30 covers 11 issues in every state, from #20 to #30. bot-sessions N acts only on each issue with a next step.\n", wantLookups: [][2]int{{20, 30}}},
		{name: "large range for plan", sel: "plan", args: []string{"20:30"}, issues: eleven,
			want: selection{issues: eleven}, ok: true, stderr: "bot-sessions plan: 20:30 names 11 numbers, #20 to #30\n", wantLookups: [][2]int{{20, 30}}},
		{name: "ten issues", args: []string{"20:29"}, issues: eleven, answer: "n",
			want: selection{issues: eleven[:10]}, ok: true, wantLookups: [][2]int{{20, 29}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookups := setRangeIssues(t, e, tc.issues...)
			setRangeAnswer(t, e, tc.answer)
			s := actionSelector(tc.sel, tc.kinds)
			items, err := issuerange.ParseArgs(tc.args, true)
			if err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			got, code, ok := e.expandRanges(s, items, &stdout, &stderr)
			if !slices.Equal(got.issues, tc.want.issues) || !slices.Equal(got.labels, tc.want.labels) || code != tc.code || ok != tc.ok {
				t.Errorf("expandRanges(%q) = %v, %d, %v; want %v, %d, %v", tc.args, got, code, ok, tc.want, tc.code, tc.ok)
			}
			if stdout.String() != tc.stdout || stderr.String() != tc.stderr {
				t.Errorf("stdout = %q, stderr = %q; want %q, %q", stdout.String(), stderr.String(), tc.stdout, tc.stderr)
			}
			if !slices.Equal(*lookups, tc.wantLookups) {
				t.Errorf("lookups = %v, want %v", *lookups, tc.wantLookups)
			}
		})
	}
}

// selectingCommands lists each command that selects issues through
// selectIssues, with its usage line.
var selectingCommands = map[string]string{
	"approve": approveUsage,
	"build":   buildUsage,
	"plan":    planUsage,
	"restart": restartUsage,
	"merge":   mergeUsage,
	"end":     endUsage,
	"review":  reviewUsage,
	"submit":  submitUsage,
	"wait":    waitUsage,
}

func TestSelectionUsageErrors(t *testing.T) {
	t.Parallel()
	for name, usage := range selectingCommands {
		for _, tc := range []struct {
			args []string
			want string
		}{
			{nil, "name at least one issue number or range, or use --all"},
			{[]string{"--all", "14"}, "--all can't be used with numbers"},
			{[]string{"14", "--all"}, "--all can't be used with numbers"},
			{[]string{"14", "abc"}, `"abc" is neither an issue number nor a range FIRST:LAST`},
			{[]string{"0"}, `"0" is neither an issue number nor a range FIRST:LAST`},
			{[]string{"400:395"}, `"400:395" is a range whose FIRST is greater than its LAST`},
			{[]string{"--issues-only", "--prs-only", "14"}, "--issues-only can't be used with --prs-only"},
			{[]string{"--all", "--prs-only"}, "--prs-only can't be used with --all"},
			{[]string{"--issues-only"}, "--issues-only needs at least one number or range"},
		} {
			e := testEnv(t, t.TempDir())
			var stdout, stderr bytes.Buffer
			code := e.run(append([]string{name}, tc.args...), &stdout, &stderr)
			want := "bot-sessions " + name + ": " + tc.want + "\n" + usage + "\n"
			if code != 2 || stderr.String() != want || stdout.Len() != 0 {
				t.Errorf("%s %q: exit code = %d, stdout = %q, stderr = %q; want 2, none and %q", name, tc.args, code, stdout.String(), stderr.String(), want)
			}
		}
	}
}

func TestNextSelectionUsageErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--dry-run"}, "name at least one issue number or range, or use --all"},
		{[]string{"--all", "14"}, "--all can't be used with numbers"},
		{[]string{"14", "--all"}, "--all can't be used with numbers"},
		{[]string{"14", "abc"}, `"abc" is neither an issue number nor a range FIRST:LAST`},
		{[]string{"14", "0"}, `"0" is neither an issue number nor a range FIRST:LAST`},
		{[]string{"14", "400:395"}, `"400:395" is a range whose FIRST is greater than its LAST`},
		{[]string{"--issues-only", "--prs-only", "14"}, "--issues-only can't be used with --prs-only"},
		{[]string{"--all", "--prs-only"}, "--prs-only can't be used with --all"},
		{[]string{"--issues-only"}, "--issues-only needs at least one number or range"},
	} {
		e := testEnv(t, t.TempDir())
		var stdout, stderr bytes.Buffer
		code := e.run(tc.args, &stdout, &stderr)
		want := "bot-sessions: " + tc.want + "\n" + nextUsage + "\n"
		if code != 2 || stderr.String() != want || stdout.Len() != 0 {
			t.Errorf("%q: exit code = %d, stdout = %q, stderr = %q; want 2, none and %q", tc.args, code, stdout.String(), stderr.String(), want)
		}
	}
}

func TestApproveRepeatedNumberActsOnce(t *testing.T) {
	t.Parallel()
	dir := approveRepo(t, 14)
	e := testEnv(t, dir)
	writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan\n")
	setRangeIssues(t, e, 14)
	code, stdout, stderr := runApproveCode(e, "14", "14", "14:14")
	if want := "approved #14; next: bot-sessions 14\n"; code != 0 || stdout != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q; want 0 and %q", code, stdout, stderr, want)
	}
}

func TestApprovePicker(t *testing.T) {
	t.Parallel()
	dir := approveRepo(t, 14, 16)
	e := testEnv(t, dir)
	writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan\n")
	writeFile(t, filepath.Join(dir, "plans", "16.draft.md"), "# Plan\n")
	// Down, then Space checks #16, and Enter confirms.
	setPicker(e, "\x1b[B \r")
	code, stdout, stderr := runApproveCode(e)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "  [ ] #14  plan session\n> [x] #16  plan session"
	if !strings.Contains(stdout, want) {
		t.Errorf("stdout = %q, want the list %q", stdout, want)
	}
	if want := leaveAltScreen + "approved #16; next: bot-sessions 16\n"; !strings.HasSuffix(stdout, want) {
		t.Errorf("stdout = %q, want it to end with %q", stdout, want)
	}
	if got, want := planFiles(t, dir), "12.md, 14.draft.md, 16.approved, 16.draft.md"; got != want {
		t.Errorf("plan files = %q, want %q", got, want)
	}
}

func TestApprovePickerCancel(t *testing.T) {
	t.Parallel()
	dir := approveRepo(t, 14)
	e := testEnv(t, dir)
	writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan\n")
	setPicker(e, " q")
	code, stdout, stderr := runApproveCode(e)
	if code != 0 || !strings.HasSuffix(stdout, leaveAltScreen+"picked no issue\n") || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q; want 0 and picked no issue", code, stdout, stderr)
	}
	if got, want := planFiles(t, dir), "12.md, 14.draft.md"; got != want {
		t.Errorf("plan files = %q, want %q", got, want)
	}
}

func TestPickerWithoutCandidates(t *testing.T) {
	t.Parallel()
	e := testEnv(t, approveRepo(t))
	setPicker(e, "\r")
	code, stdout, stderr := runApproveCode(e)
	if want := "found no issue for bot-sessions approve\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q; want 0 and %q", code, stdout, stderr, want)
	}
}

func TestApproveByPullRequest(t *testing.T) {
	t.Parallel()
	dir := approveRepo(t, 14)
	e := testEnv(t, dir)
	writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan\n")
	calls := setPRs(t, e, map[int][]int{20: {14}}, nil)
	code, stdout, stderr := runApproveCode(e, "20")
	if want := "PR #20 closes #14\napproved #14; next: bot-sessions 14\n"; code != 0 || stdout != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q; want 0 and %q", code, stdout, stderr, want)
	}
	if want := [][]int{{20}}; !slices.EqualFunc(*calls, want, slices.Equal) {
		t.Errorf("lookups = %v, want %v", *calls, want)
	}
}

func TestNextByPullRequest(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	setStages(t, e, map[int]gh.MergeTarget{14: openIssue}, []gh.Issue{issue(14)})
	setPRs(t, e, map[int][]int{20: {14}}, nil)
	ran := recordCommands(t, e)
	code, stdout, stderr := runNextCode(e, "20")
	if code != 0 || !strings.HasPrefix(stdout, "PR #20 closes #14\n") {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q; want 0 and the pull request's issue first", code, stdout, stderr)
	}
	if !slices.Equal(*ran, []string{"plan 14"}) {
		t.Errorf("commands = %q, want plan 14", *ran)
	}
}

func TestSelectionKinds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		kinds   kindFlags
		args    []string
		want    []int
		code    int
		stdout  string
		stderr  string
		lookups [][]int
	}{
		{name: "both kinds", args: []string{"12:14"}, want: []int{12, 14},
			stdout: "PR #13 closes #12\n", lookups: [][]int{{13}}},
		{name: "typed pull request", args: []string{"30", "14"}, want: []int{16, 14},
			stdout: "PR #30 closes #16\n", lookups: [][]int{{30, 14}}},
		{name: "issues only", kinds: kindFlags{issuesOnly: true}, args: []string{"12:14"}, want: []int{12, 14}},
		{name: "issues only rejects a pull request", kinds: kindFlags{issuesOnly: true}, args: []string{"12:14", "30"}, code: 2,
			stderr: "bot-sessions approve: #30 is a pull request, and --issues-only leaves pull requests out\n" + approveUsage + "\n", lookups: [][]int{{30}}},
		{name: "pull requests only", kinds: kindFlags{prsOnly: true}, args: []string{"12:14"}, want: []int{12},
			stdout: "PR #13 closes #12\n", lookups: [][]int{{13}}},
		{name: "pull requests only rejects an issue", kinds: kindFlags{prsOnly: true}, args: []string{"30", "14"}, code: 2,
			stderr: "bot-sessions approve: #14 isn't a pull request, and --prs-only leaves issues out\n" + approveUsage + "\n", lookups: [][]int{{30, 14}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := testEnv(t, newRepo(t))
			setRangeIssues(t, e, 12, 14)
			e.rangePRs = func(_ *env, first, last int) ([]int, error) { return []int{13}, nil }
			calls := setPRs(t, e, map[int][]int{13: {12}, 30: {16}}, nil)
			var stdout, stderr bytes.Buffer
			sel, code, _ := e.selectIssues(planSelector("approve", approveUsage, tc.kinds), false, tc.args, &stdout, &stderr)
			if !slices.Equal(sel.issues, tc.want) || code != tc.code {
				t.Errorf("issues = %v, code = %d; want %v, %d", sel.issues, code, tc.want, tc.code)
			}
			if stdout.String() != tc.stdout || stderr.String() != tc.stderr {
				t.Errorf("stdout = %q, stderr = %q; want %q, %q", stdout.String(), stderr.String(), tc.stdout, tc.stderr)
			}
			if !slices.EqualFunc(*calls, tc.lookups, slices.Equal) {
				t.Errorf("lookups = %v, want %v", *calls, tc.lookups)
			}
		})
	}
}

func TestResolvePRs(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	calls := setPRs(t, e, map[int][]int{20: {14, 15}, 21: {}, 22: {12, 15}}, nil)
	var stdout, stderr bytes.Buffer
	sel, code, ok := e.resolvePRs(selector{name: "merge", usage: mergeUsage}, selection{issues: []int{12, 20, 21, 22, 16}}, &stdout, &stderr)
	if want := []int{12, 14, 15, 16}; !ok || code != 0 || !slices.Equal(sel.issues, want) {
		t.Errorf("issues = %v, %d, %v; want %v, 0, true", sel.issues, code, ok, want)
	}
	if want := map[int]int{14: 20, 15: 20, 12: 22}; !maps.Equal(sel.fromPR, want) || !slices.Equal(sel.named, []int{12, 20, 21, 22, 16}) {
		t.Errorf("fromPR = %v, named = %v; want %v and [12 20 21 22 16]", sel.fromPR, sel.named, want)
	}
	if want := "PR #20 closes #14, #15\nPR #21 closes no issue in this repository\nPR #22 closes #12, #15\n"; stdout.String() != want || stderr.Len() != 0 {
		t.Errorf("stdout = %q, stderr = %q; want %q and none", stdout.String(), stderr.String(), want)
	}
	if want := [][]int{{12, 20, 21, 22, 16}}; !slices.EqualFunc(*calls, want, slices.Equal) {
		t.Errorf("lookups = %v, want %v", *calls, want)
	}
}

func TestResolvePRsLookupFails(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPRs(t, e, nil, errors.New("gh api graphql: exit status 1: Bad credentials"))
	var stdout, stderr bytes.Buffer
	_, code, ok := e.resolvePRs(selector{name: "plan", usage: planUsage}, selection{issues: []int{20}}, &stdout, &stderr)
	if want := "bot-sessions plan: gh api graphql: exit status 1: Bad credentials\n"; ok || code != 1 || stderr.String() != want || stdout.Len() != 0 {
		t.Errorf("code = %d, ok = %v, stdout = %q, stderr = %q; want 1, false and %q", code, ok, stdout.String(), stderr.String(), want)
	}
}
