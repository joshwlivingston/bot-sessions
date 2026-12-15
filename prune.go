package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/spf13/cobra"
)

func newPruneCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:         "prune",
		Short:       "close each closed issue's sessions and remove their worktrees",
		Annotations: toolsAnnotation("git", "gh"),
		RunE:        runE(e.runPrune),
	}
}

func (e *env) runPrune(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions prune: unexpected argument %q\n", args[0])
		return 2
	}
	if !e.preflight("prune", stderr) {
		return 1
	}
	if err := e.prune(stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions prune: %v\n", err)
		return 1
	}
	return 0
}

// prune closes each recorded session whose issue is closed or whose wrapper
// has ended.
func (e *env) prune(stdout io.Writer) error {
	worktrees, err := git.WorktreePaths(e.dir)
	if err != nil {
		return err
	}
	root := filepath.FromSlash(worktrees[0])
	records, err := e.loadSessions()
	if err != nil {
		return err
	}
	states, err := issueStates(root, records)
	if err != nil {
		return err
	}
	confirm := newConfirm(e.stdin, stdout)
	pruned := false
	var errs []error
	for _, r := range records {
		reason := ""
		switch {
		case states[r.Issue] == "CLOSED":
			reason = "the issue is closed"
		case !sessionRunning(r):
			reason = "its process ended"
		default:
			continue
		}
		pruned = true
		fmt.Fprintf(stdout, "closing the %s session for %s: %s\n", r.Mode, r.label(), reason)
		if _, err := e.closeSession(root, r, true, false, confirm, stdout); err != nil {
			errs = append(errs, err)
		}
	}
	if !pruned {
		fmt.Fprintln(stdout, "nothing to prune")
	}
	return errors.Join(errs...)
}

// issueStates returns OPEN or CLOSED for each recorded issue that GitHub
// knows, from one query.
func issueStates(root string, records []sessionRecord) (map[int]string, error) {
	var numbers []int
	seen := map[int]bool{}
	for _, r := range records {
		// A draft session's record has issue 0.
		if r.Issue >= 1 && !seen[r.Issue] {
			seen[r.Issue] = true
			numbers = append(numbers, r.Issue)
		}
	}
	if len(numbers) == 0 {
		return map[int]string{}, nil
	}
	return fetchIssueStates(root, upstreamRemote(root), numbers)
}

// fetchIssueStates asks GitHub for the issues' states. Tests replace it.
var fetchIssueStates = func(root, remote string, numbers []int) (map[int]string, error) {
	host, repo, err := ghRepo(root, remote)
	if err != nil {
		return nil, err
	}
	return gh.IssueStates(context.Background(), host, repo, numbers)
}
