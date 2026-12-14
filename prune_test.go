package main

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

func setIssueStates(t *testing.T, states map[int]string) {
	t.Helper()
	old := fetchIssueStates
	t.Cleanup(func() { fetchIssueStates = old })
	fetchIssueStates = func(string, string, []int) (map[int]string, error) { return states, nil }
}

func setStdin(t *testing.T, input string) {
	t.Helper()
	old := stdin
	t.Cleanup(func() { stdin = old })
	stdin = strings.NewReader(input)
}

func runPruneCode(t *testing.T) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run([]string{"prune"}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// setWrapper makes pid the recorded wrapper of the session in worktree.
func setWrapper(t *testing.T, worktree string, pid int, started time.Time) {
	t.Helper()
	err := updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
		for i := range records {
			if samePath(records[i].Worktree, worktree) {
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
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("12", "14", "16"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	closedWrapper, _ := startHelper(t, "sleep")
	openWrapper, _ := startHelper(t, "sleep")
	setWrapper(t, worktreeOf(t, 12), closedWrapper, time.Now())
	setWrapper(t, worktreeOf(t, 14), openWrapper, time.Now())
	setWrapper(t, worktreeOf(t, 16), 0, time.Now().Add(-time.Hour))
	unrecorded := worktreeOf(t, 20)
	mustGit(t, dir, "worktree", "add", "-q", "--detach", unrecorded)
	setIssueStates(t, map[int]string{12: "CLOSED", 14: "OPEN", 16: "OPEN", 20: "CLOSED"})

	code, stdout, stderr := runPruneCode(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "closing the build session for #12: the issue is closed\nremoved " + worktreeOf(t, 12) + "\n" +
		"closing the plan session for #16: its process ended\nremoved " + worktreeOf(t, 16) + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if runner.Alive(closedWrapper, time.Time{}) {
		t.Error("the closed issue's wrapper still runs")
	}
	if !runner.Alive(openWrapper, time.Time{}) {
		t.Error("the open issue's wrapper ended")
	}
	for n, exists := range map[int]bool{12: false, 14: true, 16: false, 20: true} {
		if _, err := os.Stat(worktreeOf(t, n)); (err == nil) != exists {
			t.Errorf("worktree for %d: exists = %v, want %v", n, err == nil, exists)
		}
	}
	if records, err := loadSessions(); err != nil || len(records) != 1 || records[0].Issue != 14 {
		t.Errorf("records = %+v, %v, want only issue 14", records, err)
	}
}

// A terminal closes a tab on its own only when the tab's program exits with
// status 0.
func TestPruneEndsWrapperWithStatusZero(t *testing.T) {
	newStartRepo(t)
	fakeStart(t, runtime.GOOS)
	t.Setenv("TMUX", "")
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	wrapper := helperCommand("main", "session", "--issue", "14", "--mode", "plan", "--", os.Args[0], "sleep")
	wrapper.Dir = wt
	wrapper.SysProcAttr = groupAttr()
	if err := wrapper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wrapper.Process.Kill() })
	exited := make(chan error, 1)
	go func() { exited <- wrapper.Wait() }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		records, err := loadSessions()
		if err == nil && len(records) == 1 && records[0].WrapperPID == wrapper.Process.Pid && records[0].ClaudePID != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the wrapper never recorded itself: %+v, %v", records, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	setIssueStates(t, map[int]string{14: "CLOSED"})

	if code, _, stderr := runPruneCode(t); code != 0 {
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
	newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	wrapper, _ := startHelper(t, "sleep")
	dead := helperCommand("exit")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	err := updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
		records[0].WrapperPID, records[0].ClaudePID, records[0].Started = wrapper, dead.Process.Pid, time.Now()
		return records, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	oldWait := runner.KillWait
	runner.KillWait = 500 * time.Millisecond
	t.Cleanup(func() { runner.KillWait = oldWait })
	setIssueStates(t, map[int]string{14: "CLOSED"})

	if code, _, stderr := runPruneCode(t); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if runner.Alive(wrapper, time.Time{}) {
		t.Error("the wrapper still runs")
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("worktree still exists: %v", err)
	}
}

func TestPruneAsksBeforeRemovingWork(t *testing.T) {
	newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	commitAll(t, wt, "local work")
	writeFile(t, filepath.Join(wt, "notes.txt"), "draft\n")
	wrapper, _ := startHelper(t, "sleep")
	setWrapper(t, wt, wrapper, time.Now())
	setIssueStates(t, map[int]string{14: "CLOSED"})
	question := "closing the plan session for #14: the issue is closed\n" + wt + " has uncommitted changes and 1 unpushed commit. Remove it anyway? [y/N] "

	setStdin(t, "\n")
	code, stdout, stderr := runPruneCode(t)
	if want := question + "kept " + wt + "\n"; code != 0 || stdout != want {
		t.Errorf("no: exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(filepath.Join(wt, "notes.txt")); err != nil {
		t.Errorf("no: the work is gone: %v", err)
	}
	if !runner.Alive(wrapper, time.Time{}) {
		t.Error("no: the session was ended")
	}
	if records, err := loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != 0 {
		t.Errorf("no: records = %+v, %v, want one record that isn't closing", records, err)
	}

	setStdin(t, "y\n")
	code, stdout, stderr = runPruneCode(t)
	if want := question + "removed " + wt + "\n"; code != 0 || stdout != want {
		t.Errorf("yes: exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("yes: worktree still exists: %v", err)
	}
	if runner.Alive(wrapper, time.Time{}) {
		t.Error("yes: the session still runs")
	}
	if records, err := loadSessions(); err != nil || len(records) != 0 {
		t.Errorf("yes: records = %+v, %v, want none", records, err)
	}
}

func TestParseIssueStatesKeepsKnownIssues(t *testing.T) {
	// gh prints this, and exits with status 1, when one number names no issue.
	out := `{"data":{"repository":{"i35":{"state":"OPEN"},"i36":{"state":"CLOSED"},"i99999":null}},"errors":[{"type":"NOT_FOUND","path":["repository","i99999"],"message":"Could not resolve to an Issue with the number of 99999."}]}`
	got, err := parseIssueStates([]byte(out), []int{35, 36, 99999})
	if want := map[int]string{35: "OPEN", 36: "CLOSED"}; err != nil || !maps.Equal(got, want) {
		t.Errorf("states = %v, %v, want %v", got, err, want)
	}
	if _, err := parseIssueStates([]byte(`{"errors":[{"message":"Bad credentials"}]}`), []int{35}); err == nil {
		t.Error("parseIssueStates accepted output without a repository")
	}
}

func TestPruneContinuesAfterFailure(t *testing.T) {
	newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("12", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	// A file where git expects the worktree's .git file makes the removal fail.
	broken := worktreeOf(t, 12)
	if err := os.Remove(filepath.Join(broken, ".git")); err != nil {
		t.Fatal(err)
	}
	setIssueStates(t, map[int]string{12: "CLOSED", 14: "CLOSED"})
	code, _, stderr := runPruneCode(t)
	if code != 1 || !strings.Contains(stderr, broken) {
		t.Errorf("exit code = %d, stderr = %q, want 1 and an error naming %s", code, stderr, broken)
	}
	if _, err := os.Stat(worktreeOf(t, 14)); !os.IsNotExist(err) {
		t.Errorf("the second worktree stays after the first failed: %v", err)
	}
}

func TestPruneNothing(t *testing.T) {
	newStartRepo(t)
	fakeStart(t, "windows")
	setIssueStates(t, nil)
	code, stdout, stderr := runPruneCode(t)
	if code != 0 || stdout != "nothing to prune\n" || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

func TestNewConfirm(t *testing.T) {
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
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	mustGit(t, dir, "remote", "add", "upstream", "https://github.com/o/u.git")
	var remotes []string
	old := fetchIssueStates
	t.Cleanup(func() { fetchIssueStates = old })
	fetchIssueStates = func(_, remote string, _ []int) (map[int]string, error) {
		remotes = append(remotes, remote)
		return map[int]string{14: "OPEN"}, nil
	}
	setWrapper(t, worktreeOf(t, 14), os.Getpid(), time.Now())
	if code, _, stderr := runPruneCode(t); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got := strings.Join(remotes, ","); got != "upstream" {
		t.Errorf("remotes = %q, want upstream", got)
	}
}

func TestPruneKeepsWorktreeThatAnotherProgramUses(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("git removes a worktree that a process works in outside Windows")
	}
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	sub := filepath.Join(wt, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(sub, "notes.txt"), "draft\n")
	commitAll(t, wt, "notes")
	mustGit(t, wt, "push", "-q", "origin", "HEAD:refs/heads/notes")
	setIssueStates(t, map[int]string{14: "CLOSED"})
	holder, releaseHolder := runIn(t, sub)

	code, _, stderr := runPruneCode(t)
	if want := "bot-sessions prune: " + otherProgramError(wt, holder); code != 1 || stderr != want {
		t.Errorf("held: exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	for _, f := range []string{".git", filepath.Join("sub", "notes.txt")} {
		if _, err := os.Stat(filepath.Join(wt, f)); err != nil {
			t.Errorf("held: %s is gone: %v", f, err)
		}
	}
	if registered, err := worktreeRegistered(dir, wt); err != nil || !registered {
		t.Errorf("held: git lists the worktree = %v, %v, want true", registered, err)
	}
	if records, err := loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != 0 {
		t.Errorf("held: records = %+v, %v, want one record that isn't closing", records, err)
	}

	releaseHolder()
	if code, _, stderr := runPruneCode(t); code != 0 {
		t.Fatalf("released: exit code = %d, stderr:\n%s", code, stderr)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("released: worktree still exists: %v", err)
	}
	if got := recordedIssues(t); len(got) != 0 {
		t.Errorf("released: recorded issues = %v, want none", got)
	}
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

func TestPruneKeepsWorktreeThatAProgramEntersDuringTheQuestion(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("git removes a worktree that a process works in outside Windows")
	}
	newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	writeFile(t, filepath.Join(wt, "notes.txt"), "draft\n")
	setIssueStates(t, map[int]string{14: "CLOSED"})
	holder := 0
	setStdin(t, "")
	stdin = readFunc(func(p []byte) (int, error) {
		if holder != 0 {
			return 0, io.EOF
		}
		holder, _ = runIn(t, wt)
		return copy(p, "y\n"), nil
	})

	code, _, stderr := runPruneCode(t)
	if want := "bot-sessions prune: " + otherProgramError(wt, holder); code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if _, err := os.Stat(filepath.Join(wt, "notes.txt")); err != nil {
		t.Errorf("the work is gone: %v", err)
	}
	if records, err := loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != 0 {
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
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("12", "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	unregister(t, dir, worktreeOf(t, 12))
	setIssueStates(t, map[int]string{12: "CLOSED", 14: "CLOSED"})

	code, stdout, stderr := runPruneCode(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	want := "closing the build session for #12: the issue is closed\nremoved " + worktreeOf(t, 12) + "\n" +
		"closing the plan session for #14: the issue is closed\nremoved " + worktreeOf(t, 14) + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	for _, n := range []int{12, 14} {
		if _, err := os.Stat(worktreeOf(t, n)); !os.IsNotExist(err) {
			t.Errorf("worktree for %d still exists: %v", n, err)
		}
	}
	if got := recordedIssues(t); len(got) != 0 {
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
		holder.Process.Kill()
		holder.Wait()
	}
	t.Cleanup(release)
	return holder.Process.Pid, release
}

// otherProgramError is the error that names the helper pid in wt.
func otherProgramError(wt string, pid int) string {
	return fmt.Sprintf("%s stays, because other programs work in it: %s (process %d); close them, then run the command again\n", wt, filepath.Base(os.Args[0]), pid)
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
	release := func() { os.Chmod(parent, 0o755) }
	t.Cleanup(release)
	return 0, release
}

func TestPruneNamesLockedLeftoverFolder(t *testing.T) {
	dir := newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	wt := worktreeOf(t, 14)
	unregister(t, dir, wt)
	setIssueStates(t, map[int]string{14: "CLOSED"})
	holder, releaseHold := holdFolder(t, wt)

	code, _, stderr := runPruneCode(t)
	want := "remove the leftover folder " + wt + ": "
	if runtime.GOOS == "windows" {
		want = otherProgramError(wt, holder)
	}
	if code != 1 || !strings.Contains(stderr, want) {
		t.Errorf("held: exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
	if records, err := loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != 0 {
		t.Errorf("held: records = %+v, %v, want one record that isn't closing", records, err)
	}

	releaseHold()
	if code, _, stderr := runPruneCode(t); code != 0 {
		t.Fatalf("released: exit code = %d, stderr:\n%s", code, stderr)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("released: the folder still exists: %v", err)
	}
	if got := recordedIssues(t); len(got) != 0 {
		t.Errorf("released: recorded issues = %v, want none", got)
	}
}

func TestPruneClosesEndedDraftSessions(t *testing.T) {
	newStartRepo(t)
	fakeStart(t, "windows")
	for range 2 {
		if code, _, stderr := runIssueDraftCode("x"); code != 0 {
			t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
		}
	}
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	drafts := filepath.Dir(worktreeOf(t, 14))
	running, _ := startHelper(t, "sleep")
	setWrapper(t, filepath.Join(drafts, "draft-1"), running, time.Now())
	setWrapper(t, filepath.Join(drafts, "draft-2"), 0, time.Now().Add(-time.Hour))
	setWrapper(t, worktreeOf(t, 14), running, time.Now())
	var asked [][]int
	old := fetchIssueStates
	t.Cleanup(func() { fetchIssueStates = old })
	fetchIssueStates = func(_, _ string, numbers []int) (map[int]string, error) {
		asked = append(asked, numbers)
		return map[int]string{14: "OPEN"}, nil
	}

	code, stdout, stderr := runPruneCode(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "closing the draft session for draft-2: its process ended\nremoved " + filepath.Join(drafts, "draft-2") + "\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if !slices.EqualFunc(asked, [][]int{{14}}, slices.Equal) {
		t.Errorf("states asked for %v, want only [[14]]", asked)
	}
	if records, err := loadSessions(); err != nil || len(records) != 2 {
		t.Errorf("records = %+v, %v, want draft-1 and #14", records, err)
	}
}
