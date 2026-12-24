package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
)

// stubEmptyGitHub makes e's gh answer each feed with an empty list, and each
// GraphQL read with no items.
func stubEmptyGitHub(e *env) {
	stubGitHub(e)
}

// stubGitHub makes e's gh answer each feed with an empty list, and each
// GraphQL read of every issue with issues, each a GraphQL issue node.
func stubGitHub(e *env, issues ...string) {
	e.gh.Command = func(_ context.Context, _ string, args ...string) *exec.Cmd {
		body := "[]"
		if strings.Contains(args[len(args)-1], "actions/runs") {
			body = `{"workflow_runs":[]}`
		}
		return helperCommand("stdout", "HTTP/2.0 200 OK\r\nEtag: e1\r\n\r\n"+body)
	}
	e.gh.GraphQL = func(context.Context, string, string, string, map[string]string) ([]byte, error) {
		page := func(nodes ...string) string {
			return `{"pageInfo":{"hasNextPage":false},"nodes":[` + strings.Join(nodes, ",") + `]}`
		}
		return []byte(`{"data":{"repository":{"nameWithOwner":"o/r","issues":` + page(issues...) + `,"pullRequests":` + page() + `}}}`), nil
	}
}

// holdRefreshLock starts a process that holds e's refresh lock, as a
// running background refresh does, and returns its process id.
func holdRefreshLock(t *testing.T, e *env) int {
	t.Helper()
	return startRefreshLock(t, e).Process.Pid
}

// startRefreshLock starts a process that holds e's refresh lock, and
// returns it once it holds the lock.
func startRefreshLock(t *testing.T, e *env) *exec.Cmd {
	t.Helper()
	path, err := e.copyPath(refreshLock)
	if err != nil {
		t.Fatal(err)
	}
	cmd := helperCommand("lock", path)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || strings.TrimSpace(line) != "locked" {
		t.Fatalf("lock helper printed %q, %v", line, err)
	}
	return cmd
}

func openTestCopy(t *testing.T, e *env) *ghcopy.DB {
	t.Helper()
	db, err := e.openCopy()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestRefreshStartsOneProcess(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	stubGhRepo(t, e)
	stubEmptyGitHub(e)
	starts := 0
	var pid int
	e.startRefresher = func(e *env, _ bool) (int, time.Time, error) {
		starts++
		pid = holdRefreshLock(t, e)
		db := openTestCopy(t, e)
		if err := db.SetRefresher(pid, time.Now()); err != nil {
			t.Fatal(err)
		}
		return pid, time.Now(), nil
	}
	log, _ := e.copyPath(refreshLog)
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"refresh"}, &stdout, &stderr); code != 0 {
		t.Fatalf("refresh: exit code = %d, stderr = %q", code, stderr.String())
	}
	want := "refreshed the local copy of github.com/o/r\nstarted the background refresh as process " + strconv.Itoa(pid) + "; its log is " + log + "\n"
	if stdout.String() != want {
		t.Errorf("refresh stdout = %q, want %q", stdout.String(), want)
	}

	other := testEnv(t, newRepo(t))
	other.copyDir = e.copyDir
	other.ghRepo = func(*env, string, string) (string, string, error) { return "github.com", "github.com/o/other", nil }
	stubEmptyGitHub(other)
	other.startRefresher = e.startRefresher
	stdout.Reset()
	if code := other.run([]string{"refresh"}, &stdout, &stderr); code != 0 {
		t.Fatalf("second refresh: exit code = %d, stderr = %q", code, stderr.String())
	}
	if want := "the background refresh runs as process " + strconv.Itoa(pid) + "; its log is " + log + "\n"; !strings.HasSuffix(stdout.String(), want) || starts != 1 {
		t.Errorf("second refresh stdout = %q after %d starts, want it to end with %q after 1", stdout.String(), starts, want)
	}
	db := openTestCopy(t, e)
	repos, err := db.Repos()
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 2 || !repos[0].Tracked || !repos[1].Tracked {
		t.Errorf("repos = %+v, want o/other and o/r tracked", repos)
	}

	e.killProcess = defaultKillProcess
	stdout.Reset()
	if code := e.run([]string{"refresh", "--stop"}, &stdout, &stderr); code != 0 {
		t.Fatalf("refresh --stop: exit code = %d, stderr = %q", code, stderr.String())
	}
	if want := "stopped the background refresh, process " + strconv.Itoa(pid) + "\n"; stdout.String() != want {
		t.Errorf("refresh --stop stdout = %q, want %q", stdout.String(), want)
	}
	if m, err := db.Meta(); err != nil || m.PID != 0 {
		t.Errorf("Meta after --stop = %+v, %v, want no process", m, err)
	}
	if ok, err := db.Filled(ghcopy.Repo{Host: "github.com", Name: "o/r"}); err != nil || !ok {
		t.Errorf("Filled(o/r) after --stop = %v, %v, want the copy kept", ok, err)
	}
}

func TestRefreshStopWithoutProcess(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"refresh", "--stop"}, &stdout, &stderr); code != 0 || stdout.String() != "the background refresh is not running\n" {
		t.Errorf("refresh --stop = %d, %q, %q", code, stdout.String(), stderr.String())
	}
}

func TestLocalCopyFillsNewRepository(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	stubGhRepo(t, e)
	stubGitHub(e, `{"__typename":"Issue","number":1,"state":"OPEN","title":"one"}`)
	r := ghcopy.Repo{Host: "github.com", Name: "o/r"}
	// A background refresh already runs, with a long interval, and an
	// earlier fill failed.
	pid := holdRefreshLock(t, e)
	db := openTestCopy(t, e)
	if err := db.SetRefresher(pid, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.SetInterval(time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := db.SetError(r, "HTTP 502"); err != nil {
		t.Fatal(err)
	}
	e.startRefresher = func(*env, bool) (int, time.Time, error) {
		t.Error("started a second background refresh")
		return 0, time.Time{}, errors.New("boom")
	}
	var notices bytes.Buffer
	e.notices = &notices
	got, err := withCopy(e, e.dir, "origin", func(db *ghcopy.DB, r ghcopy.Repo) (gh.Repo, error) { return db.OpenWork(r) })
	if err != nil || len(got.Issues) != 1 || got.Issues[0].Title != "one" {
		t.Errorf("OpenWork = %+v, %v, want #1", got, err)
	}
	if want := "bot-sessions: filling the local copy of github.com/o/r; later reads use it at once\n"; notices.String() != want {
		t.Errorf("notices = %q, want %q", notices.String(), want)
	}

	// A filled repository reads at once.
	e.gh.GraphQL = func(context.Context, string, string, string, map[string]string) ([]byte, error) {
		t.Error("read GitHub for a filled copy")
		return nil, errors.New("boom")
	}
	notices.Reset()
	if _, err := withCopy(e, e.dir, "origin", func(db *ghcopy.DB, r ghcopy.Repo) (gh.Repo, error) { return db.OpenWork(r) }); err != nil {
		t.Fatal(err)
	}
	if notices.Len() != 0 {
		t.Errorf("notices for a filled copy = %q, want none", notices.String())
	}
}

func TestLocalCopyWarnsWhenRefreshCantStart(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	stubGhRepo(t, e)
	stubEmptyGitHub(e)
	var notices bytes.Buffer
	e.notices = &notices
	db, _, err := localCopy(e, e.dir, "origin")
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	want := "bot-sessions: can't start the background refresh: tests start no background refresh; the local copy stays as it is until bot-sessions refresh runs\n"
	if !strings.HasPrefix(notices.String(), want) {
		t.Errorf("notices = %q, want it to start with %q", notices.String(), want)
	}
}

func TestRefreshLoopExitsWhenStopped(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	stubEmptyGitHub(e)
	var waits []time.Duration
	db := openTestCopy(t, e)
	if err := db.SetInterval(5 * time.Minute); err != nil {
		t.Fatal(err)
	}
	e.sleep = func(_ context.Context, d time.Duration) bool {
		waits = append(waits, d)
		if err := db.ClearRefresher(os.Getpid()); err != nil {
			t.Fatal(err)
		}
		return true
	}
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"refresh", "--poll"}, &stdout, &stderr); code != 0 {
		t.Fatalf("refresh --poll: exit code = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "the background refresh was stopped; this one exits\n") {
		t.Errorf("stdout = %q, want the stop line", stdout.String())
	}
	if len(waits) != 1 || waits[0] != 5*time.Minute {
		t.Errorf("waits = %v, want [5m0s]", waits)
	}
}

// raiseCopyVersion sets e's copy to a schema version above the binary's, as
// a newer bot-sessions leaves it, and returns the error that opening it
// gives.
func raiseCopyVersion(t *testing.T, e *env) *ghcopy.NewerError {
	t.Helper()
	path, err := e.copyPath(ghcopy.FileName)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	var ne *ghcopy.NewerError
	if _, err := e.openCopy(); !errors.As(err, &ne) {
		t.Fatalf("openCopy = %v, want a *NewerError", err)
	}
	return ne
}

// copyVersion is e's copy's schema version.
func copyVersion(t *testing.T, e *env) int {
	t.Helper()
	path, err := e.copyPath(ghcopy.FileName)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var v int
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestRefreshLoopRestartsForNewerCopy(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	stubEmptyGitHub(e)
	var starts []bool
	e.startRefresher = func(_ *env, restarted bool) (int, time.Time, error) {
		starts = append(starts, restarted)
		return 4321, time.Now(), nil
	}
	db := openTestCopy(t, e)
	var ne *ghcopy.NewerError
	// The copy turns newer while the loop waits, as a newer bot-sessions's
	// rebuild leaves it, without the refresh's record.
	e.sleep = func(context.Context, time.Duration) bool {
		if err := db.ClearRefresher(os.Getpid()); err != nil {
			t.Fatal(err)
		}
		ne = raiseCopyVersion(t, e)
		return true
	}
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"refresh", "--poll"}, &stdout, &stderr); code != 0 {
		t.Fatalf("refresh --poll: exit code = %d, stderr = %q", code, stderr.String())
	}
	for _, want := range []string{
		"the local copy has schema version 99, and this bot-sessions has schema version " + strconv.Itoa(ne.Binary) + "; starting the installed bot-sessions in its place\n",
		"started the background refresh as process 4321; this one exits\n",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout = %q, want %q", stdout.String(), want)
		}
	}
	if !reflect.DeepEqual(starts, []bool{true}) {
		t.Errorf("starts = %v, want one restarted start", starts)
	}
	if running, err := e.refresherRunning(); err != nil || running {
		t.Errorf("refresherRunning = %v, %v, want the lock free", running, err)
	}
	if v := copyVersion(t, e); v != 99 {
		t.Errorf("copy's version = %d, want 99", v)
	}
}

func TestRestartedRefreshLoopRestartsForLaterNewerCopy(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	stubEmptyGitHub(e)
	e.restarted = true
	starts := 0
	e.startRefresher = func(*env, bool) (int, time.Time, error) {
		starts++
		return 4321, time.Now(), nil
	}
	e.sleep = func(context.Context, time.Duration) bool {
		_ = raiseCopyVersion(t, e)
		return true
	}
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"refresh", "--poll"}, &stdout, &stderr); code != 0 || starts != 1 {
		t.Errorf("refresh --poll: exit code = %d, starts = %d, stderr = %q, want 0 and 1", code, starts, stderr.String())
	}
}

func TestRestartedRefreshLoopExitsForNewerCopy(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	e.restarted = true
	starts := 0
	e.startRefresher = func(*env, bool) (int, time.Time, error) {
		starts++
		return 4321, time.Now(), nil
	}
	openTestCopy(t, e)
	ne := raiseCopyVersion(t, e)
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"refresh", "--poll"}, &stdout, &stderr); code != 1 {
		t.Fatalf("refresh --poll: exit code = %d, want 1", code)
	}
	if want := "bot-sessions refresh: " + ne.Error() + "\n"; !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr = %q, want %q", stderr.String(), want)
	}
	if starts != 0 {
		t.Errorf("starts = %d, want 0", starts)
	}
}

func TestRefreshLoopExitsWhenAnotherRuns(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	holdRefreshLock(t, e)
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"refresh", "--poll"}, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "another background refresh runs; this one exits\n") {
		t.Errorf("refresh --poll = %d, %q, %q", code, stdout.String(), stderr.String())
	}
}

func TestRefreshLoopRetriesLockThatFrees(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	cmd := startRefreshLock(t, e)
	path, err := e.copyPath(refreshLock)
	if err != nil {
		t.Fatal(err)
	}
	// A read's probe frees the lock during the first retry's wait. The
	// system can free a dead process's lock late, so the wait lasts until
	// the lock is free.
	e.sleep = func(_ context.Context, d time.Duration) bool {
		if d != lockRetry {
			return false
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if unlock, busy, err := tryLock(path); err == nil && !busy {
				unlock()
				break
			}
		}
		return true
	}
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"refresh", "--poll"}, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "the background refresh started as process") {
		t.Errorf("refresh --poll = %d, %q, %q, want it to start", code, stdout.String(), stderr.String())
	}
}

func TestRefreshSavesInterval(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	stubGhRepo(t, e)
	stubEmptyGitHub(e)
	e.startRefresher = func(*env, bool) (int, time.Time, error) { return 4321, time.Now(), nil }
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"refresh", "--interval", "5m"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	if m, err := openTestCopy(t, e).Meta(); err != nil || m.Interval != 5*time.Minute {
		t.Errorf("Meta = %+v, %v, want 5m", m, err)
	}
}

func TestRefreshUsageErrors(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, args := range [][]string{{"--stop", "--log"}, {"--interval", "0"}, {"--log", "--interval", "1m"}} {
		var stdout, stderr bytes.Buffer
		code := e.run(append([]string{"refresh"}, args...), &stdout, &stderr)
		if code != 2 || !strings.HasSuffix(stderr.String(), refreshUsage+"\n") {
			t.Errorf("refresh %v = %d, %q, want 2 and the usage", args, code, stderr.String())
		}
	}
}

func TestRefreshLog(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"refresh", "--log"}, &stdout, &stderr); code != 0 || stdout.String() != "the background refresh has written no log\n" {
		t.Errorf("refresh --log without a log = %d, %q", code, stdout.String())
	}
	path, _ := e.copyPath(refreshLog)
	writeNested(t, path, "a line\n")
	stdout.Reset()
	if code := e.run([]string{"refresh", "--log"}, &stdout, &stderr); code != 0 || stdout.String() != "a line\n" {
		t.Errorf("refresh --log = %d, %q", code, stdout.String())
	}
}

func TestRefreshStopSkipsDeadRecord(t *testing.T) {
	t.Parallel()
	for _, alive := range []bool{false, true} {
		e := testEnv(t, t.TempDir())
		pid := holdRefreshLock(t, e)
		if err := openTestCopy(t, e).SetRefresher(pid, time.Now()); err != nil {
			t.Fatal(err)
		}
		e.processAlive = func(int, time.Time) bool { return alive }
		killed := 0
		e.killProcess = func(int) error { killed++; return nil }
		var stdout, stderr bytes.Buffer
		code := e.run([]string{"refresh", "--stop"}, &stdout, &stderr)
		if !alive && (code != 1 || stderr.String() != "bot-sessions refresh: the background refresh is starting; run refresh --stop again\n" || killed != 0) {
			t.Errorf("dead record: refresh --stop = %d, %q, killed %d times, want 1, the starting error and no kill", code, stderr.String(), killed)
		}
		if alive && (code != 0 || killed != 1) {
			t.Errorf("live record: refresh --stop = %d, %q, killed %d times, want 0 and one kill", code, stderr.String(), killed)
		}
	}
}

// fillCopy saves items as r's filled copy in e's local copy.
func fillCopy(t *testing.T, e *env, r ghcopy.Repo, items ...ghcopy.Item) {
	t.Helper()
	db := openTestCopy(t, e)
	// Track first: tracking a repository that holds only referenced items
	// empties it for a fill.
	if err := db.Track(r); err != nil {
		t.Fatal(err)
	}
	if err := db.Save(r, items, nil, &ghcopy.Refresh{At: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

// failGitHub fails the test when e runs gh or sends a GraphQL query.
func failGitHub(t *testing.T, e *env) {
	t.Helper()
	e.gh.Command = func(_ context.Context, _ string, args ...string) *exec.Cmd {
		t.Errorf("ran gh %v", args)
		return helperCommand("stderr", "tests reach no GitHub")
	}
	e.gh.GraphQL = func(context.Context, string, string, string, map[string]string) ([]byte, error) {
		t.Error("sent a GraphQL query")
		return nil, errors.New("tests reach no GitHub")
	}
}

func TestDefaultSeamsReadTheCopy(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	stubGhRepo(t, e)
	failGitHub(t, e)
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	fillCopy(t, e, ghcopy.Repo{Host: "github.com", Name: "o/r"},
		ghcopy.Item{Number: 1, State: "OPEN", Title: "one", Body: "b", Labels: []string{"bot-sessions"}, LastEditedAt: &at,
			Comments: []gh.ItemComment{{Author: "ann", Body: "hi", URL: "u", CreatedAt: at.Add(-time.Hour)}}},
		ghcopy.Item{Number: 2, State: "CLOSED", Title: "two"},
		ghcopy.Item{Number: 3, IsPR: true, State: "OPEN", Title: "pr", Closes: []gh.IssueRef{ref(1, "OPEN")},
			Head: gh.Head{Branch: "feat/x", SHA: "abc", Repo: "o/r", Base: "main", Mergeable: "MERGEABLE"}},
		ghcopy.Item{Number: 4, IsPR: true, State: "MERGED", Title: "old", Head: gh.Head{Branch: "feat/old", Repo: "o/r"}},
	)
	root := e.dir
	check := func(name string, got, want any, err error) {
		t.Helper()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %+v, %v, want %+v", name, got, err, want)
		}
	}
	repo, err := defaultLoadRepo(e, context.Background(), root, "origin")
	var open []int
	for _, is := range repo.Issues {
		open = append(open, is.Number)
	}
	for _, pr := range repo.PRs {
		open = append(open, pr.Number)
	}
	check("loadRepo", open, []int{1, 3}, err)
	numbers, err := defaultFetchNumbers(e, root, "origin", []int{1, 3})
	check("fetchNumbers", numbers, map[int][]int{3: {1}}, err)
	changed, err := defaultFetchChanged(e, root, "origin", []int{1})
	check("fetchChanged", changed, map[int]time.Time{1: at}, err)
	changes, err := defaultFetchChanges(e, root, "origin", 1, at)
	check("fetchChanges", changes, []gh.Change{{Kind: "body edited", At: at}}, err)
	issues, err := defaultRangeIssues(e, 1, 4)
	check("rangeIssues", issues, []int{1, 2}, err)
	prs, err := defaultRangePRs(e, 1, 4)
	check("rangePRs", prs, []int{3, 4}, err)
	texts, err := defaultFetchIssueTexts(e, root, "origin", []int{1})
	want := gh.IssueThread{Number: 1, Title: "one", Body: "b", Comments: []gh.Comment{{Body: "hi"}}}
	want.Comments[0].Author.Login = "ann"
	check("fetchIssueTexts", texts, []gh.IssueThread{want}, err)
	targets, err := defaultFetchMergeTargets(e, root, "origin", []int{1, 3})
	check("fetchMergeTargets", targets, map[int]gh.MergeTarget{1: {State: "OPEN", OpenPRs: []int{3}, Labels: []string{"bot-sessions"}}, 3: {IsPR: true, State: "OPEN"}}, err)
	head, err := defaultFetchPRHead(e, root, "origin", 3)
	check("fetchPRHead", head, gh.Head{Branch: "feat/x", SHA: "abc", Repo: "o/r", Base: "main", Mergeable: "MERGEABLE"}, err)
	states, err := defaultFetchIssueStates(e, root, "origin", []int{1, 2, 3})
	check("fetchIssueStates", states, map[int]string{1: "OPEN", 2: "CLOSED"}, err)
	merged, err := defaultMergedPR(e, root, "feat/old")
	check("mergedPR", merged, true, err)
	closed, err := defaultFetchClosedIssues(e, root, "origin", []int{1, 2})
	check("fetchClosedIssues", len(closed) == 1 && closed[0].Number == 2, true, err)
	stubRemotes(e, map[string]string{"origin": "https://github.com/o/r.git"})
	branch, err := defaultListBranchPRs(e, root, "origin", "feat/x")
	check("listBranchPRs", branch, []gh.BranchPR{{Number: 3, Title: "pr", Issues: []int{1}}}, err)
}

func TestNumberedReadFetchesMissingNumber(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	stubGhRepo(t, e)
	fillCopy(t, e, ghcopy.Repo{Host: "github.com", Name: "o/r"}, ghcopy.Item{Number: 1, State: "OPEN"})
	queries := 0
	e.gh.GraphQL = func(_ context.Context, _, _, query string, _ map[string]string) ([]byte, error) {
		queries++
		if !strings.Contains(query, "n5: issueOrPullRequest(number: 5)") || strings.Contains(query, "n1:") {
			t.Errorf("query = %s, want #5 only", query)
		}
		return []byte(`{"data":{"repository":{"nameWithOwner":"o/r","n5":{"__typename":"Issue","number":5,"state":"OPEN"}}}}`), nil
	}
	for range 2 {
		states, err := defaultFetchIssueStates(e, e.dir, "origin", []int{1, 5})
		if want := map[int]string{1: "OPEN", 5: "OPEN"}; err != nil || !reflect.DeepEqual(states, want) {
			t.Errorf("fetchIssueStates = %v, %v, want %v", states, err, want)
		}
	}
	if queries != 1 {
		t.Errorf("queries = %d, want 1", queries)
	}
}

func TestNumberedReadSkipsGoneNumber(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	stubGhRepo(t, e)
	fillCopy(t, e, ghcopy.Repo{Host: "github.com", Name: "o/r"}, ghcopy.Item{Number: 1, State: "OPEN"})
	queries := 0
	e.gh.GraphQL = func(context.Context, string, string, string, map[string]string) ([]byte, error) {
		queries++
		return []byte(`{"data":{"repository":{"nameWithOwner":"o/r","n5":null}},"errors":[{"type":"NOT_FOUND","message":"no #5"}]}`), nil
	}
	for range 2 {
		states, err := defaultFetchIssueStates(e, e.dir, "origin", []int{1, 5})
		if want := map[int]string{1: "OPEN"}; err != nil || !reflect.DeepEqual(states, want) {
			t.Errorf("fetchIssueStates = %v, %v, want %v", states, err, want)
		}
	}
	if queries != 1 {
		t.Errorf("queries = %d, want 1", queries)
	}
}

func TestNumberedReadAnswersWhenGitHubFails(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	e.startRefresher = func(*env, bool) (int, time.Time, error) { return 4321, time.Now(), nil }
	stubGhRepo(t, e)
	fillCopy(t, e, ghcopy.Repo{Host: "github.com", Name: "o/r"}, ghcopy.Item{Number: 1, State: "OPEN"})
	e.gh.GraphQL = func(context.Context, string, string, string, map[string]string) ([]byte, error) {
		return nil, errors.New("HTTP 502")
	}
	var notices bytes.Buffer
	e.notices = &notices
	states, err := defaultFetchIssueStates(e, e.dir, "origin", []int{1, 5})
	if want := map[int]string{1: "OPEN"}; err != nil || !reflect.DeepEqual(states, want) {
		t.Errorf("fetchIssueStates = %v, %v, want %v", states, err, want)
	}
	if want := "bot-sessions: can't read #5 from GitHub: HTTP 502\n"; notices.String() != want {
		t.Errorf("notices = %q, want %q", notices.String(), want)
	}
	if _, err := defaultFetchChanged(e, e.dir, "origin", []int{5}); err == nil || err.Error() != "the local copy of github.com/o/r lacks #5" {
		t.Errorf("fetchChanged error = %v, want the lacking error", err)
	}
}

func TestNumberedReadFailsWhenSaveFails(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	e.startRefresher = func(*env, bool) (int, time.Time, error) { return 4321, time.Now(), nil }
	stubGhRepo(t, e)
	fillCopy(t, e, ghcopy.Repo{Host: "github.com", Name: "o/r"}, ghcopy.Item{Number: 1, State: "OPEN"})
	path, _ := e.copyPath(ghcopy.FileName)
	e.gh.GraphQL = func(context.Context, string, string, string, map[string]string) ([]byte, error) {
		// The save that follows the answer fails on the missing table.
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec("DROP TABLE checks"); err != nil {
			t.Fatal(err)
		}
		return []byte(`{"data":{"repository":{"nameWithOwner":"o/r","n5":{"__typename":"Issue","number":5,"state":"OPEN"}}}}`), nil
	}
	var notices bytes.Buffer
	e.notices = &notices
	_, err := defaultFetchIssueStates(e, e.dir, "origin", []int{1, 5})
	if err == nil || !strings.Contains(err.Error(), "no such table: checks") {
		t.Errorf("fetchIssueStates error = %v, want the failed save", err)
	}
	if notices.Len() != 0 {
		t.Errorf("notices = %q, want none", notices.String())
	}
}

func TestCopyChecks(t *testing.T) {
	t.Parallel()
	fix := []string{"bot-sessions refresh"}
	app, lib := ghcopy.Repo{Host: "github.com", Name: "o/app"}, ghcopy.Repo{Host: "github.com", Name: "o/lib"}

	e := testEnv(t, t.TempDir())
	fillCopy(t, e, app)
	fillCopy(t, e, lib)
	other := ghcopy.Repo{Host: "github.com", Name: "o/other"}
	db := openTestCopy(t, e)
	if err := db.SetError(lib, "HTTP 502"); err != nil {
		t.Fatal(err)
	}
	// o/other is only referenced.
	if err := db.SetError(other, "HTTP 404"); err != nil {
		t.Fatal(err)
	}
	want := []doctorCheck{
		{mark: markFail, name: "local copy", text: "the last refresh of github.com/o/lib failed: HTTP 502", fixes: fix},
		{mark: markWarn, name: "local copy", text: "the last refresh of github.com/o/other, which only another repository's issues name, failed: HTTP 404; its issues' states stay as they were"},
		{mark: markWarn, name: "local copy", text: "the background refresh is not running, and the next read starts it", fixes: fix},
	}
	if got := e.copyChecks(); !reflect.DeepEqual(got, want) {
		t.Errorf("failed and stopped: checks = %+v, want %+v", got, want)
	}

	e = testEnv(t, t.TempDir())
	fillCopy(t, e, app)
	pid := holdRefreshLock(t, e)
	if err := openTestCopy(t, e).SetRefresher(pid, time.Now()); err != nil {
		t.Fatal(err)
	}
	want = []doctorCheck{{mark: markOK, name: "local copy", text: "the background refresh runs as process " + strconv.Itoa(pid) + ", and each repository's last refresh succeeded"}}
	if got := e.copyChecks(); !reflect.DeepEqual(got, want) {
		t.Errorf("running: checks = %+v, want %+v", got, want)
	}
}
