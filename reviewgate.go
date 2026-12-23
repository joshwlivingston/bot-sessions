package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/prdraft"
	"github.com/joshwlivingston/bot-sessions/internal/roborev"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

func newReviewGateCmd(e *env) *cobra.Command {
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
				return e.skipJob(e.dir, skip, stdout, stderr)
			}
			return e.runReviewGate(branch, stdout, stderr)
		}),
		Annotations: withoutApproval(nil),
	}
	cmd.Flags().BoolVar(&branch, "branch", false, "also wait until both branch reviews of HEAD, of the diff and of the pull request, are done and closed, and in a recorded session until the pull request's CI run on HEAD passes and its branch merges without conflicts, as a review session does")
	cmd.Flags().IntVar(&skip, "skip", 0, "stop blocking on failed roborev job `ID`")
	return cmd
}

// defaultFindJob finds job id in roborev list in dir.
func defaultFindJob(e *env, dir string, id int) (roborev.Job, error) {
	return e.roborev.FindJob(dir, id)
}

// defaultListReviews runs roborev list in dir, with args as extra flags.
func defaultListReviews(e *env, dir string, args ...string) ([]roborev.Job, error) {
	return e.roborev.List(dir, args...)
}

// runReviewGate blocks the end of a turn while a roborev review on the
// current branch is running or unhandled. With branch, it also blocks until
// both branch reviews of HEAD are done and closed. Any failure lets the turn end,
// so a broken roborev or git can't trap the session.
func (e *env) runReviewGate(branchReview bool, stdout, stderr io.Writer) int {
	ev, err := e.hookAgent(false).ReadTurnEvent(e.stdin)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions review-gate: reading the hook input: %v\n", err)
		return 0
	}
	if reason := (&stepChecks{e: e}).reviewReason(ev.Cwd, branchReview, ev.LastMessage, stderr); reason != "" {
		agent.BlockStop(stdout, reason)
	}
	return 0
}

// reviewReason says what keeps the turn going. last is the agent's last
// message, which can name a stuck job to let the turn end.
func (c *stepChecks) reviewReason(cwd string, branchReview bool, last string, stderr io.Writer) string {
	e := c.e
	now := e.now()
	if c.Branch(cwd) == "" {
		return ""
	}
	jobs, err := e.listReviews(e, cwd)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions review-gate: roborev list: %v\n", err)
		return ""
	}
	skipped, err := e.skippedJobs(cwd)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions review-gate: reading the skipped jobs: %v\n", err)
	} else {
		// Readiness and the Stop decision must see the same jobs.
		c.reviews = &reviewState{dir: cwd, jobs: jobs, skipped: skipped}
	}
	reason := gateReason(jobs, skipped, now, last)
	if branchReview {
		line, err := e.branchGate(cwd, jobs, skipped, now, last)
		if err != nil {
			fmt.Fprintf(stderr, "bot-sessions review-gate: %v\n", err)
		}
		reason = joinReasons(reason, line)
	}
	return reason
}

// gateReason lists the jobs that keep the turn going, with the command to
// run next for each. It is empty when every job is handled. A failed job
// stops blocking once a later job on its git_ref is done, or once its id is
// in skipped. A stuck job stops blocking once last names it.
func gateReason(jobs []roborev.Job, skipped map[int]bool, now time.Time, last string) string {
	var lines []string
	for _, j := range jobs {
		switch {
		case stuck(j, now) && namedJob(last, j):
		case stuck(j, now):
			lines = append(lines, fmt.Sprintf("- Job %d has stayed %s for more than %d minutes, and roborev may be down. Handle every other job first. Then end the turn with a message to the maintainer that says `Job %d is %s.`", j.ID, j.Status, int(stuckAfter.Minutes()), j.ID, j.Status))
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
	return "roborev reviews on this branch are running or unhandled. Keep the turn going and send the maintainer nothing until every review is closed. Ask a question about a finding, a denied prompt or a refused call with a question that keeps the turn going, as the shared rules define it. Send an incidental finding to `bot-sessions draft \"<finding>\"`, or to `bot-sessions draft --file <path>`, and keep working.\n" + strings.Join(lines, "\n")
}

// stuckAfter is how long a job stays queued or running before the gate
// lets the agent report it instead of waiting. In this repository's roborev
// history, the longest wait in the queue is 25 seconds and the longest run
// is 232 seconds.
const stuckAfter = 10 * time.Minute

// stuck reports whether j has stayed queued or running for stuckAfter. A
// running job counts from its start, so a job that leaves the queue blocks
// again. A job without a time is never stuck.
func stuck(j roborev.Job, now time.Time) bool {
	since := j.EnqueuedAt
	switch j.Status {
	case "queued":
	case "running":
		if !j.StartedAt.IsZero() {
			since = j.StartedAt
		}
	default:
		return false
	}
	return !since.IsZero() && !now.Before(since.Add(stuckAfter))
}

// namedJob reports whether last names j's id and status.
func namedJob(last string, j roborev.Job) bool {
	re := regexp.MustCompile(fmt.Sprintf(`(?i)\bjob\s+#?%d\b`, j.ID))
	return re.MatchString(last) && strings.Contains(strings.ToLower(last), strings.ToLower(j.Status))
}

// reviewedLater reports whether a job with a higher id than failed is done
// on failed's git_ref. An empty git_ref matches nothing.
func reviewedLater(jobs []roborev.Job, failed roborev.Job) bool {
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
func failedJobLine(j roborev.Job) string {
	line := fmt.Sprintf("- Job %d failed without a review", j.ID)
	if e := strings.TrimSuffix(roborev.ErrorLine(j.Error), "."); e != "" {
		line += ": " + e
	}
	skip := fmt.Sprintf("run `bot-sessions review-gate --skip %d` with "+runTool+", which asks the maintainer to approve the skip.", j.ID)
	if j.GitRef == "" {
		return line + ". The job names no commit to review again, so " + skip
	}
	if isBranchReview(j.GitRef) {
		return line + ". Run `bot-sessions review-branch`, then `roborev wait --job <id>` with the new job's id. If the new review fails too, or it reviews a different commit, " + skip
	}
	return line + fmt.Sprintf(". Run `roborev review %s`, then `roborev wait --job <id>` with the new job's id. If the new review fails too, ", j.GitRef) + skip
}

// skipFile holds the id of each failed job that the maintainer approved
// skipping, one per line. Job ids are unique across the repository, so
// every worktree shares the file in the common Git directory.
func (e *env) skipFile(dir string) (string, error) {
	common, err := e.git.CommonDir(dir)
	if err != nil {
		return "", fmt.Errorf("git rev-parse --git-common-dir: %v", err)
	}
	return filepath.Join(common, "bot-sessions-skipped-jobs"), nil
}

// skippedJobs reads the ids in the skip file. A missing file skips nothing.
func (e *env) skippedJobs(dir string) (map[int]bool, error) {
	path, err := e.skipFile(dir)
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
func (e *env) skipJob(dir string, id int, stdout, stderr io.Writer) int {
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "bot-sessions review-gate: "+format+"\n", a...)
		return 1
	}
	job, err := e.findJob(e, dir, id)
	if errors.Is(err, roborev.ErrJobMissing) {
		branch, _ := e.git.Output(dir, "rev-parse", "--abbrev-ref", "HEAD")
		return fail("job %d is missing from roborev list on branch %s", id, branch)
	}
	if err != nil {
		return fail("%v", err)
	}
	if job.Status != "failed" {
		return fail("job %d is %s; --skip skips only a failed job", id, job.Status)
	}
	skipped, err := e.skippedJobs(dir)
	if err != nil {
		return fail("reading the skipped jobs: %v", err)
	}
	if !skipped[id] {
		path, _ := e.skipFile(dir)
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

// branchGate reads HEAD, the worktree's status and the session's record
// for branchGateReason. A record that fails to load is returned as the
// error next to the reason, and counts as one that restart left unmarked
// and that never reviewed the branch.
func (e *env) branchGate(dir string, jobs []roborev.Job, skipped map[int]bool, now time.Time, last string) (string, error) {
	head, err := e.git.Output(dir, "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("git rev-parse HEAD: %v", err)
	}
	dirty, err := e.git.Dirty(dir)
	if err != nil {
		return "", fmt.Errorf("git status: %v", err)
	}
	rec, recErr := e.gateRecord(dir)
	// The new session reviews the branch that this one leaves.
	if rec != nil && rec.Restarted() {
		return "", recErr
	}
	var fix afterFix
	if rec != nil && reviewedSince(jobs, rec.Started) {
		root, err := e.mainWorktree(dir)
		if err != nil {
			recErr = errors.Join(recErr, err)
		} else {
			fix = newAfterFix(root, rec.Issue)
		}
	}
	if reason := branchGateReason(jobs, skipped, head, dirty, fix, now, last); reason != "" || rec == nil {
		return reason, recErr
	}
	lines, err := e.prGateLines(dir, rec.Issue, head)
	if len(lines) == 0 {
		return "", errors.Join(recErr, err)
	}
	return "This review session hands over the pull request only after its CI run on HEAD passes and its branch merges into its base branch without conflicts. Keep the turn going and send the maintainer nothing until then.\n- " + strings.Join(lines, "\n- "), recErr
}

// mainWorktree is the main worktree's path for the repository that holds dir.
// Under localOnly it reads git's files instead of running git.
func (e *env) mainWorktree(dir string) (string, error) {
	if e.localOnly {
		f, err := e.files()
		if dir != e.dir {
			f, err = git.OpenFiles(dir)
		}
		if err != nil {
			return "", err
		}
		root, err := f.MainWorktree()
		return filepath.FromSlash(root), err
	}
	worktrees, err := e.git.WorktreePaths(dir)
	if err != nil {
		return "", err
	}
	return filepath.FromSlash(worktrees[0]), nil
}

func newAfterFix(root string, issue int) afterFix {
	quoted := shellQuote(root)
	return afterFix{
		draft:   prdraft.Path(issue),
		submit:  fmt.Sprintf("bot-sessions -C %s submit %d", quoted, issue),
		restart: fmt.Sprintf("bot-sessions -C %s restart %d --reason \"<what was fixed>\"", quoted, issue),
	}
}

// prGateLines says what keeps the branch's pull request from going to the
// maintainer: a head other than HEAD, CI checks on HEAD that are running or
// failed, or a conflict with the base branch. It is empty when the branch
// lacks exactly one open pull request, because review-branch reports that.
func (e *env) prGateLines(dir string, issue int, head string) ([]string, error) {
	root, err := e.mainWorktree(dir)
	if err != nil {
		return nil, err
	}
	branch, err := e.git.Output(dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("git rev-parse --abbrev-ref HEAD: %v", err)
	}
	remote := e.upstreamRemote(root)
	// A gate that can't see GitHub's changes blocks, because an old copy
	// could show CI that has since failed.
	if err := e.checkCopy(e, root, remote); err != nil {
		return []string{fmt.Sprintf("bot-sessions can't check GitHub for changes to this branch's pull request: %v. Wait a minute, then end the turn again.", err)}, nil
	}
	prs, err := e.listBranchPRs(e, root, remote, branch)
	if err != nil {
		return nil, fmt.Errorf("gh pr list: %v", err)
	}
	if len(prs) != 1 {
		return nil, nil
	}
	pr := prs[0].Number
	h, err := e.fetchPRHead(e, root, remote, pr)
	if err != nil {
		return nil, fmt.Errorf("PR #%d: %v", pr, err)
	}
	fix := newAfterFix(root, issue)
	if h.SHA != head {
		return []string{fmt.Sprintf("PR #%d's head is %s, and HEAD is %s. Run `%s` with "+runTool+" to push HEAD. If `bot-sessions submit` fails, ask the maintainer with a question that keeps the turn going, as the shared rules define it.", pr, shortSHA(h.SHA), shortSHA(head), fix.submit)}, nil
	}
	repo := e.handoverRepo(root, remote)
	var lines []string
	running, failed := h.CI()
	if len(running) > 0 {
		lines = append(lines, fmt.Sprintf("CI checks on HEAD %s are still running: %s. Wait for them with `gh pr checks %d --repo %s --watch`.", shortSHA(head), gh.CheckNames(running), pr, repo))
	}
	if len(failed) > 0 {
		lines = append(lines, fmt.Sprintf("CI checks on HEAD %s failed: %s. %s Fix each failure in new commits, and after each commit review is closed, %s", shortSHA(head), gh.CheckNames(failed), readFailures(pr, failed, repo), fix.text()))
	}
	switch h.Mergeable {
	case "MERGEABLE":
	case "CONFLICTING":
		lines = append(lines, fmt.Sprintf("PR #%d conflicts with %s. Run `git fetch %s` and `git merge %s/%s`, and resolve each conflict in the merge commit. After the commit review is closed, %s", pr, h.Base, remote, remote, h.Base, fix.text()))
	default:
		lines = append(lines, fmt.Sprintf("GitHub is still checking PR #%d for conflicts with %s. Wait a minute, then run `gh pr view %d --repo %s --json mergeable`.", pr, h.Base, pr, repo))
	}
	return lines, nil
}

// readFailures names the command that prints each failed Actions run's log,
// or the details page of a check outside Actions.
func readFailures(pr int, failed []gh.Check, repo string) string {
	var reads []string
	seen := map[string]bool{}
	for _, c := range failed {
		read := c.URL
		if id := c.RunID(); id != "" {
			read = fmt.Sprintf("`gh run view %s --repo %s --log-failed`", id, repo)
		}
		if read != "" && !seen[read] {
			seen[read] = true
			reads = append(reads, read)
		}
	}
	if len(reads) == 0 {
		return fmt.Sprintf("Read the failures with `gh pr checks %d --repo %s`.", pr, repo)
	}
	return "Read each failure at " + strings.Join(reads, ", ") + "."
}

// afterFix holds the steps that follow fix commits in a review session that
// already reviewed the branch. It is the zero value in a session that has
// yet to review the branch.
type afterFix struct {
	// draft is the pull request draft's path, relative to the main worktree.
	draft   string
	submit  string
	restart string
}

// text tells the session to update and submit the draft, then restart.
func (f afterFix) text() string {
	return fmt.Sprintf("update `%s` in the main worktree when the title or body changes, run `%s` with "+runTool+", then show `%s` in a fenced code block and run it with the run tool. If `bot-sessions submit` or `bot-sessions restart` fails, ask the maintainer with a question that keeps the turn going, as the shared rules define it.", f.draft, f.submit, f.restart)
}

// isBranchReview reports whether ref labels a review of the diff or of the
// pull request, which bot-sessions review-branch queues together.
func isBranchReview(ref string) bool {
	return strings.HasPrefix(ref, branchReviewPrefix) || strings.HasPrefix(ref, prReviewPrefix)
}

// gateRecord returns the record of the session whose worktree holds dir,
// or nil when no record does.
func (e *env) gateRecord(dir string) (*session.Session, error) {
	records, err := e.loadSessions()
	if err != nil {
		return nil, fmt.Errorf("reading the session records: %v", err)
	}
	if i := e.recordIndex(records, dir); i >= 0 {
		return &records[i], nil
	}
	return nil, nil
}

// reviewedSince reports whether a branch review was queued after started,
// which tells a session that already reviewed the branch from one that
// has yet to review it.
func reviewedSince(jobs []roborev.Job, started time.Time) bool {
	for _, j := range jobs {
		if isBranchReview(j.GitRef) && j.EnqueuedAt.After(started) {
			return true
		}
	}
	return false
}

// branchGateReason says what keeps a review session's turn going: changes
// left uncommitted, or HEAD without both branch reviews finished. It is
// empty when the newest review of each kind of HEAD is done, or failed with
// its id in skipped. gateReason covers a review that runs or stays open.
// fix is set when the session already reviewed the branch, and a new
// review session reviews it after the fixes. A stuck review that last names
// lets the turn end.
func branchGateReason(jobs []roborev.Job, skipped map[int]bool, head string, dirty bool, fix afterFix, now time.Time, last string) string {
	if lines := branchGateLines(jobs, skipped, head, dirty, fix, now, last); len(lines) > 0 {
		return "This review session ends its turn only after both branch reviews of HEAD, of the diff and of the pull request, are done and closed. Keep the turn going and send the maintainer nothing until then.\n- " + strings.Join(lines, "\n- ")
	}
	return ""
}

// branchReviewKind is one of the two reviews that review-branch queues.
type branchReviewKind struct {
	prefix string
	name   string
	// noun names the review mid-sentence.
	noun string
}

var branchReviewKinds = []branchReviewKind{
	{branchReviewPrefix, "Branch review", "diff review"},
	{prReviewPrefix, "Pull request review", "title-and-body review"},
}

func branchGateLines(jobs []roborev.Job, skipped map[int]bool, head string, dirty bool, fix afterFix, now time.Time, last string) []string {
	if dirty {
		if fix.restart != "" {
			return []string{"The worktree has uncommitted changes. Commit each fix, and after each commit review is closed, " + fix.text()}
		}
		return []string{"The worktree has uncommitted changes. Commit each fix, then run `bot-sessions review-branch`."}
	}
	short := head
	if len(short) > 7 {
		short = short[:7]
	}
	newest := make([]*roborev.Job, len(branchReviewKinds))
	for k, kind := range branchReviewKinds {
		for i, j := range jobs {
			if j.GitRef == kind.prefix+head && (newest[k] == nil || j.ID > newest[k].ID) {
				newest[k] = &jobs[i]
			}
		}
		if newest[k] == nil {
			if fix.restart != "" {
				return []string{fmt.Sprintf("HEAD %s lacks a branch review, and this session already reviewed the branch. A new review session reviews the branch. After each commit review is closed, %s", short, fix.text())}
			}
			return []string{fmt.Sprintf("HEAD %s lacks a branch review. Run `bot-sessions review-branch`, then `roborev wait --job <id>` for each job it queues, and handle the reviews as \"Branch review\" in the rules describes."+askOnFailure, short)}
		}
	}
	var lines []string
	for k, kind := range branchReviewKinds {
		if line := branchJobLine(kind.name, newest[k], skipped, short, now, last); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// branchJobLine says why the newest review job of one kind blocks the turn,
// or is empty when it lets the turn end.
func branchJobLine(name string, newest *roborev.Job, skipped map[int]bool, short string, now time.Time, last string) string {
	switch {
	case newest.Status == "done", newest.Status == "failed" && skipped[newest.ID], stuck(*newest, now) && namedJob(last, *newest):
		return ""
	case newest.Status == "queued" || newest.Status == "running":
		// gateReason names the command that waits for it.
		return fmt.Sprintf("%s job %d of HEAD %s is %s.", name, newest.ID, short, newest.Status)
	case newest.Status == "failed":
		failed := fmt.Sprintf("%s job %d of HEAD %s ended with status failed", name, newest.ID, short)
		if e := strings.TrimSuffix(roborev.ErrorLine(newest.Error), "."); e != "" {
			failed += ": " + e
		}
		return failed + ". Run `bot-sessions review-branch` again. If the new review fails too, run `bot-sessions review-gate --skip <id>` with the new job's id and " + runTool + ", which asks the maintainer to approve the skip." + askOnFailure
	}
	return fmt.Sprintf("%s job %d of HEAD %s ended with status %s. Run `bot-sessions review-branch` again."+askOnFailure, name, newest.ID, short, newest.Status)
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
func (e *env) defaultBranch(dir string) string {
	return e.git.DefaultBranch(dir)
}

// runTool names the tool that runs each protected bot-sessions command in a
// session, where the shell refuses the command.
const runTool = "the run tool of the bot-sessions MCP server"

// askOnFailure ends each branch gate line that asks for a new branch review.
const askOnFailure = " If `bot-sessions review-branch` fails, ask the maintainer with a question that keeps the turn going, as the shared rules define it."
