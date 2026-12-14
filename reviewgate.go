package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/roborev"
	"github.com/spf13/cobra"
)

func newReviewGateCmd() *cobra.Command {
	var branch bool
	var skip int
	cmd := &cobra.Command{
		Use:    "review-gate",
		Short:  "wait for open roborev reviews before a Claude Code session stops",
		Long:   "wait for open roborev reviews before a Claude Code session stops\n\nClaude Code runs this command as a Stop hook. It reads the hook's JSON from standard input.",
		Hidden: true,
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			// roborev numbers jobs from 1.
			if skip != 0 {
				return skipJob("", skip, stdout, stderr)
			}
			return runReviewGate(branch, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVar(&branch, "branch", false, "also wait until a branch review of HEAD is done and closed, as a review session does")
	cmd.Flags().IntVar(&skip, "skip", 0, "stop blocking on failed roborev job `ID`")
	return cmd
}

// findJob is a variable so tests can supply a fixed job.
var findJob = roborev.FindJob

// listReviews is a variable so tests can supply fixed job lists. args are
// extra flags for roborev list.
var listReviews = roborev.List

type reviewJob struct {
	ID           int    `json:"id"`
	Status       string `json:"status"`
	Closed       bool   `json:"closed"`
	WorktreePath string `json:"worktree_path"`
	GitRef       string `json:"git_ref"`
	Error        string `json:"error"`
}

// runReviewGate blocks the end of a turn while a roborev review on the
// current branch is running or unhandled. With branch, it also blocks until
// a branch review of HEAD is done and closed. Any failure lets the turn end,
// so a broken roborev or git can't trap the session.
func runReviewGate(branchReview bool, stdout, stderr io.Writer) int {
	cwd, err := claude.ReadStop(stdin)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions review-gate: reading the hook input: %v\n", err)
		return 0
	}
	branch, err := git.Output(cwd, "symbolic-ref", "-q", "--short", "HEAD")
	if err != nil {
		return 0 // detached HEAD
	}
	if branch == defaultBranch(cwd) {
		return 0
	}
	jobs, err := branchJobs(cwd)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions review-gate: roborev list: %v\n", err)
		return 0
	}
	skipped, err := skippedJobs(cwd)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions review-gate: reading the skipped jobs: %v\n", err)
	}
	reason := gateReason(jobs, skipped)
	if branchReview {
		reason = joinReasons(reason, branchGate(cwd, jobs, skipped, stderr))
	}
	if reason == "" {
		return 0
	}
	claude.BlockStop(stdout, reason)
	return 0
}

// branchJobs lists the roborev jobs on dir's branch.
func branchJobs(dir string) ([]reviewJob, error) {
	out, err := listReviews(dir)
	var jobs []reviewJob
	if err == nil {
		err = json.Unmarshal(out, &jobs)
	}
	return jobs, err
}

// gateReason lists the jobs that keep the turn going, with the command to
// run next for each. It is empty when every job is handled. A failed job
// stops blocking once a later job on its git_ref is done, or once its id is
// in skipped.
func gateReason(jobs []reviewJob, skipped map[int]bool) string {
	var lines []string
	for _, j := range jobs {
		switch {
		case j.Status == "queued" || j.Status == "running":
			lines = append(lines, fmt.Sprintf("- Job %d is %s. Run `roborev wait --job %d`, then handle the review.", j.ID, j.Status, j.ID))
		case j.Status == "done" && !j.Closed:
			lines = append(lines, fmt.Sprintf("- Job %d is done and open. Run `roborev show --job %d`, handle the findings, then run `roborev comment %d \"<reply>\"` and `roborev close %d`.", j.ID, j.ID, j.ID, j.ID))
		case j.Status == "failed" && !j.Closed && !skipped[j.ID] && !reviewedLater(jobs, j):
			lines = append(lines, failedJobLine(j))
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "roborev reviews on this branch are running or unhandled. Keep the turn going and send the maintainer nothing until every review is closed. Ask a question about a finding or a denied prompt with a question tool that keeps the turn going, such as `AskUserQuestion`. Send an incidental finding to `bot-sessions issue draft \"<finding>\"`, or to `bot-sessions issue draft --file <path>`, and keep working.\n" + strings.Join(lines, "\n")
}

// reviewedLater reports whether a job with a higher id than failed is done
// on the same git_ref. An empty git_ref names no commit to match.
func reviewedLater(jobs []reviewJob, failed reviewJob) bool {
	if failed.GitRef == "" {
		return false
	}
	for _, j := range jobs {
		if j.ID > failed.ID && j.GitRef == failed.GitRef && j.Status == "done" {
			return true
		}
	}
	return false
}

// failedJobLine tells the agent to review the failed job's ref again, and to
// skip the job when the new review fails too. A job without a git_ref goes
// straight to the skip.
func failedJobLine(j reviewJob) string {
	line := fmt.Sprintf("- Job %d failed without a review", j.ID)
	if e := strings.TrimSuffix(roborev.ErrorLine(j.Error), "."); e != "" {
		line += ": " + e
	}
	skip := fmt.Sprintf("run `bot-sessions review-gate --skip %d`, which asks the maintainer to approve the skip.", j.ID)
	if j.GitRef == "" {
		return line + ". The job names no commit to review again, so " + skip
	}
	if strings.HasPrefix(j.GitRef, branchReviewPrefix) {
		return line + ". Run `bot-sessions review-branch`, then `roborev wait --job <id>` with the new job's id. If the new review fails too, or it reviews a different commit, " + skip
	}
	return line + fmt.Sprintf(". Run `roborev review %s`, then `roborev wait --job <id>` with the new job's id. If the new review fails too, ", j.GitRef) + skip
}

// skipFile holds the id of each failed job that the maintainer approved
// skipping, one per line. Job ids are unique across the repository, so
// every worktree shares the file in the common Git directory.
func skipFile(dir string) (string, error) {
	common, err := git.Output(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("git rev-parse --git-common-dir: %v", err)
	}
	return filepath.Join(common, "bot-sessions-skipped-jobs"), nil
}

// skippedJobs reads the ids in the skip file. A missing file skips no job.
func skippedJobs(dir string) (map[int]bool, error) {
	path, err := skipFile(dir)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	skipped := map[int]bool{}
	for _, line := range strings.Fields(string(data)) {
		if id, err := strconv.Atoi(line); err == nil {
			skipped[id] = true
		}
	}
	return skipped, nil
}

// skipJob adds a failed job on the current branch to the skip file.
func skipJob(dir string, id int, stdout, stderr io.Writer) int {
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "bot-sessions review-gate: "+format+"\n", a...)
		return 1
	}
	job, err := findJob(dir, id)
	if errors.Is(err, roborev.ErrJobMissing) {
		branch, _ := git.Output(dir, "rev-parse", "--abbrev-ref", "HEAD")
		return fail("job %d is missing from roborev list on branch %s", id, branch)
	}
	if err != nil {
		return fail("%v", err)
	}
	if job.Status != "failed" {
		return fail("job %d is %s; --skip skips only a failed job", id, job.Status)
	}
	skipped, err := skippedJobs(dir)
	if err != nil {
		return fail("reading the skipped jobs: %v", err)
	}
	if !skipped[id] {
		path, _ := skipFile(dir)
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			_, err = fmt.Fprintln(f, id)
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
		}
		if err != nil {
			return fail("recording the skip: %v", err)
		}
	}
	fmt.Fprintf(stdout, "Job %d is skipped. The review gate stops blocking on it.\n", id)
	return 0
}

// branchGate reads HEAD and the worktree's status for branchGateReason. A
// failure in git lets the turn end.
func branchGate(dir string, jobs []reviewJob, skipped map[int]bool, stderr io.Writer) string {
	head, err := git.Output(dir, "rev-parse", "HEAD")
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions review-gate: git rev-parse HEAD: %v\n", err)
		return ""
	}
	status, err := git.Output(dir, "status", "--porcelain")
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions review-gate: git status: %v\n", err)
		return ""
	}
	return branchGateReason(jobs, skipped, head, status != "")
}

// branchGateReason says what keeps a review session's turn going: changes
// left uncommitted, or HEAD without a branch review that finished. It is
// empty when the newest branch review of HEAD is done, or when it failed and
// its id is in skipped. gateReason covers a review that runs or stays open.
func branchGateReason(jobs []reviewJob, skipped map[int]bool, head string, dirty bool) string {
	if line := branchGateLine(jobs, skipped, head, dirty); line != "" {
		return "This review session ends its turn only after the newest branch review of HEAD is done and closed. Keep the turn going and send the maintainer nothing until then.\n- " + line
	}
	return ""
}

func branchGateLine(jobs []reviewJob, skipped map[int]bool, head string, dirty bool) string {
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
	case newest.Status == "done", newest.Status == "failed" && skipped[newest.ID]:
		return ""
	case newest.Status == "queued" || newest.Status == "running":
		// gateReason names the command that waits for it.
		return fmt.Sprintf("Branch review job %d of HEAD %s is %s.", newest.ID, short, newest.Status)
	case newest.Status == "failed":
		failed := fmt.Sprintf("Branch review job %d of HEAD %s ended with status failed", newest.ID, short)
		if e := strings.TrimSuffix(roborev.ErrorLine(newest.Error), "."); e != "" {
			failed += ": " + e
		}
		return failed + ". Run `bot-sessions review-branch` again. If the new review fails too, run `bot-sessions review-gate --skip <id>` with the new job's id, which asks the maintainer to approve the skip." + askOnFailure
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

// askOnFailure ends each branch gate line that asks for a new branch review.
const askOnFailure = " If `bot-sessions review-branch` fails, ask the maintainer with a question tool that keeps the turn going, such as `AskUserQuestion`."
