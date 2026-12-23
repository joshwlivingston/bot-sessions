package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
)

// stubEmptyGitHub makes e's gh answer each feed with an empty list, and each
// GraphQL read with no items.
func stubEmptyGitHub(e *env) {
	e.gh.Command = func(_ context.Context, _ string, args ...string) *exec.Cmd {
		body := "[]"
		if strings.Contains(args[len(args)-1], "actions/runs") {
			body = `{"workflow_runs":[]}`
		}
		return helperCommand("stdout", "HTTP/2.0 200 OK\r\nEtag: e1\r\n\r\n"+body)
	}
	e.gh.GraphQL = func(context.Context, string, string, string, map[string]string) ([]byte, error) {
		empty := `{"pageInfo":{"hasNextPage":false},"nodes":[]}`
		return []byte(`{"data":{"repository":{"nameWithOwner":"o/r","issues":` + empty + `,"pullRequests":` + empty + `}}}`), nil
	}
}

// holdRefreshLock starts a process that holds e's refresh lock, as a
// running background refresh does, and returns its process id.
func holdRefreshLock(t *testing.T, e *env) int {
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
	return cmd.Process.Pid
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
	e := testEnv(t, newRepo(t))
	stubGhRepo(t, e)
	stubEmptyGitHub(e)
	starts := 0
	var pid int
	e.startRefresher = func(e *env) (int, time.Time, error) {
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
	e := testEnv(t, t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"refresh", "--stop"}, &stdout, &stderr); code != 0 || stdout.String() != "the background refresh is not running\n" {
		t.Errorf("refresh --stop = %d, %q, %q", code, stdout.String(), stderr.String())
	}
}

func TestLocalCopyWaitsForFirstFill(t *testing.T) {
	e := testEnv(t, t.TempDir())
	stubGhRepo(t, e)
	r := ghcopy.Repo{Host: "github.com", Name: "o/r"}
	e.startRefresher = func(e *env) (int, time.Time, error) {
		go func() {
			time.Sleep(20 * time.Millisecond)
			db, err := e.openCopy()
			if err != nil {
				return
			}
			defer db.Close()
			_ = db.Save(r, []ghcopy.Item{{Number: 1, State: "OPEN", Title: "one"}}, nil, &ghcopy.Refresh{At: time.Now()})
		}()
		return 7, time.Now(), nil
	}
	var notices bytes.Buffer
	e.notices = &notices
	db, got, err := localCopy(e, e.dir, "origin")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	work, err := db.OpenWork(got)
	if err != nil || len(work.Issues) != 1 || work.Issues[0].Title != "one" {
		t.Errorf("OpenWork after the wait = %+v, %v", work, err)
	}
	if want := "bot-sessions: filling the local copy of github.com/o/r; later reads use it at once\n"; notices.String() != want {
		t.Errorf("notices = %q, want %q", notices.String(), want)
	}

	// A filled repository returns at once, even when the background
	// refresh can't start.
	e.startRefresher = func(*env) (int, time.Time, error) { return 0, time.Time{}, errors.New("boom") }
	notices.Reset()
	db2, _, err := localCopy(e, e.dir, "origin")
	if err != nil {
		t.Fatal(err)
	}
	db2.Close()
	if notices.Len() != 0 {
		t.Errorf("notices for a filled copy = %q, want none", notices.String())
	}
}

func TestLocalCopyFailsWhenRefreshCantStart(t *testing.T) {
	e := testEnv(t, t.TempDir())
	stubGhRepo(t, e)
	_, _, err := localCopy(e, e.dir, "origin")
	if want := "can't start the background refresh: tests start no background refresh"; err == nil || err.Error() != want {
		t.Errorf("localCopy error = %v, want %q", err, want)
	}
}
