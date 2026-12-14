package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
)

func newReviewGateCmd() *cobra.Command {
	var branch bool
	cmd := &cobra.Command{
		Use:    "review-gate",
		Short:  "wait for open roborev reviews before a Claude Code session stops",
		Long:   "wait for open roborev reviews before a Claude Code session stops\n\nClaude Code runs this command as a Stop hook. It reads the hook's JSON from standard input.",
		Hidden: true,
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return runReviewGate(branch, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVar(&branch, "branch", false, "also wait until a branch review of HEAD is done and closed, as a review session does")
	return cmd
}

// listReviews is a variable so tests can supply fixed job lists. args are
// extra flags for roborev list.
var listReviews = func(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("roborev", append([]string{"list", "--json", "--limit", "1000"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if ee, ok := err.(*exec.ExitError); ok {
		err = fmt.Errorf("%v: %s", err, strings.TrimSpace(string(ee.Stderr)))
	}
	return out, err
}

type reviewJob struct {
	ID           int    `json:"id"`
	Status       string `json:"status"`
	Closed       bool   `json:"closed"`
	WorktreePath string `json:"worktree_path"`
	GitRef       string `json:"git_ref"`
}

// runReviewGate blocks the end of a turn while a roborev review on the
// current branch is running or unhandled. With branch, it also blocks until
// a branch review of HEAD is done and closed. Any failure lets the turn end,
// so a broken roborev or git can't trap the session.
func runReviewGate(branchReview bool, stdout, stderr io.Writer) int {
	var input struct {
		Cwd string `json:"cwd"`
	}
	data, err := io.ReadAll(stdin)
	if err == nil && len(data) > 0 {
		err = json.Unmarshal(data, &input)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions review-gate: reading the hook input: %v\n", err)
		return 0
	}
	branch, err := gitOutput(input.Cwd, "symbolic-ref", "-q", "--short", "HEAD")
	if err != nil {
		return 0 // detached HEAD
	}
	if branch == defaultBranch(input.Cwd) {
		return 0
	}
	out, err := listReviews(input.Cwd)
	var jobs []reviewJob
	if err == nil {
		err = json.Unmarshal(out, &jobs)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions review-gate: roborev list: %v\n", err)
		return 0
	}
	reason := gateReason(jobs)
	if branchReview {
		reason = joinReasons(reason, branchGate(input.Cwd, jobs, stderr))
	}
	if reason == "" {
		return 0
	}
	json.NewEncoder(stdout).Encode(map[string]string{"decision": "block", "reason": reason})
	return 0
}

// gateReason lists the jobs that keep the turn going, with the command to
// run next for each. It is empty when every job is handled.
func gateReason(jobs []reviewJob) string {
	var lines []string
	for _, j := range jobs {
		switch {
		case j.Status == "queued" || j.Status == "running":
			lines = append(lines, fmt.Sprintf("- Job %d is %s. Run `roborev wait --job %d`, then handle the review.", j.ID, j.Status, j.ID))
		case (j.Status == "done" || j.Status == "failed") && !j.Closed:
			lines = append(lines, fmt.Sprintf("- Job %d is %s and open. Run `roborev show --job %d`, handle the findings, then run `roborev comment %d \"<reply>\"` and `roborev close %d`.", j.ID, j.Status, j.ID, j.ID, j.ID))
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "roborev reviews on this branch are running or unhandled. Keep the turn going and send the maintainer nothing until every review is closed. Ask a question about a finding or a denied prompt with a question tool that keeps the turn going, such as `AskUserQuestion`. Send an incidental finding to `bot-sessions issue draft \"<finding>\"`, or to `bot-sessions issue draft --file <path>`, and keep working.\n" + strings.Join(lines, "\n")
}

// branchGate reads HEAD and the worktree's status for branchGateReason. A
// failure in git lets the turn end.
func branchGate(dir string, jobs []reviewJob, stderr io.Writer) string {
	head, err := gitOutput(dir, "rev-parse", "HEAD")
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions review-gate: git rev-parse HEAD: %v\n", err)
		return ""
	}
	status, err := gitOutput(dir, "status", "--porcelain")
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions review-gate: git status: %v\n", err)
		return ""
	}
	return branchGateReason(jobs, head, status != "")
}

// branchGateReason says what keeps a review session's turn going: changes
// left uncommitted, or HEAD without a branch review that finished. It is
// empty when the newest branch review of HEAD is done. gateReason covers a
// review that runs or stays open.
func branchGateReason(jobs []reviewJob, head string, dirty bool) string {
	if line := branchGateLine(jobs, head, dirty); line != "" {
		return "This review session ends its turn only after the newest branch review of HEAD is done and closed. Keep the turn going and send the maintainer nothing until then.\n- " + line
	}
	return ""
}

func branchGateLine(jobs []reviewJob, head string, dirty bool) string {
	if dirty {
		return "The worktree has uncommitted changes. Commit each fix, then run `bot-sessions review-branch`."
	}
	var newest *reviewJob
	for i, j := range jobs {
		if j.GitRef == branchReviewRef(head) && (newest == nil || j.ID > newest.ID) {
			newest = &jobs[i]
		}
	}
	short := head
	if len(short) > 7 {
		short = short[:7]
	}
	switch {
	case newest == nil:
		return fmt.Sprintf("HEAD %s lacks a branch review. Run `bot-sessions review-branch`, then `roborev wait --job <id>`, and handle the review as \"Branch review\" in the rules describes."+askOnFailure, short)
	case newest.Status == "done":
		return ""
	case newest.Status == "queued" || newest.Status == "running":
		// gateReason names the command that waits for it.
		return fmt.Sprintf("Branch review job %d of HEAD %s is %s.", newest.ID, short, newest.Status)
	}
	return fmt.Sprintf("Branch review job %d of HEAD %s ended with status %s. Run `bot-sessions review-branch` again."+askOnFailure, newest.ID, short, newest.Status)
}

// joinReasons joins the reasons that are set, one per line.
func joinReasons(reasons ...string) string {
	var set []string
	for _, r := range reasons {
		if r != "" {
			set = append(set, r)
		}
	}
	return strings.Join(set, "\n")
}

// defaultBranch is the upstream remote's default branch, or main when
// <remote>/HEAD is unset.
func defaultBranch(dir string) string {
	remote := upstreamRemote(dir)
	if b, ok := remoteDefaultBranch(dir, remote); ok {
		return b
	}
	return "main"
}

func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// askOnFailure ends each branch gate line that asks for a new branch review.
const askOnFailure = " If `bot-sessions review-branch` fails, ask the maintainer with a question tool that keeps the turn going, such as `AskUserQuestion`."
