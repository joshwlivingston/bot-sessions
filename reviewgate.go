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
	return &cobra.Command{
		Use:    "review-gate",
		Short:  "Claude Code Stop hook that waits for open roborev reviews",
		Long:   "Claude Code Stop hook that waits for open roborev reviews\n\nClaude Code runs this command as a Stop hook. It reads the hook's JSON from standard input.",
		Hidden: true,
		RunE:   runE(runReviewGate),
	}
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
}

// runReviewGate blocks the end of a turn while a roborev review on the
// current branch is running or unhandled. Any failure lets the turn end, so
// a broken roborev or git can't trap the session.
func runReviewGate(args []string, stdout, stderr io.Writer) int {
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
	return "roborev reviews on this branch are running or unhandled. Keep the turn going and send the maintainer nothing until every review is closed. Ask a question about a finding or a denied prompt with a question tool that keeps the turn going, such as `AskUserQuestion`. File an incidental issue with `bot-sessions issue create` in the same turn as its draft.\n" + strings.Join(lines, "\n")
}

// defaultBranch is the upstream remote's default branch, or main when
// <remote>/HEAD is unset. The remote comes from the convention file, and is
// origin when the file is missing or invalid.
func defaultBranch(dir string) string {
	remote := "origin"
	if root, err := gitOutput(dir, "rev-parse", "--show-toplevel"); err == nil {
		if cfg, err := loadConfig(root); err == nil {
			remote = cfg.UpstreamRemote
		}
	}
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
