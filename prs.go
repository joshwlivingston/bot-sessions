package main

import (
	"context"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
)

// defaultFetchNumbers asks GitHub which of the numbers name pull requests, and
// returns each pull request's closing issues in this repository. A number
// that names an issue, or nothing, is left out.
func defaultFetchNumbers(e *env, root, remote string, numbers []int) (map[int][]int, error) {
	host, repo, err := e.ghRepo(e, root, remote)
	if err != nil {
		return nil, err
	}
	return e.gh.PullRequestClosings(context.Background(), host, repo, numbers)
}

// defaultFetchChanged asks GitHub when each issue last changed.
func defaultFetchChanged(e *env, root, remote string, issues []int) (map[int]time.Time, error) {
	host, repo, err := e.ghRepo(e, root, remote)
	if err != nil {
		return nil, err
	}
	return e.gh.Changed(context.Background(), host, repo, issues)
}

// defaultFetchChanges asks GitHub for the changes made to issue n at or
// after since.
func defaultFetchChanges(e *env, root, remote string, n int, since time.Time) ([]gh.Change, error) {
	host, repo, err := e.ghRepo(e, root, remote)
	if err != nil {
		return nil, err
	}
	return e.gh.Changes(context.Background(), host, repo, n, since)
}
