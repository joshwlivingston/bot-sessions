package main

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"

	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

func newPruneCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:         "prune",
		Short:       "close each closed issue's sessions, remove their worktrees, and drop git's entries for deleted worktrees",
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

// A session can stop while GitHub is answering. Use one selection for
// the approval comparison and the worktrees we actually close. ended lists
// the worktrees of ended sessions, in issue order.
func (e *env) pruneCandidates(root string, records []session.Session, states map[int]string) (selected []session.Session, ended, labels []string) {
	for _, r := range records {
		if !r.InPlace() && states[r.Issue] == "CLOSED" || !e.sessionRunning(r) {
			selected = append(selected, r)
			labels = append(labels, r.Label()+" in "+r.Worktree)
		}
	}
	worktrees := e.endedWorktrees(root, records)
	for _, n := range slices.Sorted(maps.Keys(worktrees)) {
		ended = append(ended, worktrees[n])
		labels = append(labels, fmt.Sprintf("#%d's ended session in %s", n, worktrees[n]))
	}
	return selected, ended, labels
}

// pruneLabels adds a label for each git entry of a deleted worktree to the
// sessions' labels, so the approval names everything that prune removes.
func pruneLabels(sessionLabels, entries []string) []string {
	labels := slices.Clone(sessionLabels)
	for _, p := range entries {
		labels = append(labels, "git's entry for "+filepath.FromSlash(p))
	}
	return labels
}

// prune closes each recorded session whose issue is closed or whose wrapper
// has ended, removes the worktree of each ended session, then drops git's
// entries for worktrees whose folders are gone.
func (e *env) prune(stdout io.Writer) error {
	worktrees, err := e.git.WorktreePaths(e.dir)
	if err != nil {
		return err
	}
	root := filepath.FromSlash(worktrees[0])
	records, err := e.loadSessions()
	if err != nil {
		return err
	}
	states, err := e.issueStates(root, records)
	if err != nil {
		return err
	}
	entries, err := e.git.PrunableWorktrees(root)
	if err != nil {
		return err
	}
	selected, ended, sessionLabels := e.pruneCandidates(root, records, states)
	labels := pruneLabels(sessionLabels, entries)
	if e.approved != nil && !slices.Equal(labels, e.approved.Targets.Labels) {
		return broker.ErrChanged
	}
	confirm := newConfirm(e.stdin, stdout)
	var errs []error
	for _, r := range selected {
		// bot-sessions didn't create the folder of a session without a
		// mode, or of a setup session, so prune keeps it.
		if r.InPlace() {
			fmt.Fprintf(stdout, "dropping the record of the session in %s: its process ended\n", r.Worktree)
			if err := e.dropRecord(r.Worktree); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		reason := "its process ended"
		if states[r.Issue] == "CLOSED" {
			reason = "the issue is closed"
		}
		fmt.Fprintf(stdout, "closing the %s session for %s: %s\n", r.Mode, r.Label(), reason)
		if _, err := e.closeSession(root, r, true, false, confirm, stdout); err != nil {
			errs = append(errs, err)
		}
	}
	for _, wt := range ended {
		fmt.Fprintf(stdout, "removing the worktree of the ended session in %s\n", wt)
		if err := e.removeEnded(root, wt, confirm, stdout); err != nil {
			errs = append(errs, err)
		}
	}
	if len(entries) > 0 {
		// Closing a session can remove an entry that was listed.
		if still, err := e.git.PrunableWorktrees(root); err != nil {
			errs = append(errs, err)
		} else {
			entries = still
		}
		for _, p := range entries {
			fmt.Fprintf(stdout, "removing git's entry for %s: its folder is gone\n", filepath.FromSlash(p))
		}
		if err := e.git.PruneWorktrees(root); err != nil {
			errs = append(errs, err)
		}
	}
	if len(selected) == 0 && len(ended) == 0 && len(entries) == 0 {
		fmt.Fprintln(stdout, "nothing to prune")
	}
	return errors.Join(errs...)
}

// issueStates returns OPEN or CLOSED for each recorded issue that GitHub
// knows, from one query.
func (e *env) issueStates(root string, records []session.Session) (map[int]string, error) {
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
	return e.fetchIssueStates(e, root, e.upstreamRemote(root), numbers)
}

// defaultFetchIssueStates reads the issues' states from the local copy.
func defaultFetchIssueStates(e *env, root, remote string, numbers []int) (map[int]string, error) {
	return withNumbers(e, root, remote, numbers, func(db *ghcopy.DB, r ghcopy.Repo) (map[int]string, error) {
		return db.IssueStates(r, numbers)
	})
}
