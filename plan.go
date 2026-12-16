package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func newPlanCmd(e *env) *cobra.Command {
	var all bool
	var kinds kindFlags
	const summary = "open a plan session for each issue, or for the issues a pull request closes"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(planSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + planHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev", "claude", "wt", "tmux"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runPlan(all, kinds, args, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "plan every issue that is ready now, lacks a recorded session, and is unplanned or has a stale plan")
	addKindFlags(cmd.Flags(), &kinds)
	addClaudeArgsFlag(cmd, e)
	return cmd
}

const planSynopsis = "bot-sessions plan (--all | N...)"

const planUsage = "usage: " + planSynopsis

const planHelp = selectionHelp + " " + prClosesHelp + " --all names each issue under Ready now in bot-sessions status that lacks a recorded session and is unplanned or has a stale plan."

func (e *env) runPlan(all bool, kinds kindFlags, args []string, stdout, stderr io.Writer) int {
	s := selector{name: "plan", usage: planUsage, kinds: kinds, candidates: (*env).planCandidates}
	sel, code, ok := e.selectIssues(s, all, args, stdout, stderr)
	if !ok {
		return code
	}
	if err := e.planSessions(sel.issues, true, stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions plan: %v\n", err)
		return 1
	}
	return 0
}

// planCandidates lists each issue under Ready now in bot-sessions status
// that lacks a recorded session and is unplanned or has a stale plan.
func (e *env) planCandidates() ([]candidate, error) {
	records, err := e.loadSessions()
	if err != nil {
		return nil, err
	}
	items, err := e.status(context.Background())
	if err != nil {
		return nil, err
	}
	var cands []candidate
	for _, it := range items {
		recorded := slices.ContainsFunc(records, func(r session.Session) bool { return r.Issue == it.Number })
		if !it.parent && !recorded && (it.state == stateUnplanned || it.state == stateStale) {
			cands = append(cands, candidate{issue: it.Number, text: it.Title})
		}
	}
	slices.SortFunc(cands, func(a, b candidate) int { return a.issue - b.issue })
	return cands, nil
}

// planSessions opens a plan session for each issue. With ask false, it
// skips the opt-in question. Inside a ready session, it records the
// command for the session's tab instead.
func (e *env) planSessions(issues []int, ask bool, stdout io.Writer) error {
	if len(issues) == 0 {
		return nil
	}
	root, err := e.startRoot()
	if err != nil {
		return err
	}
	records, err := e.loadSessions()
	if err != nil {
		return err
	}
	sessions := make([]opening, len(issues))
	for i, n := range issues {
		sessions[i] = opening{Session: session.New(root, n, "plan")}
		if err := e.checkWorktreePath(sessions[i], records); err != nil {
			return err
		}
	}
	// Inside a ready session, the session's tab runs the command after the
	// session's turn ends.
	if ok, err := e.handOff(stdout); ok || err != nil {
		return err
	}
	return e.openNew(root, sessions, ask, nil, stdout)
}
