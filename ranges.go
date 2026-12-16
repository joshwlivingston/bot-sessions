package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
)

// largeRange is the most issues a range names before the command asks.
const largeRange = 10

// rangeIssues lists, sorted, the issues in this repository numbered from
// first to last. Issues and pull requests share one number sequence, so a
// range can't name its integers. Tests replace it.
var rangeIssues = func(e *env, first, last int) ([]int, error) {
	root, err := e.startRoot()
	if err != nil {
		return nil, err
	}
	host, repo, err := ghRepo(e, root, e.upstreamRemote(root))
	if err != nil {
		return nil, err
	}
	return gh.IssueNumbers(context.Background(), host, repo, first, last)
}

// stdinIsTerminal reports whether a person can answer a question on stdin.
// Tests replace it.
var stdinIsTerminal = stdinTerminal

// expandRanges replaces each range FIRST:LAST in args with the numbers that
// lookup lists from FIRST to LAST, and drops each repeated word. what names
// the things that lookup lists, such as "issue". lookup runs
// once, from the smallest FIRST to the largest LAST. When ok is false, the
// command returns code: 2 after a usage error, 1 after another error, and 0
// when the person declined a large range.
func (e *env) expandRanges(name, usage, what string, args []string, lookup func(e *env, first, last int) ([]int, error), stdout, stderr io.Writer) (words []string, code int, ok bool) {
	ranges := map[int]issuerange.Range{}
	var span issuerange.Range
	for i, a := range args {
		r, isRange, err := issuerange.Parse(a)
		if err != nil {
			fmt.Fprintf(stderr, "bot-sessions %s: %v\n%s\n", name, err, usage)
			return nil, 2, false
		}
		if !isRange {
			continue
		}
		if len(ranges) == 0 || r.First < span.First {
			span.First = r.First
		}
		span.Last = max(span.Last, r.Last)
		ranges[i] = r
	}
	if len(ranges) == 0 {
		return args, 0, true
	}
	numbers, err := lookup(e, span.First, span.Last)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions %s: %v\n", name, err)
		return nil, 1, false
	}
	add := func(word string) {
		if !slices.Contains(words, word) {
			words = append(words, word)
		}
	}
	for i, a := range args {
		r, isRange := ranges[i]
		if !isRange {
			add(a)
			continue
		}
		var inside []int
		for _, n := range numbers {
			if r.Contains(n) {
				inside = append(inside, n)
			}
		}
		if len(inside) == 0 {
			fmt.Fprintf(stderr, "bot-sessions %s: %q names no %s\n", name, a, what)
			return nil, 1, false
		}
		if len(inside) > largeRange {
			fmt.Fprintf(stderr, "bot-sessions %s: %s names %d issues, #%d to #%d\n", name, a, len(inside), inside[0], inside[len(inside)-1])
			if stdinIsTerminal() && !newConfirm(e.stdin, stdout)("Continue?") {
				fmt.Fprintln(stdout, "ran no command")
				return nil, 0, false
			}
		}
		for _, n := range inside {
			add(strconv.Itoa(n))
		}
	}
	return words, 0, true
}

// recordedRangeIssues lists the issue numbers of the recorded sessions from first
// to last. wait acts on recorded sessions only.
func (e *env) recordedRangeIssues(first, last int) ([]int, error) {
	records, err := e.loadSessions()
	if err != nil {
		return nil, err
	}
	var numbers []int
	for _, r := range records {
		if r.known() && r.Mode != "draft" && first <= r.Issue && r.Issue <= last && !slices.Contains(numbers, r.Issue) {
			numbers = append(numbers, r.Issue)
		}
	}
	slices.Sort(numbers)
	return numbers, nil
}
