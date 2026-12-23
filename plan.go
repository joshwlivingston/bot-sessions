package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

func newPlanCmd(e *env) *cobra.Command {
	var all bool
	var kinds kindFlags
	const summary = "open a plan session for each issue, or for the issues a pull request closes"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(planSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + planHelp + "\n\n" + autoHelp,
		Annotations: withHandOff(toolsAnnotation("git", "gh", "roborev", "wt", "tmux")),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runPlan(all, kinds, args, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "plan every issue that is ready now, lacks a recorded session, and is unplanned or has a stale plan")
	addKindFlags(cmd.Flags(), &kinds)
	addAgentFlags(cmd, e)
	addAutoFlag(cmd, e, issueAutoHelp)
	return cmd
}

const planSynopsis = "bot-sessions plan (--all | N...)"

const planUsage = "usage: " + planSynopsis

const planHelp = selectionHelp + " " + prClosesHelp + " --all names each issue under Ready to plan in bot-sessions status that lacks a recorded session. Ready to plan holds only issues with the " + gh.ReadyLabel + " label. An open issue without it stops the command before it opens any session."

func (e *env) runPlan(all bool, kinds kindFlags, args []string, stdout, stderr io.Writer) int {
	sel, code, ok := e.selectIssues(actionSelector("plan", kinds), all, args, stdout, stderr)
	if !ok {
		return code
	}
	if len(sel.picked) == 0 && !e.checkLabeled(sel.issues, stderr) {
		return 1
	}
	if err := e.planSessions(sel.issues, true, stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions plan: %v\n", err)
		return 1
	}
	return 0
}

// checkLabeled reports whether every open issue among issues has
// gh.ReadyLabel. It prints each issue without it, and each error, on stderr.
func (e *env) checkLabeled(issues []int, stderr io.Writer) bool {
	if len(issues) == 0 {
		return true
	}
	root, remote, err := e.endRemote()
	var unlabeled []int
	var repo string
	if err == nil {
		unlabeled, repo, err = e.fetchUnlabeled(e, root, remote, issues)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions plan: %v\n", err)
		return false
	}
	for _, n := range unlabeled {
		fmt.Fprintf(stderr, "bot-sessions plan: #%d lacks the %s label; add it with: gh issue edit %d --repo %s --add-label %s\n", n, gh.ReadyLabel, n, repo, gh.ReadyLabel)
	}
	return len(unlabeled) == 0
}

// defaultFetchUnlabeled reads each issue's state and labels from the local
// copy.
func defaultFetchUnlabeled(e *env, root, remote string, issues []int) ([]int, string, error) {
	_, repo, err := e.ghRepo(e, root, remote)
	if err != nil {
		return nil, "", err
	}
	targets, err := withNumbers(e, root, remote, issues, func(db *ghcopy.DB, r ghcopy.Repo) (map[int]gh.MergeTarget, error) {
		return db.MergeTargets(r, issues)
	})
	if err != nil {
		return nil, "", err
	}
	var unlabeled []int
	for _, n := range issues {
		t, ok := targets[n]
		if ok && !t.IsPR && t.State == "OPEN" && !slices.ContainsFunc(t.Labels, func(l string) bool { return strings.EqualFold(l, gh.ReadyLabel) }) {
			unlabeled = append(unlabeled, n)
		}
	}
	return unlabeled, strings.TrimPrefix(repo, "github.com/"), nil
}

// planCandidates lists each issue under Ready to plan in bot-sessions
// status that lacks a recorded session.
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
		if it.labeled && !it.parent && !recorded && (it.state == stateUnplanned || it.state == stateStale) {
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
	if err := e.resolveAgents(records, issues, "plan"); err != nil {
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
	if err := e.writeAutoFiles(issues); err != nil {
		return err
	}
	// The prompt files are written after every check, and launch removes
	// each one whose tab never opens.
	prompts := func() error {
		for i, s := range sessions {
			if err := e.setChangesPrompt(root, &sessions[i], "", stdout); err != nil {
				for _, w := range sessions[:i] {
					if w.promptFile != "" {
						os.Remove(w.promptFile)
					}
				}
				return fmt.Errorf("#%d: %v", s.Issue, err)
			}
		}
		return nil
	}
	return e.openNew(root, sessions, ask, prompts, stdout)
}

// setChangesPrompt writes the first prompt of s, a plan session, to a
// prompt file when issue s.Issue changed after its plan was saved, or when
// reason is set. The prompt is the step's prompt, then each change, then
// the reason. Without changes or a reason, s keeps the step's prompt. A
// failed read of the changes leaves the list out, with a warning on stdout,
// because the session can still read the issue itself.
func (e *env) setChangesPrompt(root string, s *opening, reason string, stdout io.Writer) error {
	prompt, err := e.planChangesPrompt(root, s.Issue)
	if err != nil {
		fmt.Fprintf(stdout, "#%d: the first prompt lacks the changes after the saved plan, because reading them failed: %v\n", s.Issue, err)
		prompt = ""
	}
	if reason != "" {
		if prompt == "" {
			prompt = s.firstPrompt()
		}
		prompt += "\n\nReason for going back: " + reason
	}
	if prompt == "" {
		return nil
	}
	file, err := e.writeRestartPrompt(s.Issue, prompt)
	if err != nil {
		return err
	}
	s.promptFile = file
	return nil
}

// planChangesPrompt returns the first prompt of a plan session for issue n:
// the step's prompt, then a list of each change made to #N after its plan
// was saved. It returns "" when the issue lacks a saved plan, or lacks
// changes since then.
func (e *env) planChangesPrompt(root string, n int) (string, error) {
	saved, ok, err := planSavedTime(root, n)
	if err != nil || !ok {
		return "", err
	}
	changes, err := e.fetchChanges(e, root, e.upstreamRemote(root), n, saved)
	if err != nil || len(changes) == 0 {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\nChanges to #%d after %s was saved:\n", session.New(root, n, "plan").Step().FirstPrompt(), n, planFile(n))
	for _, c := range changes {
		fmt.Fprintf(&b, "\n- %s %s", c.At.UTC().Format(time.RFC3339), c.Kind)
		if c.Subject != "" {
			fmt.Fprintf(&b, ": %s", c.Subject)
		}
	}
	return b.String(), nil
}
