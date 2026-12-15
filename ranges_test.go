package main

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// setRangeIssues makes rangeIssues list the issues among issues from first
// to last, and returns the lookups it received.
func setRangeIssues(t *testing.T, issues ...int) *[][2]int {
	t.Helper()
	old := rangeIssues
	t.Cleanup(func() { rangeIssues = old })
	var lookups [][2]int
	rangeIssues = func(_ *env, first, last int) ([]int, error) {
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
	oldTerm := stdinIsTerminal
	t.Cleanup(func() { stdinIsTerminal = oldTerm })
	stdinIsTerminal = func() bool { return answer != "" }
	e.stdin = strings.NewReader(answer + "\n")
}

func TestExpandRanges(t *testing.T) {
	e := testEnv(t, t.TempDir())
	eleven := []int{20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30}
	words := func(numbers []int) []string {
		var w []string
		for _, n := range numbers {
			w = append(w, strconv.Itoa(n))
		}
		return w
	}
	for _, tc := range []struct {
		name        string
		args        []string
		issues      []int
		answer      string
		want        []string
		code        int
		ok          bool
		stdout      string
		stderr      string
		wantLookups [][2]int
	}{
		{name: "mixed and repeated", args: []string{"380", "12:16", "13"}, issues: []int{12, 13, 14, 16, 380},
			want: []string{"380", "12", "13", "14", "16"}, ok: true, wantLookups: [][2]int{{12, 16}}},
		{name: "two ranges", args: []string{"12:13", "15:16"}, issues: []int{12, 13, 14, 15, 16},
			want: []string{"12", "13", "15", "16"}, ok: true, wantLookups: [][2]int{{12, 16}}},
		{name: "huge range", args: []string{"1:9223372036854775807"}, issues: []int{3, 5},
			want: []string{"3", "5"}, ok: true, wantLookups: [][2]int{{1, 9223372036854775807}}},
		{name: "plain numbers", args: []string{"3", "draft-1", "3"}, issues: []int{3},
			want: []string{"3", "draft-1", "3"}, ok: true},
		{name: "no issue", args: []string{"20:30"}, issues: []int{5},
			code: 1, stderr: "bot-sessions start: \"20:30\" names no issue\n", wantLookups: [][2]int{{20, 30}}},
		{name: "large range without a terminal", args: []string{"20:30"}, issues: eleven,
			want: words(eleven), ok: true, stderr: "bot-sessions start: 20:30 names 11 issues, #20 to #30\n", wantLookups: [][2]int{{20, 30}}},
		{name: "large range declined", args: []string{"20:30"}, issues: eleven, answer: "n",
			stdout: "Continue? [y/N] ran no command\n", stderr: "bot-sessions start: 20:30 names 11 issues, #20 to #30\n", wantLookups: [][2]int{{20, 30}}},
		{name: "large range accepted", args: []string{"20:30"}, issues: eleven, answer: "y",
			want: words(eleven), ok: true, stdout: "Continue? [y/N] ", stderr: "bot-sessions start: 20:30 names 11 issues, #20 to #30\n", wantLookups: [][2]int{{20, 30}}},
		{name: "ten issues", args: []string{"20:29"}, issues: eleven, answer: "n",
			want: words(eleven[:10]), ok: true, wantLookups: [][2]int{{20, 29}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookups := setRangeIssues(t, tc.issues...)
			setRangeAnswer(t, e, tc.answer)
			var stdout, stderr bytes.Buffer
			got, code, ok := e.expandRanges("start", startUsage, "issue", tc.args, rangeIssues, &stdout, &stderr)
			if !slices.Equal(got, tc.want) || code != tc.code || ok != tc.ok {
				t.Errorf("e.expandRanges(%q) = %q, %d, %v; want %q, %d, %v", tc.args, got, code, ok, tc.want, tc.code, tc.ok)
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
