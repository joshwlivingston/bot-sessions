package main

import (
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
)

// defaultFetchNumbers reads from the local copy which of the numbers name
// pull requests, and returns each pull request's closing issues in this
// repository. A number that names an issue, or nothing, is left out.
func defaultFetchNumbers(e *env, root, remote string, numbers []int) (map[int][]int, error) {
	return withNumbers(e, root, remote, numbers, func(db *ghcopy.DB, r ghcopy.Repo) (map[int][]int, error) {
		return db.PullRequestClosings(r, numbers)
	})
}

// defaultFetchChanged reads from the local copy when each issue last
// changed.
func defaultFetchChanged(e *env, root, remote string, issues []int) (map[int]time.Time, error) {
	return withNumbers(e, root, remote, issues, func(db *ghcopy.DB, r ghcopy.Repo) (map[int]time.Time, error) {
		return db.Changed(r, issues)
	})
}

// defaultFetchChanges reads from the local copy the changes made to issue n
// at or after since.
func defaultFetchChanges(e *env, root, remote string, n int, since time.Time) ([]gh.Change, error) {
	return withNumbers(e, root, remote, []int{n}, func(db *ghcopy.DB, r ghcopy.Repo) ([]gh.Change, error) {
		return db.Changes(r, n, since)
	})
}
