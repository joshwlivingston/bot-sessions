package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// setPages makes fetchRepo return one page per call, in order.
func setPages(t *testing.T, pages ...[]byte) {
	t.Helper()
	old := fetchRepo
	var cursors []string
	fetchRepo = func(cursor string) ([]byte, error) {
		cursors = append(cursors, cursor)
		if len(cursors) > len(pages) {
			t.Fatalf("fetchRepo called %d times, want %d", len(cursors), len(pages))
		}
		return pages[len(cursors)-1], nil
	}
	t.Cleanup(func() { fetchRepo = old })
}

// setRepo makes fetchRepo return the issues and pull requests of repository o/r.
func setRepo(t *testing.T, issues []ghIssue, prs []ghPR) {
	t.Helper()
	var resp repoResponse
	resp.Data.Repository.NameWithOwner = "o/r"
	resp.Data.Repository.Issues.Nodes = issues
	resp.Data.Repository.PullRequests.Nodes = prs
	b, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	setPages(t, b)
}

func ref(n int, state string) issueRef {
	return refIn("o/r", n, state)
}

func refIn(repo string, n int, state string) issueRef {
	r := issueRef{Number: n, State: state}
	r.Repository.NameWithOwner = repo
	return r
}

func issue(n int, refs ...func(*ghIssue)) ghIssue {
	is := ghIssue{Number: n, Title: "Issue " + strconv.Itoa(n)}
	for _, f := range refs {
		f(&is)
	}
	return is
}

func blockedBy(rs ...issueRef) func(*ghIssue) {
	return func(is *ghIssue) { is.BlockedBy.Nodes = append(is.BlockedBy.Nodes, rs...) }
}

func parentOf(n int) func(*ghIssue) {
	return func(is *ghIssue) { p := ref(n, "OPEN"); is.Parent = &p }
}

func subIssues(rs ...issueRef) func(*ghIssue) {
	return func(is *ghIssue) { is.SubIssues.Nodes = append(is.SubIssues.Nodes, rs...) }
}

func body(s string) func(*ghIssue) {
	return func(is *ghIssue) { is.Body = s }
}

// writeNested writes a file and creates its folders.
func writeNested(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, data)
}

func runStatusOK(t *testing.T, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := run(append([]string{"status"}, args...), &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr.String())
	}
	return stdout.String()
}

// statusLine returns the row for issue n with its spacing collapsed.
func statusLine(t *testing.T, out string, n int) string {
	t.Helper()
	var found []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) > 0 && f[0] == "#"+strconv.Itoa(n) {
			found = append(found, strings.Join(f, " "))
		}
	}
	if len(found) != 1 {
		t.Fatalf("output has %d rows for #%d, want 1:\n%s", len(found), n, out)
	}
	return found[0]
}

func TestStatusStates(t *testing.T) {
	dir := newRepo(t)
	writeNested(t, filepath.Join(dir, "plans", "4.md"), "plan\n")
	fixture, err := os.ReadFile(filepath.Join(testdataDir, "status-states.json"))
	if err != nil {
		t.Fatal(err)
	}
	setPages(t, fixture)
	out := runStatusOK(t)
	assertGolden(t, "status-states", out)
	for _, n := range []int{2, 3, 4, 5} {
		statusLine(t, out, n)
	}
}

func TestStatusClosedBlockerLeavesIssueReady(t *testing.T) {
	newRepo(t)
	setRepo(t, []ghIssue{
		issue(2, blockedBy(ref(1, "CLOSED"))),
		issue(3, blockedBy(ref(2, "OPEN"))),
	}, nil)
	out := runStatusOK(t)
	if got, want := statusLine(t, out, 2), "#2 Issue 2 unplanned"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	if got, want := statusLine(t, out, 3), "#3 Issue 3 blocked by #2"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

func TestStatusParentBlockerBlocksChild(t *testing.T) {
	newRepo(t)
	setRepo(t, []ghIssue{
		issue(1, blockedBy(ref(4, "OPEN")), subIssues(ref(2, "OPEN"))),
		issue(2, parentOf(1)),
		issue(4),
	}, nil)
	out := runStatusOK(t)
	if got, want := statusLine(t, out, 2), "#2 Issue 2 blocked by #4"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	if got, want := statusLine(t, out, 4), "#4 Issue 4 unplanned"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

func TestStatusIgnoresParentsInOtherRepositories(t *testing.T) {
	newRepo(t)
	foreign := refIn("x/y", 1, "OPEN")
	setRepo(t, []ghIssue{
		issue(1, blockedBy(ref(4, "OPEN"))),
		issue(2, func(is *ghIssue) { is.Parent = &foreign }),
		issue(3, subIssues(refIn("x/y", 7, "OPEN"))),
		issue(4),
	}, nil)
	out := runStatusOK(t)
	if got, want := statusLine(t, out, 2), "#2 Issue 2 unplanned"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	if got, want := statusLine(t, out, 3), "#3 Issue 3 unplanned"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

func TestStatusBodyReferenceBlocks(t *testing.T) {
	newRepo(t)
	setRepo(t, []ghIssue{
		issue(2),
		issue(3, body("Builds on [#2](https://github.com/o/r/issues/2).")),
		issue(4, body("depends on #9, which is closed.")),
	}, nil)
	out := runStatusOK(t)
	if got, want := statusLine(t, out, 3), "#3 Issue 3 blocked by #2"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	if got, want := statusLine(t, out, 4), "#4 Issue 4 unplanned"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

func TestStatusCustomPlanFile(t *testing.T) {
	dir := newRepo(t)
	writeFile(t, filepath.Join(dir, configFile), `{"planFile": "docs/plans/{n}.md"}`)
	writeNested(t, filepath.Join(dir, "docs", "plans", "2.md"), "plan\n")
	writeNested(t, filepath.Join(dir, "plans", "3.md"), "plan\n")
	setRepo(t, []ghIssue{issue(2), issue(3)}, nil)
	out := runStatusOK(t)
	if got, want := statusLine(t, out, 2), "#2 Issue 2 planned"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	if got, want := statusLine(t, out, 3), "#3 Issue 3 unplanned"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

func TestStatusWaves(t *testing.T) {
	newRepo(t)
	setRepo(t, []ghIssue{
		// A chain: #1, then #2, then #3.
		issue(1),
		issue(2, blockedBy(ref(1, "OPEN"))),
		issue(3, blockedBy(ref(2, "OPEN"))),
		// #4 starts in the same wave as #2.
		issue(4, blockedBy(ref(1, "OPEN"))),
		// #5 waits only on executing #6.
		issue(5, blockedBy(ref(6, "OPEN"))),
		issue(6),
		// The parent's blocker #1 blocks both sub-issues.
		issue(10, blockedBy(ref(1, "OPEN")), subIssues(ref(11, "OPEN"), ref(12, "OPEN"), ref(13, "CLOSED"))),
		issue(11, parentOf(10)),
		issue(12, parentOf(10), blockedBy(ref(11, "OPEN"))),
		// #14 waits for every sub-issue of #10.
		issue(14, body("Depends on #10.")),
		// A cycle, an issue after it, and a blocker in another repository.
		issue(20, blockedBy(ref(21, "OPEN"))),
		issue(21, blockedBy(ref(20, "OPEN"))),
		issue(22, blockedBy(ref(21, "OPEN"))),
		issue(23, blockedBy(refIn("x/y", 3, "OPEN"))),
	}, []ghPR{{Number: 30, ClosingIssuesReferences: refList{Nodes: []issueRef{ref(6, "OPEN")}}}})
	assertGolden(t, "status-waves", runStatusOK(t))
}

func TestStatusReadsEveryPage(t *testing.T) {
	newRepo(t)
	page := func(n int, next bool) []byte {
		var resp repoResponse
		resp.Data.Repository.NameWithOwner = "o/r"
		resp.Data.Repository.Issues.Nodes = []ghIssue{issue(n)}
		resp.Data.Repository.Issues.PageInfo.HasNextPage = next
		resp.Data.Repository.Issues.PageInfo.EndCursor = "after-" + strconv.Itoa(n)
		b, _ := json.Marshal(resp)
		return b
	}
	setPages(t, page(1, true), page(2, false))
	var cursors []string
	inner := fetchRepo
	fetchRepo = func(cursor string) ([]byte, error) {
		cursors = append(cursors, cursor)
		return inner(cursor)
	}
	out := runStatusOK(t)
	statusLine(t, out, 1)
	statusLine(t, out, 2)
	if got := strings.Join(cursors, ","); got != ",after-1" {
		t.Errorf("cursors = %q, want %q", got, ",after-1")
	}
}

func TestStatusUnexpectedArgument(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"status", "x"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if got, want := stderr.String(), "bot-sessions status: unexpected argument \"x\"\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}
