package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// gateRepo makes a repository with one commit on main and checks out
// branch.
func gateRepo(t *testing.T, branch string) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init")
	if branch != "main" {
		git(t, dir, "checkout", "-q", "-b", branch)
	}
	return dir
}

// runGate runs review-gate in dir with roborev listing jobs, or failing
// when jobs is nil.
func runGate(t *testing.T, dir, jobs string) (string, string) {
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
	if code := run([]string{"review-gate"}, &stdout, &stderr); code != 0 {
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
	git(t, detached, "checkout", "-q", "--detach")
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
	git(t, dir, "update-ref", "refs/remotes/origin/trunk", "HEAD")
	git(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	if stdout, _ := runGate(t, dir, `[{"id":5,"status":"done","closed":false}]`); stdout != "" {
		t.Errorf("stdout = %q, want empty on origin's default branch", stdout)
	}
	git(t, dir, "checkout", "-q", "main")
	if stdout, _ := runGate(t, dir, `[{"id":5,"status":"done","closed":false}]`); !strings.Contains(stdout, `"block"`) {
		t.Errorf("stdout = %q, want a block on main when origin's default is trunk", stdout)
	}
}

func TestReviewGateUsesUpstreamDefaultBranch(t *testing.T) {
	dir := gateRepo(t, "trunk")
	writeFile(t, filepath.Join(dir, configFile), `{"upstreamRemote": "upstream"}`)
	git(t, dir, "update-ref", "refs/remotes/upstream/trunk", "HEAD")
	git(t, dir, "symbolic-ref", "refs/remotes/upstream/HEAD", "refs/remotes/upstream/trunk")
	git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	git(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	if stdout, _ := runGate(t, dir, `[{"id":5,"status":"done","closed":false}]`); stdout != "" {
		t.Errorf("stdout = %q, want empty on upstream's default branch", stdout)
	}
	git(t, dir, "checkout", "-q", "-b", "feat/x")
	if stdout, _ := runGate(t, dir, `[{"id":5,"status":"done","closed":false}]`); !strings.Contains(stdout, `"block"`) {
		t.Errorf("stdout = %q, want a block on a feature branch", stdout)
	}
}
