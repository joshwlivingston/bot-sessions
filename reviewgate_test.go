package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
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
	listReviews = func(got string, _ ...string) ([]byte, error) {
		if got != dir {
			t.Errorf("roborev ran in %q, want %q", got, dir)
		}
		if jobs == "" {
			return nil, errors.New("exit status 1: daemon not running")
		}
		return []byte(jobs), nil
	}
	input, _ := json.Marshal(map[string]any{"cwd": dir, "hook_event_name": "Stop", "stop_hook_active": true})
	stdin = bytes.NewReader(input)
	var stdout, stderr bytes.Buffer
	if code := run(append([]string{"review-gate"}, flags...), &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr.String())
	}
	return stdout.String(), stderr.String()
}

func TestReviewGateBlocks(t *testing.T) {
	dir := gateRepo(t, "feat/x")
	for _, tc := range []struct{ name, jobs string }{
		{"running", `[{"id":7,"status":"running","closed":false},{"id":6,"status":"done","closed":true}]`},
		{"queued", `[{"id":8,"status":"queued"}]`},
		{"done-open", `[{"id":5,"status":"done","closed":false}]`},
		{"failed-open", `[{"id":4,"status":"failed","closed":false,"git_ref":"dba83c31e77cf9bd0c8b929ca90e55655523c0a3","error":"agent: claude exited: exit status 1 (stderr: )"}]`},
		{"failed-branch-open", `[{"id":3,"status":"failed","closed":false,"git_ref":"branch-review:74a9673","error":"agent: claude-code failed stream: stream errors: You've hit your 5-hour limit\n: exit status 1"}]`},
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
	reviewedAgain := `[{"id":5,"status":"done","closed":true,"git_ref":"abc"},{"id":4,"status":"failed","closed":false,"git_ref":"abc"}]`
	open := `[{"id":5,"status":"done","closed":false}]`
	detached := gateRepo(t, "main")
	mustGit(t, detached, "checkout", "-q", "--detach")
	for _, tc := range []struct{ name, dir, jobs string }{
		{"every job closed", gateRepo(t, "feat/x"), closed},
		{"no jobs", gateRepo(t, "feat/x"), `[]`},
		{"failed job reviewed again", gateRepo(t, "feat/x"), reviewedAgain},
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

func TestReviewGateKeepsFailedJobs(t *testing.T) {
	dir := gateRepo(t, "feat/x")
	failed := `{"id":4,"status":"failed","closed":false,"git_ref":"abc"}`
	for _, tc := range []struct{ name, later string }{
		{"later job on another ref", `{"id":5,"status":"done","closed":true,"git_ref":"def"}`},
		{"later job failed too", `{"id":5,"status":"failed","closed":true,"git_ref":"abc"}`},
		{"later job still running", `{"id":5,"status":"running","closed":false,"git_ref":"abc"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, _ := runGate(t, dir, "["+tc.later+","+failed+"]")
			if want := "- Job 4 failed without a review."; !strings.Contains(stdout, want) {
				t.Errorf("stdout = %q, want one with %q", stdout, want)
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
		jobs  []reviewJob
		dirty bool
		want  string
	}{
		{"closed review of HEAD", []reviewJob{{ID: 3, Status: "done", Closed: true, GitRef: ref}}, false, ""},
		{"open review of HEAD", []reviewJob{{ID: 3, Status: "done", GitRef: ref}}, false, ""},
		{"newer review after a failed one", []reviewJob{{ID: 3, Status: "failed", Closed: true, GitRef: ref}, {ID: 4, Status: "done", Closed: true, GitRef: ref}}, false, ""},
		{"no review", []reviewJob{{ID: 2, Status: "done", Closed: true, GitRef: head}}, false, "HEAD abcdef0 lacks a branch review."},
		{"review of an older commit", []reviewJob{{ID: 2, Status: "done", Closed: true, GitRef: "branch-review:0123"}}, false, "HEAD abcdef0 lacks a branch review."},
		{"failed review", []reviewJob{{ID: 4, Status: "done", Closed: true, GitRef: ref}, {ID: 5, Status: "failed", Closed: true, GitRef: ref}}, false, "Branch review job 5 of HEAD abcdef0 ended with status failed."},
		{"running review", []reviewJob{{ID: 6, Status: "running", GitRef: ref}}, false, "Branch review job 6 of HEAD abcdef0 is running."},
		{"review with another status", []reviewJob{{ID: 7, Status: "skipped", GitRef: ref}}, false, "Branch review job 7 of HEAD abcdef0 ended with status skipped."},
		{"uncommitted changes", []reviewJob{{ID: 3, Status: "done", Closed: true, GitRef: ref}}, true, "The worktree has uncommitted changes."},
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
