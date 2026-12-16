package main

import (
	"bytes"
	"errors"
	"slices"
	"testing"
)

func setPRs(t *testing.T, prs map[int][]int, err error) *[][]int {
	t.Helper()
	var calls [][]int
	old := fetchNumbers
	t.Cleanup(func() { fetchNumbers = old })
	fetchNumbers = func(_ *env, _, _ string, numbers []int) (map[int][]int, error) {
		calls = append(calls, numbers)
		return prs, err
	}
	return &calls
}

func TestExpandPRs(t *testing.T) {
	e := testEnv(t, t.TempDir())
	calls := setPRs(t, map[int][]int{20: {14, 15}, 21: {}, 22: {12, 15}}, nil)
	var stdout bytes.Buffer
	got, err := e.expandPRs("", "origin", []int{12, 20, 21, 22, 16}, []int{20, 21, 22, 16}, &stdout)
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
	e := testEnv(t, t.TempDir())
	calls := setPRs(t, nil, nil)
	got, err := e.expandPRs("", "origin", []int{12, 14}, nil, &bytes.Buffer{})
	if want := []int{12, 14}; err != nil || !slices.Equal(got, want) {
		t.Errorf("issues = %v, %v, want %v", got, err, want)
	}
	if len(*calls) != 0 {
		t.Errorf("lookups = %v, want none", *calls)
	}
}

func TestExpandPRsLookupFails(t *testing.T) {
	e := testEnv(t, t.TempDir())
	setPRs(t, nil, errors.New("gh api graphql: exit status 1: Bad credentials"))
	var stdout bytes.Buffer
	got, err := e.expandPRs("", "origin", []int{20}, []int{20}, &stdout)
	if err == nil || err.Error() != "gh api graphql: exit status 1: Bad credentials" || got != nil || stdout.Len() != 0 {
		t.Errorf("expandPRs = %v, %v, stdout %q, want the gh error", got, err, stdout.String())
	}
}
