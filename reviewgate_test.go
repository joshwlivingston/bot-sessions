package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/roborev"
)

// gateRepo makes a repository with one commit on main and checks out
// branch.
func gateRepo(t *testing.T, branch string) string {
	t.Helper()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q", "-b", "main")
	mustGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init")
	if branch != "main" {
		mustGit(t, dir, "checkout", "-q", "-b", branch)
	}
	return dir
}

// runGate runs review-gate in dir with roborev listing jobs, or failing
// when jobs is nil.
func runGate(t *testing.T, dir, jobs string, flags ...string) (string, string) {
	t.Helper()
	oldList, oldStdin := listReviews, stdin
	t.Cleanup(func() { listReviews, stdin = oldList, oldStdin })
	listReviews = func(got string, _ ...string) ([]roborev.Job, error) {
		if got != dir {
			t.Errorf("roborev ran in %q, want %q", got, dir)
		}
		if jobs == "" {
			return nil, errors.New("exit status 1: daemon not running")
		}
		return decodeJobs(t, jobs), nil
	}
	input, _ := json.Marshal(map[string]any{"cwd": dir, "hook_event_name": "Stop", "stop_hook_active": true})
	stdin = bytes.NewReader(input)
	var stdout, stderr bytes.Buffer
	if code := run(append([]string{"review-gate"}, flags...), &stdout, &stderr); code != 0 {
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
	dir := gateRepo(t, "feat/x")
	for _, tc := range []struct{ name, jobs string }{
		{"running", `[{"id":7,"status":"running","closed":false},{"id":6,"status":"done","closed":true}]`},
		{"queued", `[{"id":8,"status":"queued"}]`},
		{"done-open", `[{"id":5,"status":"done","closed":false}]`},
		{"failed-open", `[{"id":4,"status":"failed","closed":false}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr := runGate(t, dir, tc.jobs)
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

func TestReviewGateAllows(t *testing.T) {
	closed := `[{"id":6,"status":"done","closed":true},{"id":3,"status":"failed","closed":true}]`
	open := `[{"id":5,"status":"done","closed":false}]`
	detached := gateRepo(t, "main")
	mustGit(t, detached, "checkout", "-q", "--detach")
	for _, tc := range []struct{ name, dir, jobs string }{
		{"every job closed", gateRepo(t, "feat/x"), closed},
		{"no jobs", gateRepo(t, "feat/x"), `[]`},
		{"default branch", gateRepo(t, "main"), open},
		{"detached HEAD", detached, open},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr := runGate(t, tc.dir, tc.jobs)
			if stdout != "" || stderr != "" {
				t.Errorf("stdout = %q, stderr = %q, want both empty", stdout, stderr)
			}
		})
	}
}

func TestReviewGateAllowsWhenRoborevFails(t *testing.T) {
	stdout, stderr := runGate(t, gateRepo(t, "feat/x"), "")
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	want := "bot-sessions review-gate: roborev list: exit status 1: daemon not running\n"
	if stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

func TestReviewGateUsesOriginDefaultBranch(t *testing.T) {
	dir := gateRepo(t, "trunk")
	mustGit(t, dir, "update-ref", "refs/remotes/origin/trunk", "HEAD")
	mustGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	if stdout, _ := runGate(t, dir, `[{"id":5,"status":"done","closed":false}]`); stdout != "" {
		t.Errorf("stdout = %q, want empty on origin's default branch", stdout)
	}
	mustGit(t, dir, "checkout", "-q", "main")
	if stdout, _ := runGate(t, dir, `[{"id":5,"status":"done","closed":false}]`); !strings.Contains(stdout, `"block"`) {
		t.Errorf("stdout = %q, want a block on main when origin's default is trunk", stdout)
	}
}

func TestReviewGateUsesUpstreamDefaultBranch(t *testing.T) {
	dir := gateRepo(t, "trunk")
	mustGit(t, dir, "remote", "add", "upstream", "https://github.com/o/r.git")
	mustGit(t, dir, "update-ref", "refs/remotes/upstream/trunk", "HEAD")
	mustGit(t, dir, "symbolic-ref", "refs/remotes/upstream/HEAD", "refs/remotes/upstream/trunk")
	mustGit(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	mustGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	if stdout, _ := runGate(t, dir, `[{"id":5,"status":"done","closed":false}]`); stdout != "" {
		t.Errorf("stdout = %q, want empty on upstream's default branch", stdout)
	}
	mustGit(t, dir, "checkout", "-q", "-b", "feat/x")
	if stdout, _ := runGate(t, dir, `[{"id":5,"status":"done","closed":false}]`); !strings.Contains(stdout, `"block"`) {
		t.Errorf("stdout = %q, want a block on a feature branch", stdout)
	}
}

func TestBranchGateReason(t *testing.T) {
	head := "abcdef0123456789"
	ref := "branch-review:" + head
	for _, tc := range []struct {
		name  string
		jobs  []roborev.Job
		dirty bool
		want  string
	}{
		{"closed review of HEAD", []roborev.Job{{ID: 3, Status: "done", Closed: true, GitRef: ref}}, false, ""},
		{"open review of HEAD", []roborev.Job{{ID: 3, Status: "done", GitRef: ref}}, false, ""},
		{"newer review after a failed one", []roborev.Job{{ID: 3, Status: "failed", Closed: true, GitRef: ref}, {ID: 4, Status: "done", Closed: true, GitRef: ref}}, false, ""},
		{"no review", []roborev.Job{{ID: 2, Status: "done", Closed: true, GitRef: head}}, false, "HEAD abcdef0 lacks a branch review."},
		{"review of an older commit", []roborev.Job{{ID: 2, Status: "done", Closed: true, GitRef: "branch-review:0123"}}, false, "HEAD abcdef0 lacks a branch review."},
		{"failed review", []roborev.Job{{ID: 4, Status: "done", Closed: true, GitRef: ref}, {ID: 5, Status: "failed", Closed: true, GitRef: ref}}, false, "Branch review job 5 of HEAD abcdef0 ended with status failed."},
		{"running review", []roborev.Job{{ID: 6, Status: "running", GitRef: ref}}, false, "Branch review job 6 of HEAD abcdef0 is running."},
		{"review with another status", []roborev.Job{{ID: 7, Status: "skipped", GitRef: ref}}, false, "Branch review job 7 of HEAD abcdef0 ended with status skipped."},
		{"uncommitted changes", []roborev.Job{{ID: 3, Status: "done", Closed: true, GitRef: ref}}, true, "The worktree has uncommitted changes."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := branchGateReason(tc.jobs, head, tc.dirty)
			if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
				t.Errorf("reason = %q, want one with %q", got, tc.want)
			}
		})
	}
}

func TestReviewGateBranchBlocks(t *testing.T) {
	for _, tc := range []struct{ name, jobs string }{
		{"missing", `[]`},
		{"failed", `[{"id":5,"status":"failed","closed":true,"git_ref":"branch-review:HEAD"}]`},
		{"dirty", `[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := gateRepo(t, "feat/x")
			head := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
			if tc.name == "dirty" {
				writeFile(t, dir+"/a.txt", "a\n")
			}
			stdout, stderr := runGate(t, dir, strings.ReplaceAll(tc.jobs, "branch-review:HEAD", "branch-review:"+head), "--branch")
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
			assertGolden(t, "review-gate-branch-"+tc.name, strings.ReplaceAll(got.Reason, head[:7], "HEADSHA"))
		})
	}
}

func TestReviewGateBranchAllowsClosedReviewOfHead(t *testing.T) {
	dir := gateRepo(t, "feat/x")
	head := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	jobs := `[{"id":5,"status":"done","closed":true,"git_ref":"branch-review:` + head + `"},{"id":4,"status":"done","closed":true}]`
	if stdout, stderr := runGate(t, dir, jobs, "--branch"); stdout != "" || stderr != "" {
		t.Errorf("stdout = %q, stderr = %q, want both empty", stdout, stderr)
	}
	if stdout, _ := runGate(t, dir, `[{"id":5,"status":"done","closed":false,"git_ref":"branch-review:`+head+`"}]`, "--branch"); !strings.Contains(stdout, `"block"`) {
		t.Errorf("stdout = %q, want a block while the branch review is open", stdout)
	}
}
