package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
)

// fetchNumbers asks GitHub which of the numbers name pull requests, and
// returns each pull request's closing issues in this repository. A number
// that names an issue, or nothing, is left out. Tests replace it.
var fetchNumbers = func(e *env, root, remote string, numbers []int) (map[int][]int, error) {
	host, repo, err := ghRepo(e, root, remote)
	if err != nil {
		return nil, err
	}
	return gh.PullRequestClosings(context.Background(), host, repo, numbers)
}

// fetchChanged asks GitHub when each issue last changed. Tests replace it.
var fetchChanged = func(e *env, root, remote string, issues []int) (map[int]time.Time, error) {
	host, repo, err := ghRepo(e, root, remote)
	if err != nil {
		return nil, err
	}
	return gh.Changed(context.Background(), host, repo, issues)
}

// expandPRs replaces each pull request number in args with the issues it
// closes, and keeps each issue once, in order. Only the numbers in lookup go
// to GitHub. The others are issues.
func (e *env) expandPRs(root, remote string, args, lookup []int, stdout io.Writer) ([]int, error) {
	prs := map[int][]int{}
	if len(lookup) > 0 {
		var err error
		if prs, err = fetchNumbers(e, root, remote, lookup); err != nil {
			return nil, err
		}
	}
	var issues []int
	seen := map[int]bool{}
	add := func(n int) {
		if !seen[n] {
			seen[n] = true
			issues = append(issues, n)
		}
	}
	for _, n := range args {
		closes, ok := prs[n]
		if !ok {
			add(n)
			continue
		}
		if len(closes) == 0 {
			fmt.Fprintf(stdout, "PR #%d closes no issue in this repository\n", n)
			continue
		}
		names := make([]string, len(closes))
		for i, c := range closes {
			names[i] = fmt.Sprintf("#%d", c)
			add(c)
		}
		fmt.Fprintf(stdout, "PR #%d closes %s\n", n, strings.Join(names, ", "))
	}
	return issues, nil
}
