package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func setIssueStates(t *testing.T, e *env, states map[int]string) {
	t.Helper()
	e.fetchIssueStates = func(*env, string, string, []int) (map[int]string, error) { return states, nil }
}

func setStdin(e *env, input string) {
	e.stdin = strings.NewReader(input)
}

func runPruneCode(t *testing.T, e *env) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := e.run([]string{"prune"}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// setWrapper makes pid the recorded wrapper of the session in worktree.
func setWrapper(t *testing.T, e *env, worktree string, pid int, started time.Time) {
	t.Helper()
	err := e.updateSessions(func(records []session.Session) ([]session.Session, error) {
		for i := range records {
			if e.samePath(records[i].Worktree, worktree) {
				records[i].WrapperPID, records[i].Started = pid, started
			}
		}
		return records, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPrune(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "12", "14", "16", "--agent", "codex"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	closedWrapper := startSleeper(t)
	openWrapper := startSleeper(t)
	setWrapper(t, e, worktreeOf(t, e, 12), closedWrapper.pid, closedWrapper.started)
	setWrapper(t, e, worktreeOf(t, e, 14), openWrapper.pid, openWrapper.started)
	setWrapper(t, e, worktreeOf(t, e, 16), 0, time.Now().Add(-time.Hour))
	unrecorded := worktreeOf(t, e, 20)
	mustGit(t, dir, "worktree", "add", "-q", "--detach", unrecorded)
	setIssueStates(t, e, map[int]string{12: "CLOSED", 14: "OPEN", 16: "OPEN", 20: "CLOSED"})

	code, stdout, stderr := runPruneCode(t, e)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "closing the plan session for #12: the issue is closed\nremoved " + worktreeOf(t, e, 12) + "\n" +
		"closing the plan session for #16: its process ended\nremoved " + worktreeOf(t, e, 16) + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if closedWrapper.running() {
		t.Error("the closed issue's wrapper still runs")
	}
	if !openWrapper.running() {
		t.Error("the open issue's wrapper ended")
	}
	for n, exists := range map[int]bool{12: false, 14: true, 16: false, 20: true} {
		if _, err := os.Stat(worktreeOf(t, e, n)); (err == nil) != exists {
			t.Errorf("worktree for %d: exists = %v, want %v", n, err == nil, exists)
		}
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].Issue != 14 {
		t.Errorf("records = %+v, %v, want only issue 14", records, err)
	}
}

func TestPruneDropsEndedSessionWithoutMode(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	wt := filepath.Join(t.TempDir(), "plain")
	mustGit(t, dir, "worktree", "add", "-q", "--detach", wt)
	addRecord(t, e, session.Session{WrapperPID: 999999, Started: time.Now().Add(-time.Hour), Worktree: wt})

	code, stdout, stderr := runPruneCode(t, e)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "dropping the record of the session in " + wt + ": its process ended\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 0 {
		t.Errorf("records = %+v, %v, want none", records, err)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("worktree: %v", err)
	}
}

// A terminal closes a tab on its own only when the tab's program exits with
// status 0.
func TestPruneEndsWrapperWithStatusZero(t *testing.T) {
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, runtime.GOOS)
	t.Setenv("TMUX", "")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	wrapper := helperCommand("main", "session", "--issue", "14", "--mode", "plan", "--", os.Args[0], "sleep")
	wrapper.Dir = wt
	wrapper.SysProcAttr = groupAttr()
	if err := wrapper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wrapper.Process.Kill() })
	exited := make(chan error, 1)
	go func() { exited <- wrapper.Wait() }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		records, err := e.loadSessions()
		if err == nil && len(records) == 1 && records[0].WrapperPID == wrapper.Process.Pid && records[0].AgentPID != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the wrapper never recorded itself: %+v, %v", records, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	setIssueStates(t, e, map[int]string{14: "CLOSED"})

	if code, _, stderr := runPruneCode(t, e); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	select {
	case err := <-exited:
		if runtime.GOOS == "windows" && err != nil {
			t.Errorf("the wrapper exited with %v, want status 0", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the wrapper still runs")
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("worktree still exists: %v", err)
	}
}

func TestPruneEndsWrapperThatOutlivesClaude(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	wrapper := startSleeper(t)
	dead := helperCommand("exit")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	err := e.updateSessions(func(records []session.Session) ([]session.Session, error) {
		records[0].WrapperPID, records[0].AgentPID, records[0].Started = wrapper.pid, dead.Process.Pid, wrapper.started
		return records, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	e.killWait = 500 * time.Millisecond
	setIssueStates(t, e, map[int]string{14: "CLOSED"})

	if code, _, stderr := runPruneCode(t, e); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if wrapper.running() {
		t.Error("the wrapper still runs")
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("worktree still exists: %v", err)
	}
}

func TestPruneAsksBeforeRemovingWork(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	commitAll(t, wt, "local work")
	writeFile(t, filepath.Join(wt, "notes.txt"), "draft\n")
	wrapper := startSleeper(t)
	setWrapper(t, e, wt, wrapper.pid, wrapper.started)
	setIssueStates(t, e, map[int]string{14: "CLOSED"})
	question := "closing the plan session for #14: the issue is closed\n" + wt + " has uncommitted changes and 1 unpushed commit. Remove it anyway? [y/N] "

	setStdin(e, "\n")
	code, stdout, stderr := runPruneCode(t, e)
	if want := question + "kept " + wt + ", which has uncommitted changes and 1 unpushed commit\n"; code != 0 || stdout != want {
		t.Errorf("no: exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(filepath.Join(wt, "notes.txt")); err != nil {
		t.Errorf("no: the work is gone: %v", err)
	}
	if !wrapper.running() {
		t.Error("no: the session was ended")
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != 0 {
		t.Errorf("no: records = %+v, %v, want one record that isn't closing", records, err)
	}

	setStdin(e, "y\n")
	code, stdout, stderr = runPruneCode(t, e)
	if want := question + "removed " + wt + "\n"; code != 0 || stdout != want {
		t.Errorf("yes: exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("yes: worktree still exists: %v", err)
	}
	if wrapper.running() {
		t.Error("yes: the session still runs")
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 0 {
		t.Errorf("yes: records = %+v, %v, want none", records, err)
	}
}

func TestPruneContinuesAfterFailure(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "12", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	// A file where git expects the worktree's .git file makes the removal fail.
	broken := worktreeOf(t, e, 12)
	if err := os.Remove(filepath.Join(broken, ".git")); err != nil {
		t.Fatal(err)
	}
	setIssueStates(t, e, map[int]string{12: "CLOSED", 14: "CLOSED"})
	code, _, stderr := runPruneCode(t, e)
	if code != 1 || !strings.Contains(stderr, broken) {
		t.Errorf("exit code = %d, stderr = %q, want 1 and an error naming %s", code, stderr, broken)
	}
	if _, err := os.Stat(worktreeOf(t, e, 14)); !os.IsNotExist(err) {
		t.Errorf("the second worktree stays after the first failed: %v", err)
	}
}

func TestPruneNothing(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	setIssueStates(t, e, nil)
	code, stdout, stderr := runPruneCode(t, e)
	if code != 0 || stdout != "nothing to prune\n" || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

// deletedWorktree adds a worktree in a new folder, deletes the folder and
// returns the path that git lists for it.
func deletedWorktree(t *testing.T, e *env, dir string) string {
	t.Helper()
	gone := filepath.Join(t.TempDir(), "gone")
	mustGit(t, dir, "worktree", "add", "-q", "--detach", gone)
	paths, err := e.git.AllWorktreePaths(dir)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(paths, func(p string) bool { return filepath.Base(p) == "gone" })
	if i < 0 {
		t.Fatalf("git lists %q, without %s", paths, gone)
	}
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	return filepath.FromSlash(paths[i])
}

func TestPruneRemovesDeletedWorktreeEntries(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	setIssueStates(t, e, nil)
	live := filepath.Join(t.TempDir(), "live")
	mustGit(t, dir, "worktree", "add", "-q", "--detach", live)
	gone := deletedWorktree(t, e, dir)
	code, stdout, stderr := runPruneCode(t, e)
	if want := "removing git's entry for " + gone + ": its folder is gone\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	paths, err := e.git.AllWorktreePaths(dir)
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = filepath.Base(p)
	}
	if err != nil || !slices.Contains(names, "live") || slices.Contains(names, "gone") {
		t.Errorf("worktrees = %q, %v, want live listed and gone dropped", paths, err)
	}
}

func TestNewConfirm(t *testing.T) {
	t.Parallel()
	confirm := newConfirm(strings.NewReader("y\nYES\nn\nmaybe\n"), io.Discard)
	var got []bool
	for range 5 {
		got = append(got, confirm("go?"))
	}
	if want := []bool{true, true, false, false, false}; !slices.Equal(got, want) {
		t.Errorf("answers = %v, want %v", got, want)
	}
}

func TestPruneReadsUpstreamRepository(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	mustGit(t, dir, "remote", "add", "upstream", "https://github.com/o/u.git")
	var remotes []string
	e.fetchIssueStates = func(_ *env, _, remote string, _ []int) (map[int]string, error) {
		remotes = append(remotes, remote)
		return map[int]string{14: "OPEN"}, nil
	}
	setWrapper(t, e, worktreeOf(t, e, 14), os.Getpid(), time.Now())
	if code, _, stderr := runPruneCode(t, e); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got := strings.Join(remotes, ","); got != "upstream" {
		t.Errorf("remotes = %q, want upstream", got)
	}
}

func TestPruneKeepsWorktreeThatAnotherProgramUses(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("git removes a worktree that a process works in outside Windows")
	}
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	sub := filepath.Join(wt, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(sub, "notes.txt"), "draft\n")
	commitAll(t, wt, "notes")
	mustGit(t, wt, "push", "-q", "origin", "HEAD:refs/heads/notes")
	setIssueStates(t, e, map[int]string{14: "CLOSED"})
	holder, releaseHolder := runIn(t, sub)

	code, _, stderr := runPruneCode(t, e)
	if want := "bot-sessions prune: " + otherProgramError(wt, holder); code != 1 || stderr != want {
		t.Errorf("held: exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	for _, f := range []string{".git", filepath.Join("sub", "notes.txt")} {
		if _, err := os.Stat(filepath.Join(wt, f)); err != nil {
			t.Errorf("held: %s is gone: %v", f, err)
		}
	}
	if registered, err := e.worktreeRegistered(dir, wt); err != nil || !registered {
		t.Errorf("held: git lists the worktree = %v, %v, want true", registered, err)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != 0 {
		t.Errorf("held: records = %+v, %v, want one record that isn't closing", records, err)
	}

	releaseHolder()
	if code, _, stderr := runPruneCode(t, e); code != 0 {
		t.Fatalf("released: exit code = %d, stderr:\n%s", code, stderr)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("released: worktree still exists: %v", err)
	}
	if got := recordedIssues(t, e); len(got) != 0 {
		t.Errorf("released: recorded issues = %v, want none", got)
	}
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

func TestPruneKeepsWorktreeThatAProgramEntersDuringTheQuestion(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("git removes a worktree that a process works in outside Windows")
	}
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	writeFile(t, filepath.Join(wt, "notes.txt"), "draft\n")
	setIssueStates(t, e, map[int]string{14: "CLOSED"})
	holder := 0
	e.stdin = readFunc(func(p []byte) (int, error) {
		if holder != 0 {
			return 0, io.EOF
		}
		holder, _ = runIn(t, wt)
		return copy(p, "y\n"), nil
	})

	code, _, stderr := runPruneCode(t, e)
	if want := "bot-sessions prune: " + otherProgramError(wt, holder); code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if _, err := os.Stat(filepath.Join(wt, "notes.txt")); err != nil {
		t.Errorf("the work is gone: %v", err)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != 0 {
		t.Errorf("records = %+v, %v, want one record that isn't closing", records, err)
	}
}

// unregister leaves the state that git worktree remove leaves when a process
// holds the folder open: git has unregistered the worktree and emptied it.
func unregister(t *testing.T, dir, wt string) {
	t.Helper()
	mustGit(t, dir, "worktree", "remove", "--force", wt)
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestPruneFinishesUnregisteredWorktree(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "12", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	unregister(t, dir, worktreeOf(t, e, 12))
	setIssueStates(t, e, map[int]string{12: "CLOSED", 14: "CLOSED"})

	code, stdout, stderr := runPruneCode(t, e)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "closing the plan session for #12: the issue is closed\nremoved " + worktreeOf(t, e, 12) + "\n" +
		"closing the plan session for #14: the issue is closed\nremoved " + worktreeOf(t, e, 14) + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	for _, n := range []int{12, 14} {
		if _, err := os.Stat(worktreeOf(t, e, n)); !os.IsNotExist(err) {
			t.Errorf("worktree for %d still exists: %v", n, err)
		}
	}
	if got := recordedIssues(t, e); len(got) != 0 {
		t.Errorf("recorded issues = %v, want none", got)
	}
}

// runIn starts a helper whose working directory is dir. It returns the
// helper's PID and a function that ends it.
func runIn(t *testing.T, dir string) (int, func()) {
	t.Helper()
	holder := helperCommand("sleep")
	holder.Dir = dir
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	release := func() {
		_ = holder.Process.Kill()
		_ = holder.Wait()
	}
	t.Cleanup(release)
	return holder.Process.Pid, release
}

// otherProgramError is the error that names the helper pid in wt, which
// the test binary started.
func otherProgramError(wt string, pid int) string {
	self := filepath.Base(os.Args[0])
	started := processStarted(pid).Local().Format("1/2/2006 3:04 PM")
	return fmt.Sprintf("%s stays, because other programs work in it: %s (process %d) in %s, started %s; close them, then run the command again\n", wt, self, pid, self, started)
}

// holdFolder keeps wt from being deleted until the returned function runs.
// On Windows, it returns the PID of the helper that holds wt.
func holdFolder(t *testing.T, wt string) (int, func()) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return runIn(t, wt)
	}
	if os.Geteuid() == 0 {
		t.Skip("root deletes folders in a read-only parent")
	}
	parent := filepath.Dir(wt)
	if err := os.Chmod(parent, 0o555); err != nil {
		t.Fatal(err)
	}
	release := func() { _ = os.Chmod(parent, 0o755) }
	t.Cleanup(release)
	return 0, release
}

func TestPruneNamesLockedLeftoverFolder(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, e, 14)
	unregister(t, dir, wt)
	setIssueStates(t, e, map[int]string{14: "CLOSED"})
	holder, releaseHold := holdFolder(t, wt)

	code, _, stderr := runPruneCode(t, e)
	want := "remove the leftover folder " + wt + ": "
	if runtime.GOOS == "windows" {
		want = otherProgramError(wt, holder)
	}
	if code != 1 || !strings.Contains(stderr, want) {
		t.Errorf("held: exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != 0 {
		t.Errorf("held: records = %+v, %v, want one record that isn't closing", records, err)
	}

	releaseHold()
	if code, _, stderr := runPruneCode(t, e); code != 0 {
		t.Fatalf("released: exit code = %d, stderr:\n%s", code, stderr)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("released: the folder still exists: %v", err)
	}
	if got := recordedIssues(t, e); len(got) != 0 {
		t.Errorf("released: recorded issues = %v, want none", got)
	}
}

func TestPruneClosesEndedDraftSessions(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	for range 2 {
		if code, _, stderr := runDraftCode(e, "x"); code != 0 {
			t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
		}
	}
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	drafts := filepath.Dir(worktreeOf(t, e, 14))
	running, _ := startHelper(t, "sleep")
	setWrapper(t, e, filepath.Join(drafts, "draft-1"), running, time.Now())
	setWrapper(t, e, filepath.Join(drafts, "draft-2"), 0, time.Now().Add(-time.Hour))
	setWrapper(t, e, worktreeOf(t, e, 14), running, time.Now())
	var asked [][]int
	e.fetchIssueStates = func(_ *env, _, _ string, numbers []int) (map[int]string, error) {
		asked = append(asked, numbers)
		return map[int]string{14: "OPEN"}, nil
	}

	code, stdout, stderr := runPruneCode(t, e)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "closing the draft session for draft-2: its process ended\nremoved " + filepath.Join(drafts, "draft-2") + "\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if !slices.EqualFunc(asked, [][]int{{14}}, slices.Equal) {
		t.Errorf("states asked for %v, want only [[14]]", asked)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 2 {
		t.Errorf("records = %+v, %v, want draft-1 and #14", records, err)
	}
}

func TestPruneRemovesTheWorktreeOfAnEndedSession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	// The session's multiplexer session ends without bot-sessions.
	if err := fakeRunnerOf(t, e).update(func([]runner.Info) []runner.Info { return nil }); err != nil {
		t.Fatal(err)
	}
	wt := worktreeOf(t, e, 14)
	code, stdout, stderr := runPruneCode(t, e)
	if want := "removing the worktree of the ended session in " + wt + "\nremoved " + wt + "\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("%s stays: %v", wt, err)
	}
}

func TestPruneSkipsAFolderThatGitDoesNotTrack(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	setIssueStates(t, e, nil)
	// An emptied folder stays when a process holds it open after its
	// worktree's removal.
	if err := os.MkdirAll(worktreeOf(t, e, 14), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, stdout, stderr := runPruneCode(t, e); code != 0 || stdout != "nothing to prune\n" || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and nothing to prune", code, stdout, stderr)
	}
	if ended := e.endedWorktrees(e.dir, nil); len(ended) != 0 {
		t.Errorf("endedWorktrees = %v, want none", ended)
	}
}
