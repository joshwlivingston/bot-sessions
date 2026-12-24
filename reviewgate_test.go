package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/roborev"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// gateRepo makes a repository with one commit on main and checks out
// branch.
func gateRepo(t *testing.T, e *env, branch string) string {
	t.Helper()
	setSessionsDir(t, e)
	dir := t.TempDir()
	copyFixture(t, fixtures.committed, dir)
	if branch != "main" {
		mustGit(t, dir, "checkout", "-q", "-b", branch)
	}
	return dir
}

// runGate runs review-gate in dir with roborev listing jobs, or failing
// when jobs is nil.
func runGate(t *testing.T, e *env, dir, jobs string, flags ...string) (string, string) {
	t.Helper()
	return runGateSaying(t, e, dir, jobs, "", flags...)
}

// gateNow is the clock's time in runGateSaying.
var gateNow = time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)

// gateTime formats gateNow less ago for roborev list --json.
func gateTime(ago time.Duration) string {
	return gateNow.Add(-ago).Format(time.RFC3339)
}

// runGateSaying runs runGate's review-gate at gateNow, after a turn whose
// last message is last.
func runGateSaying(t *testing.T, e *env, dir, jobs, last string, flags ...string) (string, string) {
	t.Helper()
	e.now = func() time.Time { return gateNow }
	e.listReviews = func(_ *env, got string, _ ...string) ([]roborev.Job, error) {
		if got != dir {
			t.Errorf("roborev ran in %q, want %q", got, dir)
		}
		if jobs == "" {
			return nil, errors.New("exit status 1: daemon not running")
		}
		return decodeJobs(t, jobs), nil
	}
	input, _ := json.Marshal(map[string]any{"cwd": dir, "hook_event_name": "Stop", "stop_hook_active": true, "last_assistant_message": last})
	e.stdin = bytes.NewReader(input)
	var stdout, stderr bytes.Buffer
	if code := e.run(append([]string{"review-gate"}, flags...), &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr.String())
	}
	return stdout.String(), stderr.String()
}

// decodeJobs reads jobs as roborev list --json prints them.
func decodeJobs(t *testing.T, jobs string) []roborev.Job {
	t.Helper()
	var decoded []roborev.Job
	if err := json.Unmarshal([]byte(jobs), &decoded); err != nil {
		t.Fatalf("decoding %s: %v", jobs, err)
	}
	return decoded
}

func TestReviewGateBlocks(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "feat/x")
	for _, tc := range []struct{ name, jobs string }{
		{"running", `[{"id":7,"status":"running","closed":false},{"id":6,"status":"done","closed":true}]`},
		{"queued", `[{"id":8,"status":"queued"}]`},
		{"done-open", `[{"id":5,"status":"done","closed":false}]`},
		{"failed-open", `[{"id":4,"status":"failed","closed":false,"git_ref":"dba83c31e77cf9bd0c8b929ca90e55655523c0a3","error":"agent: claude exited: exit status 1 (stderr: )"}]`},
		{"failed-branch-open", `[{"id":3,"status":"failed","closed":false,"git_ref":"branch-review:74a9673","error":"agent: claude-code failed stream: stream errors: You've hit your 5-hour limit\n: exit status 1"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr := runGate(t, e, dir, tc.jobs)
			if stderr != "" {
				t.Errorf("stderr = %q", stderr)
			}
			var got struct{ Decision, Reason string }
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("stdout %q: %v", stdout, err)
			}
			if got.Decision != "block" {
				t.Errorf("decision = %q, want block", got.Decision)
			}
			assertGolden(t, "review-gate-"+tc.name, got.Reason)
		})
	}
}

// gateBlock decodes the block that review-gate printed, and returns its
// reason.
func gateBlock(t *testing.T, stdout string) string {
	t.Helper()
	var got struct{ Decision, Reason string }
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || got.Decision != "block" {
		t.Fatalf("stdout %q: %v, want a block", stdout, err)
	}
	return got.Reason
}

func TestReviewGateReleasesStuckJobs(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "feat/x")
	for _, tc := range []struct{ status, jobs string }{
		{"queued", `[{"id":8,"status":"queued","enqueued_at":"` + gateTime(10*time.Minute) + `"}]`},
		{"running", `[{"id":8,"status":"running","enqueued_at":"` + gateTime(11*time.Minute) + `","started_at":"` + gateTime(10*time.Minute) + `"}]`},
	} {
		t.Run(tc.status, func(t *testing.T) {
			stdout, stderr := runGateSaying(t, e, dir, tc.jobs, "")
			if stderr != "" {
				t.Errorf("stderr = %q", stderr)
			}
			assertGolden(t, "review-gate-stuck-"+tc.status, gateBlock(t, stdout))
			last := "Job 8 is " + tc.status + "."
			if stdout, stderr := runGateSaying(t, e, dir, tc.jobs, last); stdout != "" || stderr != "" {
				t.Errorf("after %q: stdout = %q, stderr = %q, want both empty", last, stdout, stderr)
			}
		})
	}
}

func TestReviewGateKeepsBlockingJobs(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "feat/x")
	queued := "- Job 8 is queued. Run `roborev wait --job 8`, then handle the review."
	running := "- Job 8 is running. Run `roborev wait --job 8`, then handle the review."
	stuckQueued := `{"id":8,"status":"queued","enqueued_at":"` + gateTime(10*time.Minute) + `"}`
	for _, tc := range []struct{ name, jobs, last, want string }{
		{"queued 9 minutes", `[{"id":8,"status":"queued","enqueued_at":"` + gateTime(9*time.Minute) + `"}]`, "Job 8 is queued.", queued},
		{"running 9 minutes after 20 queued", `[{"id":8,"status":"running","enqueued_at":"` + gateTime(29*time.Minute) + `","started_at":"` + gateTime(9*time.Minute) + `"}]`, "Job 8 is running.", running},
		{"zero times", `[{"id":8,"status":"queued"}]`, "Job 8 is queued.", queued},
		{"wrong status", "[" + stuckQueued + "]", "Job 8 is running.", "- Job 8 has stayed queued for more than 10 minutes"},
		{"other job open", "[" + stuckQueued + `,{"id":5,"status":"done","closed":false}]`, "Job 8 is queued.", "- Job 5 is done and open."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, _ := runGateSaying(t, e, dir, tc.jobs, tc.last)
			reason := gateBlock(t, stdout)
			if !strings.Contains(reason, "\n"+tc.want) || strings.Count(reason, "\n- ") != 1 {
				t.Errorf("reason = %q, want one line, %q", reason, tc.want)
			}
		})
	}
}

func TestReviewGateAllows(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	closed := `[{"id":6,"status":"done","closed":true},{"id":3,"status":"failed","closed":true}]`
	reviewedAgain := `[{"id":5,"status":"done","closed":true,"git_ref":"abc"},{"id":4,"status":"failed","closed":false,"git_ref":"abc"}]`
	open := `[{"id":5,"status":"done","closed":false}]`
	detached := gateRepo(t, e, "main")
	mustGit(t, detached, "checkout", "-q", "--detach")
	for _, tc := range []struct{ name, dir, jobs string }{
		{"every job closed", gateRepo(t, e, "feat/x"), closed},
		{"no jobs", gateRepo(t, e, "feat/x"), `[]`},
		{"failed job reviewed again", gateRepo(t, e, "feat/x"), reviewedAgain},
		{"default branch", gateRepo(t, e, "main"), open},
		{"detached HEAD", detached, open},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr := runGate(t, e, tc.dir, tc.jobs)
			if stdout != "" || stderr != "" {
				t.Errorf("stdout = %q, stderr = %q, want both empty", stdout, stderr)
			}
		})
	}
}

func TestReviewGateKeepsFailedJobs(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "feat/x")
	withRef := `{"id":4,"status":"failed","closed":false,"git_ref":"abc"}`
	retry := "- Job 4 failed without a review. Run `roborev review abc`, then `roborev wait --job <id>` with the new job's id. If the new review fails too, run `bot-sessions review-gate --skip 4` with the run tool of the bot-sessions MCP server, which asks the maintainer to approve the skip."
	for _, tc := range []struct{ name, failed, later, want string }{
		{"later job on another ref", withRef, `{"id":5,"status":"done","closed":true,"git_ref":"def"}`, retry},
		{"later job failed too", withRef, `{"id":5,"status":"failed","closed":true,"git_ref":"abc"}`, retry},
		{"later job still running", withRef, `{"id":5,"status":"running","closed":false,"git_ref":"abc"}`, retry},
		{"both jobs lack a ref", `{"id":4,"status":"failed","closed":false}`, `{"id":5,"status":"done","closed":true}`, "- Job 4 failed without a review. The job names no commit to review again, so run `bot-sessions review-gate --skip 4` with the run tool of the bot-sessions MCP server, which asks the maintainer to approve the skip."},
		{"failed pull request review", `{"id":4,"status":"failed","closed":false,"git_ref":"pr-review:abc"}`, `{"id":5,"status":"done","closed":true,"git_ref":"def"}`, "- Job 4 failed without a review. Run `bot-sessions review-branch`, then `roborev wait --job <id>` with the new job's id. If the new review fails too, or it reviews a different commit, run `bot-sessions review-gate --skip 4` with the run tool of the bot-sessions MCP server, which asks the maintainer to approve the skip."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, _ := runGate(t, e, dir, "["+tc.later+","+tc.failed+"]")
			var got struct{ Reason string }
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("stdout %q: %v", stdout, err)
			}
			if !strings.HasSuffix(got.Reason, "\n"+tc.want) {
				t.Errorf("reason = %q, want it to end with %q", got.Reason, tc.want)
			}
		})
	}
}

// stubFindJob makes roborev list hold job, or lack every job when job is
// the zero Job.
func stubFindJob(t *testing.T, e *env, job roborev.Job) {
	t.Helper()
	e.findJob = func(_ *env, _ string, id int) (roborev.Job, error) {
		if job.ID != id {
			return roborev.Job{}, fmt.Errorf("%w: job %d", roborev.ErrJobMissing, id)
		}
		return job, nil
	}
}

func runSkip(t *testing.T, e *env, dir string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := e.run([]string{"-C", dir, "review-gate", "--skip", "4"}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestReviewGateSkip(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "feat/x")
	jobs := `[{"id":4,"status":"failed","closed":false,"git_ref":"abc"}]`
	stubFindJob(t, e, roborev.Job{ID: 4, Status: "failed", GitRef: "abc"})
	if stdout, _ := runGate(t, e, dir, jobs); !strings.Contains(stdout, `"block"`) {
		t.Fatalf("stdout = %q, want a block before the skip", stdout)
	}
	for range 2 {
		code, stdout, stderr := runSkip(t, e, dir)
		if want := "Job 4 is skipped. The review gate stops blocking on it.\n"; code != 0 || stdout != want || stderr != "" {
			t.Errorf("skip = %d, %q, %q, want 0, %q, empty", code, stdout, stderr, want)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, ".git", "bot-sessions-skipped-jobs"))
	if err != nil || string(data) != "4\n" {
		t.Errorf("skip file = %q, %v, want %q", data, err, "4\n")
	}
	if stdout, stderr := runGate(t, e, dir, jobs); stdout != "" || stderr != "" {
		t.Errorf("stdout = %q, stderr = %q, want both empty after the skip", stdout, stderr)
	}
}

func TestReviewGateSkipRefuses(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "feat/x")
	for _, tc := range []struct {
		name string
		job  roborev.Job
		want string
	}{
		{"done job", roborev.Job{ID: 4, Status: "done"}, "bot-sessions review-gate: job 4 is done; --skip skips only a failed job\n"},
		{"queued job", roborev.Job{ID: 4, Status: "queued"}, "bot-sessions review-gate: job 4 is queued; --skip skips only a failed job\n"},
		{"missing job", roborev.Job{}, "bot-sessions review-gate: job 4 is missing from roborev list on branch feat/x\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubFindJob(t, e, tc.job)
			code, stdout, stderr := runSkip(t, e, dir)
			if code != 1 || stdout != "" || stderr != tc.want {
				t.Errorf("skip = %d, %q, %q, want 1, empty, %q", code, stdout, stderr, tc.want)
			}
			if _, err := os.Stat(filepath.Join(dir, ".git", "bot-sessions-skipped-jobs")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("skip file: %v, want it missing", err)
			}
		})
	}
}

func TestReviewGateAllowsWhenRoborevFails(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	stdout, stderr := runGate(t, e, gateRepo(t, e, "feat/x"), "")
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	want := "bot-sessions review-gate: roborev list: exit status 1: daemon not running\n"
	if stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

func TestReviewGateUsesOriginDefaultBranch(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "trunk")
	mustGit(t, dir, "update-ref", "refs/remotes/origin/trunk", "HEAD")
	mustGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	if stdout, _ := runGate(t, e, dir, `[{"id":5,"status":"done","closed":false}]`); stdout != "" {
		t.Errorf("stdout = %q, want empty on origin's default branch", stdout)
	}
	mustGit(t, dir, "checkout", "-q", "main")
	if stdout, _ := runGate(t, e, dir, `[{"id":5,"status":"done","closed":false}]`); !strings.Contains(stdout, `"block"`) {
		t.Errorf("stdout = %q, want a block on main when origin's default is trunk", stdout)
	}
}

func TestReviewGateUsesUpstreamDefaultBranch(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "trunk")
	mustGit(t, dir, "remote", "add", "upstream", "https://github.com/o/r.git")
	mustGit(t, dir, "update-ref", "refs/remotes/upstream/trunk", "HEAD")
	mustGit(t, dir, "symbolic-ref", "refs/remotes/upstream/HEAD", "refs/remotes/upstream/trunk")
	mustGit(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	mustGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	if stdout, _ := runGate(t, e, dir, `[{"id":5,"status":"done","closed":false}]`); stdout != "" {
		t.Errorf("stdout = %q, want empty on upstream's default branch", stdout)
	}
	mustGit(t, dir, "checkout", "-q", "-b", "feat/x")
	if stdout, _ := runGate(t, e, dir, `[{"id":5,"status":"done","closed":false}]`); !strings.Contains(stdout, `"block"`) {
		t.Errorf("stdout = %q, want a block on a feature branch", stdout)
	}
}

func TestBranchGateReason(t *testing.T) {
	t.Parallel()
	head := "abcdef0123456789"
	ref, prRef := "branch-review:"+head, "pr-review:"+head
	prDone := roborev.Job{ID: 20, Status: "done", Closed: true, GitRef: prRef}
	fix := afterFix{draft: "plans/14.pr.md", submit: "SUBMIT", restart: "RESTART"}
	afterFixText := "update `plans/14.pr.md` in the main worktree when the title or body changes, run `SUBMIT` with the run tool of the bot-sessions MCP server, then show `RESTART` in a fenced code block and run it with the run tool. If `bot-sessions submit` or `bot-sessions restart` fails, ask the maintainer"
	for _, tc := range []struct {
		name  string
		jobs  []roborev.Job
		dirty bool
		want  string
		fix   afterFix
	}{
		{"closed reviews of HEAD", []roborev.Job{{ID: 3, Status: "done", Closed: true, GitRef: ref}, prDone}, false, "", afterFix{}},
		{"open reviews of HEAD", []roborev.Job{{ID: 3, Status: "done", GitRef: ref}, {ID: 4, Status: "done", GitRef: prRef}}, false, "", afterFix{}},
		{"newer review after a failed one", []roborev.Job{{ID: 3, Status: "failed", Closed: true, GitRef: ref}, {ID: 4, Status: "done", Closed: true, GitRef: ref}, prDone}, false, "", afterFix{}},
		{"no review", []roborev.Job{{ID: 2, Status: "done", Closed: true, GitRef: head}}, false, "HEAD abcdef0 lacks a branch review.", afterFix{}},
		{"only the diff review", []roborev.Job{{ID: 3, Status: "done", Closed: true, GitRef: ref}}, false, "HEAD abcdef0 lacks a branch review.", afterFix{}},
		{"only the pull request review", []roborev.Job{prDone}, false, "HEAD abcdef0 lacks a branch review.", afterFix{}},
		{"review of an older commit", []roborev.Job{{ID: 2, Status: "done", Closed: true, GitRef: "branch-review:0123"}, prDone}, false, "HEAD abcdef0 lacks a branch review.", afterFix{}},
		{"failed review", []roborev.Job{{ID: 4, Status: "done", Closed: true, GitRef: ref}, {ID: 6, Status: "failed", Closed: true, GitRef: ref}, prDone}, false, "Branch review job 6 of HEAD abcdef0 ended with status failed.", afterFix{}},
		{"failed pull request review", []roborev.Job{{ID: 4, Status: "done", Closed: true, GitRef: ref}, {ID: 6, Status: "failed", Closed: true, GitRef: prRef}}, false, "Pull request review job 6 of HEAD abcdef0 ended with status failed.", afterFix{}},
		{"skipped failed review", []roborev.Job{{ID: 5, Status: "failed", GitRef: ref}, prDone}, false, "", afterFix{}},
		{"running review", []roborev.Job{{ID: 6, Status: "running", GitRef: ref}, prDone}, false, "Branch review job 6 of HEAD abcdef0 is running.", afterFix{}},
		{"running pull request review", []roborev.Job{{ID: 3, Status: "done", Closed: true, GitRef: ref}, {ID: 6, Status: "running", GitRef: prRef}}, false, "Pull request review job 6 of HEAD abcdef0 is running.", afterFix{}},
		{"both reviews running", []roborev.Job{{ID: 6, Status: "running", GitRef: ref}, {ID: 7, Status: "queued", GitRef: prRef}}, false, "- Branch review job 6 of HEAD abcdef0 is running.\n- Pull request review job 7 of HEAD abcdef0 is queued.", afterFix{}},
		{"review with another status", []roborev.Job{{ID: 7, Status: "skipped", GitRef: ref}, prDone}, false, "Branch review job 7 of HEAD abcdef0 ended with status skipped.", afterFix{}},
		{"uncommitted changes", []roborev.Job{{ID: 3, Status: "done", Closed: true, GitRef: ref}, prDone}, true, "The worktree has uncommitted changes.", afterFix{}},
		{"no review after a fix", []roborev.Job{{ID: 2, Status: "done", Closed: true, GitRef: "branch-review:0123"}}, false, "HEAD abcdef0 lacks a branch review, and this session already reviewed the branch. A new review session reviews the branch. After each commit review is closed, " + afterFixText, fix},
		{"uncommitted fix", []roborev.Job{{ID: 2, Status: "done", Closed: true, GitRef: "branch-review:0123"}}, true, "The worktree has uncommitted changes. Commit each fix, and after each commit review is closed, " + afterFixText, fix},
		{"closed reviews of HEAD after a fix", []roborev.Job{{ID: 3, Status: "done", Closed: true, GitRef: ref}, prDone}, false, "", fix},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := branchGateReason(tc.jobs, map[int]bool{5: true}, head, tc.dirty, tc.fix, time.Time{}, "")
			if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
				t.Errorf("reason = %q, want one with %q", got, tc.want)
			}
		})
	}
}

func TestReviewGateBranchBlocks(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	started := time.Now().Add(-time.Hour)
	reviewed := started.Add(time.Minute).UTC().Format(time.RFC3339)
	for _, tc := range []struct{ name, jobs, last string }{
		{"missing", `[]`, ""},
		{"failed", `[{"id":5,"status":"failed","closed":true,"git_ref":"branch-review:HEAD","error":"agent: claude exited: exit status 1"},{"id":6,"status":"done","closed":true,"git_ref":"pr-review:HEAD"}]`, ""},
		{"dirty", `[]`, ""},
		{"fixed", `[{"id":4,"status":"done","closed":true,"git_ref":"pr-review:0123","enqueued_at":"` + reviewed + `"}]`, ""},
		{"stuck", `[{"id":5,"status":"queued","git_ref":"branch-review:HEAD","enqueued_at":"` + gateTime(10*time.Minute) + `"},{"id":6,"status":"done","closed":true,"git_ref":"pr-review:HEAD"}]`, "Job 5 is queued."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := gateRepo(t, e, "feat/x")
			head := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
			if tc.name == "dirty" {
				writeFile(t, dir+"/a.txt", "a\n")
			}
			if tc.name == "fixed" {
				addRecord(t, e, session.Session{Issue: 14, Mode: "review", Worktree: dir, Started: started})
			}
			if tc.name == "stuck" {
				addRecord(t, e, session.Session{Issue: 14, Mode: "review", Worktree: dir, Started: gateNow.Add(time.Hour)})
				e.listBranchPRs = func(*env, string, string, string) ([]gh.BranchPR, error) { return []gh.BranchPR{{Number: 20}}, nil }
				e.fetchPRHead = func(*env, string, string, int) (gh.Head, error) {
					return gh.Head{Branch: "feat/x", SHA: head, Base: "main", Mergeable: "UNKNOWN"}, nil
				}
			}
			stdout, stderr := runGateSaying(t, e, dir, strings.ReplaceAll(tc.jobs, "review:HEAD", "review:"+head), tc.last, "--branch")
			if stderr != "" {
				t.Errorf("stderr = %q", stderr)
			}
			var got struct{ Decision, Reason string }
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("stdout %q: %v", stdout, err)
			}
			if got.Decision != "block" {
				t.Errorf("decision = %q, want block", got.Decision)
			}
			worktrees, err := e.git.WorktreePaths(dir)
			if err != nil {
				t.Fatal(err)
			}
			reason := strings.ReplaceAll(got.Reason, shellQuote(filepath.FromSlash(worktrees[0])), "MAIN")
			assertGolden(t, "review-gate-branch-"+tc.name, strings.ReplaceAll(reason, head[:7], "HEADSHA"))
		})
	}
}

func TestReviewGateBranchLocalCopyFails(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "feat/x")
	head := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	addRecord(t, e, session.Session{Issue: 14, Mode: "review", Worktree: dir, Started: time.Now()})
	e.listBranchPRs = func(_ *env, _, _, _ string) ([]gh.BranchPR, error) {
		return nil, errors.New("database is locked")
	}
	jobs := `[{"id":1,"status":"done","closed":true,"git_ref":"branch-review:` + head + `"},{"id":2,"status":"done","closed":true,"git_ref":"pr-review:` + head + `"}]`
	stdout, stderr := runGate(t, e, dir, jobs, "--branch")
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if want := "bot-sessions review-gate: reading feat/x's open pull requests from the local copy: database is locked\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

func TestReviewGateBranchChecksPR(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(h *gh.Head)
		err    error
		reason []string
		stderr string
	}{
		{name: "passing"},
		{name: "head differs", change: func(h *gh.Head) { h.SHA = "0123abcdef" },
			reason: []string{"- PR #20's head is 0123abc, and HEAD is HEADSHA. Run `bot-sessions -C MAIN submit 14` with the run tool of the bot-sessions MCP server to push HEAD. If `bot-sessions submit` fails, ask the maintainer"}},
		{name: "running", change: func(h *gh.Head) {
			h.Checks = append(h.Checks, gh.Check{Name: "check (ubuntu-latest)", Status: "IN_PROGRESS"})
		}, reason: []string{"- CI checks on HEAD HEADSHA are still running: check (ubuntu-latest). Wait for them with `bot-sessions -C MAIN info 20 --watch`."}},
		{name: "failed", change: func(h *gh.Head) {
			h.Checks = append(h.Checks, gh.Check{Name: "check (windows-latest)", Status: "COMPLETED", Conclusion: "FAILURE", URL: "https://github.com/o/r/actions/runs/77/job/8"})
		}, reason: []string{
			"- CI checks on HEAD HEADSHA failed: check (windows-latest). Read each failure at `bot-sessions -C MAIN info 20 --log-failed`. Fix each failure in new commits, and after each commit review is closed, ",
			"run `bot-sessions -C MAIN submit 14` with the run tool of the bot-sessions MCP server, then show `bot-sessions -C MAIN restart 14 --reason \"<what was fixed>\"`",
		}},
		{name: "failed outside Actions", change: func(h *gh.Head) {
			h.Checks = append(h.Checks, gh.Check{Name: "ci/external", State: "ERROR"})
		}, reason: []string{"- CI checks on HEAD HEADSHA failed: ci/external. Read the failures with `bot-sessions -C MAIN info 20`. Fix each failure"}},
		{name: "conflict", change: func(h *gh.Head) { h.Base, h.Mergeable = "dev", "CONFLICTING" },
			reason: []string{"- PR #20 conflicts with dev. Run `git fetch origin` and `git merge origin/dev`, and resolve each conflict in the merge commit. After the commit review is closed, "}},
		{name: "conflicts unknown", change: func(h *gh.Head) { h.Mergeable = "UNKNOWN" },
			reason: []string{"- GitHub is still checking PR #20 for conflicts with main. Wait a minute, then run `bot-sessions -C MAIN info 20` and read its Mergeable line."}},
		{name: "gh fails", err: errors.New("gh pr view: exit status 1"), stderr: "bot-sessions review-gate: PR #20: gh pr view: exit status 1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := testEnv(t, t.TempDir())
			dir := gateRepo(t, e, "feat/x")
			head := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
			addRecord(t, e, session.Session{Issue: 14, Mode: "review", Worktree: dir, Started: time.Now()})
			e.listBranchPRs = func(_ *env, _, _, branch string) ([]gh.BranchPR, error) {
				if branch != "feat/x" {
					t.Errorf("branch = %q, want feat/x", branch)
				}
				return []gh.BranchPR{{Number: 20}}, nil
			}
			e.fetchPRHead = func(_ *env, _, _ string, pr int) (gh.Head, error) {
				h := gh.Head{Branch: "feat/x", SHA: head, Base: "main", Mergeable: "MERGEABLE",
					Checks: []gh.Check{{Name: "lint", Status: "COMPLETED", Conclusion: "SUCCESS"}}}
				if tc.change != nil {
					tc.change(&h)
				}
				return h, tc.err
			}
			jobs := `[{"id":1,"status":"done","closed":true,"git_ref":"branch-review:` + head + `"},{"id":2,"status":"done","closed":true,"git_ref":"pr-review:` + head + `"}]`
			stdout, stderr := runGate(t, e, dir, jobs, "--branch")
			if stderr != tc.stderr {
				t.Errorf("stderr = %q, want %q", stderr, tc.stderr)
			}
			if tc.reason == nil {
				if stdout != "" {
					t.Errorf("stdout = %q, want the turn to end", stdout)
				}
				return
			}
			var got struct{ Decision, Reason string }
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("stdout %q: %v", stdout, err)
			}
			worktrees, err := e.git.WorktreePaths(dir)
			if err != nil {
				t.Fatal(err)
			}
			reason := strings.ReplaceAll(got.Reason, shellQuote(filepath.FromSlash(worktrees[0])), "MAIN")
			reason = strings.ReplaceAll(reason, head[:7], "HEADSHA")
			const opening = "This review session hands over the pull request only after its CI run on HEAD passes and its branch merges into its base branch without conflicts. Keep the turn going and send the maintainer nothing until then.\n"
			if got.Decision != "block" || !strings.HasPrefix(reason, opening) {
				t.Errorf("decision = %q, reason = %q, want block and %q first", got.Decision, reason, opening)
			}
			for _, part := range tc.reason {
				if !strings.Contains(reason, part) {
					t.Errorf("reason = %q, want it to contain %q", reason, part)
				}
			}
		})
	}
}

func TestReviewGateBranchAllowsRestartedSession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, tc := range []struct {
		name      string
		restarted bool
		jobs      string
		block     bool
	}{
		{"restarted", true, `[]`, false},
		{"restarted with a queued commit review", true, `[{"id":6,"status":"queued"}]`, true},
		{"not restarted", false, `[]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := gateRepo(t, e, "feat/x")
			addRecord(t, e, withState(session.Session{Issue: 14, Mode: "review", Worktree: dir, Started: time.Now()}, recordState{restarted: tc.restarted}))
			stdout, stderr := runGate(t, e, dir, tc.jobs, "--branch")
			if stderr != "" {
				t.Errorf("stderr = %q", stderr)
			}
			if got := strings.Contains(stdout, `"block"`); got != tc.block {
				t.Errorf("stdout = %q, want block = %v", stdout, tc.block)
			}
			if tc.restarted && strings.Contains(stdout, "branch review") {
				t.Errorf("stdout = %q, want only the commit review's line", stdout)
			}
		})
	}
}

func TestReviewGateBranchAllowsClosedReviewOfHead(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "feat/x")
	head := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	diffReview := `{"id":5,"status":"done","closed":true,"git_ref":"branch-review:` + head + `"}`
	prReview := `{"id":6,"status":"done","closed":true,"git_ref":"pr-review:` + head + `"}`
	if stdout, stderr := runGate(t, e, dir, "["+diffReview+","+prReview+`,{"id":4,"status":"done","closed":true}]`, "--branch"); stdout != "" || stderr != "" {
		t.Errorf("stdout = %q, stderr = %q, want both empty", stdout, stderr)
	}
	if stdout, _ := runGate(t, e, dir, "["+diffReview+"]", "--branch"); !strings.Contains(stdout, `"block"`) {
		t.Errorf("stdout = %q, want a block without the pull request review", stdout)
	}
	if stdout, _ := runGate(t, e, dir, "["+diffReview+`,{"id":6,"status":"done","closed":false,"git_ref":"pr-review:`+head+`"}]`, "--branch"); !strings.Contains(stdout, `"block"`) {
		t.Errorf("stdout = %q, want a block while the pull request review is open", stdout)
	}
}

func TestReviewGateBranchAllowsSkippedReviewOfHead(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "feat/x")
	head := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	jobs := `[{"id":5,"status":"failed","closed":false,"git_ref":"branch-review:` + head + `"},{"id":6,"status":"done","closed":true,"git_ref":"pr-review:` + head + `"}]`
	if stdout, _ := runGate(t, e, dir, jobs, "--branch"); !strings.Contains(stdout, `"block"`) {
		t.Errorf("stdout = %q, want a block before the skip", stdout)
	}
	writeFile(t, filepath.Join(dir, ".git", "bot-sessions-skipped-jobs"), "5\n")
	if stdout, stderr := runGate(t, e, dir, jobs, "--branch"); stdout != "" || stderr != "" {
		t.Errorf("stdout = %q, stderr = %q, want both empty after the skip", stdout, stderr)
	}
}
