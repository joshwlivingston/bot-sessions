package main

import (
	"fmt"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
)

// defaultFetchCommitRuns lists the workflow runs that a push of commit sha
// started in remote's repository.
func defaultFetchCommitRuns(e *env, root, remote, sha string) ([]gh.Run, error) {
	_, repo, err := e.ghRepo(e, root, remote)
	if err != nil {
		return nil, err
	}
	return e.gh.CommitRuns(root, repo, sha)
}

// ciCheck fails unless a workflow run that a push of commit sha started
// succeeded, and every other such run succeeded, was skipped or was neutral.
// It reads no workflow name, so it works in any repository.
func (e *env) ciCheck(root, remote, sha string) error {
	runs, err := e.fetchCommitRuns(e, root, remote, sha)
	if err != nil {
		return fmt.Errorf("listing the CI runs of commit %s: %w", shortSHA(sha), err)
	}
	return ciRefusal(sha, runs)
}

// ciRefusal is the error for commit sha's runs, or nil when they passed.
func ciRefusal(sha string, runs []gh.Run) error {
	if len(runs) == 0 {
		return fmt.Errorf("commit %s lacks CI runs from a push; a release waits until one passes", shortSHA(sha))
	}
	var lines []string
	passed := false
	for _, r := range runs {
		state := r.Status
		if r.Status == "completed" {
			switch r.Conclusion {
			case "success":
				passed = true
				continue
			case "skipped", "neutral":
				continue
			}
			state = r.Conclusion
		}
		lines = append(lines, fmt.Sprintf("  %s run %d is %s: %s", r.Workflow, r.ID, state, r.URL))
	}
	if len(lines) == 0 && !passed {
		return fmt.Errorf("commit %s lacks a CI run that succeeded; each of its runs was skipped or neutral", shortSHA(sha))
	}
	if len(lines) == 0 {
		return nil
	}
	return fmt.Errorf("commit %s has CI runs that failed or are still running:\n%s", shortSHA(sha), strings.Join(lines, "\n"))
}

// shortSHA is sha's first seven characters.
func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
