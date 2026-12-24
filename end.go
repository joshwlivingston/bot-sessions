package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

func newEndCmd(e *env) *cobra.Command {
	var all bool
	var kinds kindFlags
	const summary = "close each issue's sessions and remove their worktrees"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(endSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + endHelp + " " + endInsideHelp,
		Annotations: withHandOff(toolsAnnotation("git")),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runEnd(all, kinds, args, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "close every session whose work is over, as the help describes")
	addKindFlags(cmd.Flags(), &kinds)
	return cmd
}

const endSynopsis = "bot-sessions end (--all | N...)"

// endInsideHelp explains end inside a session.
const endInsideHelp = "Inside a session that it names and whose step is done, end waits for a turn that ends ready, ends the session, and then runs in the session's tab. A plan, build or review session whose issue is closed counts as done. Inside a named session whose step isn't done, end refuses. Inside a session that it leaves out, end closes the named sessions at once."

const endUsage = "usage: " + endSynopsis

const endHelp = selectionHelp + " " + prClosesHelp + " N also names the session that works in issue N's worktree. N may also be a draft session's label, such as draft-1. --all names each recorded session whose issue is closed, each session of an open issue that has a session started later in another worktree, each draft session whose filed issues all have a recorded session or are closed, and each ready draft session that filed no issue."

// runEnd closes sessions on request. Claude Code records nothing when a
// session is archived, so after an archive you run end.
func (e *env) runEnd(all bool, kinds kindFlags, args []string, stdout, stderr io.Writer) int {
	sel, code, ok := e.selectIssues(actionSelector("end", kinds), all, args, stdout, stderr)
	if !ok {
		return code
	}
	var targets []endTarget
	if sel.picked != nil {
		for _, c := range sel.picked {
			targets = append(targets, endTarget{issue: c.issue, worktree: c.worktree, label: c.label})
		}
	} else {
		targets = issueTargets(sel.issues)
		for _, l := range sel.labels {
			targets = append(targets, endTarget{label: l})
		}
	}
	if err := e.end(targets, stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions end: %v\n", err)
		return 1
	}
	if sel.lookupErr != nil {
		fmt.Fprintf(stderr, "bot-sessions end: %v\n", sel.lookupErr)
		return 1
	}
	return 0
}

// endTarget names the sessions that end closes: every session of an issue,
// the one session of an issue in a worktree, or a draft session by its
// label.
type endTarget struct {
	issue           int
	worktree, label string
}

// issueTargets names every session of each issue.
func issueTargets(issues []int) []endTarget {
	targets := make([]endTarget, len(issues))
	for i, n := range issues {
		targets[i] = endTarget{issue: n}
	}
	return targets
}

// matches reports whether t names the session that r records. An issue
// number also names the session in the issue's worktree under root, which
// can review another issue that the worktree's branch closes.
func (e *env) matches(root string, t endTarget, r session.Session) bool {
	switch {
	case t.label != "":
		return !r.HasIssue() && r.Label() == t.label
	case t.worktree != "":
		return r.Issue == t.issue && e.samePath(r.Worktree, t.worktree)
	}
	return r.Issue == t.issue || e.samePath(r.Worktree, session.IssueDir(root, t.issue))
}

// name is the target as #N or a draft label.
func (t endTarget) name() string {
	if t.label != "" {
		return t.label
	}
	return fmt.Sprintf("#%d", t.issue)
}

// endCandidates lists the sessions whose work is over: each session of a
// closed issue, each session of an open issue that has a session started
// later in another worktree, each draft session whose filed issues all have
// a recorded session or are closed, and each ready draft session that filed
// no issue.
func (e *env) endCandidates() ([]candidate, error) {
	records, err := e.loadSessions()
	if err != nil {
		return nil, err
	}
	root, remote, err := e.endRemote()
	if err != nil {
		return nil, err
	}
	var numbers []int
	for _, r := range records {
		numbers = append(numbers, r.Issue)
		if st := r.Step(); st != nil {
			numbers = append(numbers, st.Issues()...)
		}
	}
	// A draft session's record has issue 0.
	numbers = slices.DeleteFunc(numbers, func(n int) bool { return n < 1 })
	slices.Sort(numbers)
	numbers = slices.Compact(numbers)
	states := map[int]string{}
	if len(numbers) > 0 {
		if states, err = e.fetchIssueStates(e, root, remote, numbers); err != nil {
			return nil, err
		}
	}
	ends := endChecks{states: states, records: records}
	var cands []candidate
	add := func(c candidate) {
		if !slices.Contains(cands, c) {
			cands = append(cands, c)
		}
	}
	for _, r := range records {
		if !r.Known() {
			continue
		}
		newer := func(o session.Session) bool {
			return o.Known() && o.HasIssue() && o.Issue == r.Issue && !e.samePath(o.Worktree, r.Worktree) && o.Started.After(r.Started)
		}
		reason, over := r.Step().Over(ends)
		switch {
		case over && !r.HasIssue():
			add(candidate{label: r.Label(), text: reason})
		case over:
			add(candidate{issue: r.Issue, text: reason})
		case slices.ContainsFunc(records, newer):
			add(candidate{issue: r.Issue, worktree: r.Worktree, text: fmt.Sprintf("%s session in %s; a later session runs in another worktree", r.Mode, r.Worktree)})
		}
	}
	return cands, nil
}

// endChecks answers a step's questions about issues from their fetched
// states and the recorded sessions.
type endChecks struct {
	states  map[int]string
	records []session.Session
}

func (c endChecks) Closed(n int) bool { return c.states[n] == "CLOSED" }

func (c endChecks) HasSession(n int) bool {
	return slices.ContainsFunc(c.records, func(r session.Session) bool { return r.Known() && r.HasIssue() && r.Issue == n })
}

// endRemote is the main worktree and its upstream remote, which the pull
// request lookup reads.
func (e *env) endRemote() (root, remote string, err error) {
	root, err = e.mainWorktree(e.dir)
	if err != nil {
		return "", "", err
	}
	return root, e.upstreamRemote(root), nil
}

// end closes the sessions that the targets name.
func (e *env) end(targets []endTarget, stdout io.Writer) error {
	worktrees, err := e.git.WorktreePaths(e.dir)
	if err != nil {
		return err
	}
	root := filepath.FromSlash(worktrees[0])
	for _, t := range targets {
		if t.label != "" {
			continue
		}
		if err := e.adoptSessions(root, t.issue, stdout); err != nil {
			return err
		}
	}
	named := func(r session.Session) bool {
		return slices.ContainsFunc(targets, func(t endTarget) bool { return e.matches(root, t, r) })
	}
	records, err := e.loadSessions()
	if err != nil {
		return err
	}
	// Closing the session that end runs in would end end too.
	if wt := os.Getenv(worktreeEnv); wt != "" {
		if i := slices.IndexFunc(records, func(r session.Session) bool { return named(r) && e.samePath(r.Worktree, wt) }); i >= 0 {
			// Inside a ready session that the command names, the whole
			// command runs once, from that session's tab after its turn
			// ends.
			if ok, err := e.handOff(stdout); ok || err != nil {
				return err
			}
			r := records[i]
			if next := r.Next(); len(next) > 0 {
				return fmt.Errorf("the %s session for %s runs this command and already hands off to %s, so it stays open", r.Mode, r.Label(), quoteWords(append([]string{"bot-sessions"}, next...)))
			}
			return fmt.Errorf("the %s session for %s runs this command and its step isn't done, so it stays open", r.Mode, r.Label())
		}
	}
	confirm := newConfirm(e.stdin, stdout)
	var errs []error
	closing := make([]bool, len(records))
	var ended map[int]string
	for _, t := range targets {
		found := false
		for i, r := range records {
			if !e.matches(root, t, r) {
				continue
			}
			found = true
			// Two targets can name one session.
			if closing[i] {
				continue
			}
			closing[i] = true
			fmt.Fprintf(stdout, "closing the %s session for %s\n", r.Mode, r.Label())
			if _, err := e.closeSession(root, r, true, true, confirm, stdout); err != nil {
				errs = append(errs, err)
			}
		}
		if found {
			continue
		}
		if ended == nil && t.label == "" {
			ended = e.endedWorktrees(root, records)
		}
		if wt, ok := ended[t.issue]; ok && t.label == "" {
			fmt.Fprintf(stdout, "removing the worktree of #%d's ended session\n", t.issue)
			if err := e.removeEnded(root, wt, confirm, stdout); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		fmt.Fprintf(stdout, "%s has no recorded session\n", t.name())
	}
	return errors.Join(errs...)
}
