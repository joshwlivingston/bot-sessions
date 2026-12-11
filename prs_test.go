package main

import (
	"bytes"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"
)

func setPRs(t *testing.T, prs map[int][]int, err error) *[][]int {
	t.Helper()
	var calls [][]int
	old := fetchNumbers
	t.Cleanup(func() { fetchNumbers = old })
	fetchNumbers = func(_, _ string, numbers []int) (map[int][]int, error) {
		calls = append(calls, numbers)
		return prs, err
	}
	return &calls
}

func TestParseChanged(t *testing.T) {
	out := `{"data":{"repository":{` +
		`"n12":{"updatedAt":"2026-01-01T00:00:00Z","lastEditedAt":null,"timelineItems":{"updatedAt":"2026-01-03T00:00:00Z"}},` +
		`"n14":{"updatedAt":"2026-01-02T00:00:00Z","lastEditedAt":null,"timelineItems":{"updatedAt":null}}}}}`
	got, err := parseChanged([]byte(out), []int{12, 14})
	want := map[int]time.Time{
		12: time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC),
		14: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
	}
	if err != nil || !maps.EqualFunc(got, want, time.Time.Equal) {
		t.Errorf("parseChanged = %v, %v, want %v", got, err, want)
	}
	if got, err := parseChanged([]byte(out), []int{12, 99}); err == nil || err.Error() != "the gh api graphql output lacks #99" {
		t.Errorf("parseChanged = %v, %v, want the missing issue error", got, err)
	}
}

func TestParseNumbers(t *testing.T) {
	// gh prints this, and exits with status 1, when one number names nothing.
	out := `{"data":{"repository":{"nameWithOwner":"o/app",` +
		`"n20":{"__typename":"PullRequest","closingIssuesReferences":{"nodes":[{"number":14,"repository":{"nameWithOwner":"o/app"}},{"number":3,"repository":{"nameWithOwner":"o/other"}},{"number":15,"repository":{"nameWithOwner":"O/App"}}]}},` +
		`"n21":{"__typename":"PullRequest","closingIssuesReferences":{"nodes":[]}},` +
		`"n12":{"__typename":"Issue"},"n99999":null}},` +
		`"errors":[{"type":"NOT_FOUND","path":["repository","n99999"],"message":"Could not resolve to an issue or pull request with the number of 99999."}]}`
	got, err := parseNumbers([]byte(out), []int{20, 21, 12, 99999})
	want := map[int][]int{20: {14, 15}, 21: {}}
	if err != nil || !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("parseNumbers = %v, %v, want %v", got, err, want)
	}
	noRepo := `{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","path":["repository"],"message":"Could not resolve to a Repository"}]}`
	if got, err := parseNumbers([]byte(noRepo), []int{20}); err == nil || err.Error() != "the gh api graphql output names no repository" {
		t.Errorf("parseNumbers = %v, %v, want the missing repository error", got, err)
	}
	forbidden := `{"data":{"repository":{"nameWithOwner":"o/app","n20":null}},"errors":[{"type":"FORBIDDEN","path":["repository","n20"],"message":"Resource not accessible by integration"}]}`
	if got, err := parseNumbers([]byte(forbidden), []int{20}); err == nil || err.Error() != "gh api graphql: Resource not accessible by integration" {
		t.Errorf("parseNumbers = %v, %v, want the FORBIDDEN error", got, err)
	}
}

func TestExpandPRs(t *testing.T) {
	calls := setPRs(t, map[int][]int{20: {14, 15}, 21: {}, 22: {12, 15}}, nil)
	var stdout bytes.Buffer
	got, err := expandPRs("", "origin", []int{12, 20, 21, 22, 16}, []int{20, 21, 22, 16}, &stdout)
	if want := []int{12, 14, 15, 16}; err != nil || !slices.Equal(got, want) {
		t.Errorf("issues = %v, %v, want %v", got, err, want)
	}
	if want := "PR #20 closes #14, #15\nPR #21 closes no issue in this repository\nPR #22 closes #12, #15\n"; stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
	if want := [][]int{{20, 21, 22, 16}}; !slices.EqualFunc(*calls, want, slices.Equal) {
		t.Errorf("lookups = %v, want %v", *calls, want)
	}
}

func TestExpandPRsWithoutLookup(t *testing.T) {
	calls := setPRs(t, nil, nil)
	got, err := expandPRs("", "origin", []int{12, 14}, nil, &bytes.Buffer{})
	if want := []int{12, 14}; err != nil || !slices.Equal(got, want) {
		t.Errorf("issues = %v, %v, want %v", got, err, want)
	}
	if len(*calls) != 0 {
		t.Errorf("lookups = %v, want none", *calls)
	}
}

func TestExpandPRsLookupFails(t *testing.T) {
	setPRs(t, nil, errors.New("gh api graphql: exit status 1: Bad credentials"))
	var stdout bytes.Buffer
	got, err := expandPRs("", "origin", []int{20}, []int{20}, &stdout)
	if err == nil || err.Error() != "gh api graphql: exit status 1: Bad credentials" || got != nil || stdout.Len() != 0 {
		t.Errorf("expandPRs = %v, %v, stdout %q, want the gh error", got, err, stdout.String())
	}
}
