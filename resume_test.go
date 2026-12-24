package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func runResumeCode(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"resume"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// resumeRepo returns an env for a repository whose issue 14 had a plan
// session in a worktree on branch, with one commit there, and that
// session's worktree and last commit. The conversation records them.
func resumeRepo(t *testing.T, branch string) (e *env, dir, wt, head string, argvs *[][]string) {
	t.Helper()
	dir = newStartRepo(t)
	e = testEnv(t, dir)
	argvs = fakeStart(t, e, "windows")
	wt = branchWorktree(t, e, dir, 14, "feat/x")
	commitAll(t, wt, "work")
	head = strings.TrimSpace(mustGit(t, wt, "rev-parse", "HEAD"))
	if err := e.updateConversations(func(c map[int]conversation) {
		c[14] = conversation{Mode: "plan", Worktree: wt, ID: "conv-1", Branch: branch, Commit: head}
	}); err != nil {
		t.Fatal(err)
	}
	return e, dir, wt, head, argvs
}

// assertResumed checks that resume opened one tab in wt that continues
// conv-1 in plan mode, with flags after the mode, under the session's
// original Remote Control name.
func assertResumed(t *testing.T, e *env, dir, wt string, argvs [][]string, flags string) {
	t.Helper()
	if len(argvs) != 1 {
		t.Fatalf("tabs = %q, want one", argvs)
	}
	argv := strings.Join(argvs[0], " ")
	title := filepath.Base(dir) + "/14 (plan)"
	want := "bot-sessions -C " + wt + " session --issue 14 --mode plan " + flags + "--resume conv-1 -- claude"
	if !strings.Contains(argv, want) || !strings.HasSuffix(argv, " --remote-control="+title+" --name "+title) {
		t.Errorf("tab = %q, want %q and Remote Control as %q without a prompt", argv, want, title)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("worktree: %v", err)
	}
	if ok, err := e.worktreeRegistered(dir, wt); err != nil || !ok {
		t.Errorf("git lists %s: %v, %v, want true", wt, ok, err)
	}
}

func TestResumeAfterEndAddsTheWorktreeOnItsBranch(t *testing.T) {
	e, dir, wt, head, argvs := resumeRepo(t, "feat/x")
	mustGit(t, dir, "worktree", "remove", "--force", wt)
	code, stdout, stderr := runResumeCode(e, "14")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "started " + filepath.Base(dir) + "/14 (plan)\nattach with: bot-sessions attach 14\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	assertResumed(t, e, dir, wt, *argvs, "")
	if got := mustGit(t, wt, "symbolic-ref", "--short", "HEAD"); got != "feat/x\n" {
		t.Errorf("branch = %q, want feat/x", got)
	}
	if got := strings.TrimSpace(mustGit(t, wt, "rev-parse", "HEAD")); got != head {
		t.Errorf("HEAD = %q, want %q", got, head)
	}
}

func TestResumeReusesTheWorktreeOfASessionThatEndedWithoutBotSessions(t *testing.T) {
	e, dir, wt, _, argvs := resumeRepo(t, "")
	writeFile(t, filepath.Join(wt, "wip.txt"), "unsaved\n")
	if code, _, stderr := runResumeCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	assertResumed(t, e, dir, wt, *argvs, "")
	if got := readFile(t, filepath.Join(wt, "wip.txt")); got != "unsaved\n" {
		t.Errorf("wip.txt = %q, want the uncommitted file", got)
	}
}

func TestResumeReplacesTheRecordOfAStoppedSession(t *testing.T) {
	e, dir, wt, _, argvs := resumeRepo(t, "feat/x")
	addRecord(t, e, session.Session{Issue: 14, Mode: "plan", Worktree: wt, Started: time.Now(), Error: "stopped"})
	if code, _, stderr := runResumeCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	assertResumed(t, e, dir, wt, *argvs, "--replace ")
}

func TestResumeTakesTheBranchFromOrigin(t *testing.T) {
	e, dir, wt, head, argvs := resumeRepo(t, "feat/x")
	mustGit(t, wt, "push", "-q", "origin", "feat/x")
	mustGit(t, dir, "worktree", "remove", "--force", wt)
	mustGit(t, dir, "branch", "-D", "feat/x")
	mustGit(t, dir, "update-ref", "-d", "refs/remotes/origin/feat/x")
	if code, _, stderr := runResumeCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	assertResumed(t, e, dir, wt, *argvs, "")
	if got := mustGit(t, wt, "symbolic-ref", "--short", "HEAD"); got != "feat/x\n" {
		t.Errorf("branch = %q, want feat/x", got)
	}
	if got := strings.TrimSpace(mustGit(t, wt, "rev-parse", "HEAD")); got != head {
		t.Errorf("HEAD = %q, want %q", got, head)
	}
}

func TestResumeRefusesABranchThatOnlyMatchesByName(t *testing.T) {
	e, dir, wt, head, argvs := resumeRepo(t, "feat/x")
	mustGit(t, dir, "push", "-q", "origin", "refs/remotes/origin/main:refs/heads/feat/x")
	mustGit(t, dir, "worktree", "remove", "--force", wt)
	mustGit(t, dir, "branch", "-D", "feat/x")
	code, _, stderr := runResumeCode(e, "14")
	if want := "bot-sessions resume: #14's branch feat/x with commit " + head + " is gone locally and on origin\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) || len(*argvs) != 0 {
		t.Errorf("worktree %v, tabs %q, want neither", err, *argvs)
	}
}

func TestResumeAddsAPlanSessionDetachedAtItsCommit(t *testing.T) {
	e, dir, wt, head, argvs := resumeRepo(t, "")
	mustGit(t, dir, "worktree", "remove", "--force", wt)
	if code, _, stderr := runResumeCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	assertResumed(t, e, dir, wt, *argvs, "")
	if got := strings.TrimSpace(mustGit(t, wt, "rev-parse", "HEAD")); got != head {
		t.Errorf("HEAD = %q, want %q", got, head)
	}
	if got := strings.TrimSpace(mustGit(t, wt, "rev-parse", "--abbrev-ref", "HEAD")); got != "HEAD" {
		t.Errorf("branch = %q, want a detached HEAD", got)
	}
}

func TestResumeRefusesARunningSession(t *testing.T) {
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	wt, _, _ := runningSession(t, e, dir, 14, "build", "feat/x")
	if err := e.updateConversations(func(c map[int]conversation) {
		c[14] = conversation{Mode: "build", Worktree: wt, ID: "conv-1"}
	}); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runResumeCode(e, "14")
	if want := "bot-sessions resume: #14's build session still runs in " + wt + "; attach with bot-sessions attach 14\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	code, _, stderr = runResumeCode(e, "15")
	if want := "bot-sessions resume: #15 has no recorded session to resume\n"; code != 1 || stderr != want {
		t.Errorf("issue without a session: exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("tabs = %q, want none", *argvs)
	}
}

func TestResumeNamesALocalBranchThatLacksTheCommit(t *testing.T) {
	e, dir, wt, head, argvs := resumeRepo(t, "feat/x")
	mustGit(t, wt, "push", "-q", "origin", "feat/x")
	mustGit(t, dir, "worktree", "remove", "--force", wt)
	mustGit(t, dir, "branch", "-f", "feat/x", "refs/remotes/origin/main")
	code, _, stderr := runResumeCode(e, "14")
	if want := "bot-sessions resume: #14's local branch feat/x lacks commit " + head + ", which origin/feat/x holds; delete or reset the local branch, then run bot-sessions resume 14\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if len(*argvs) != 0 {
		t.Errorf("tabs = %q, want none", *argvs)
	}
}
