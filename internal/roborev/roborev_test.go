package roborev

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"testing"
)

// TestMain runs the test binary as roborev when ROBOREV_TEST_HELPER is
// set. The fake roborev echoes its stdin as the job's label, and fails
// when the label is "fail". With ROBOREV_TEST_LIST set, it prints that
// variable.
func TestMain(m *testing.M) {
	if os.Getenv("ROBOREV_TEST_HELPER") == "1" {
		in, _ := io.ReadAll(os.Stdin)
		if os.Args[len(os.Args)-1] == "fail" {
			fmt.Fprintln(os.Stderr, "daemon is not running")
			os.Exit(1)
		}
		if list := os.Getenv("ROBOREV_TEST_LIST"); list != "" {
			fmt.Print(list)
			os.Exit(0)
		}
		fmt.Printf(`{"job_id":%d}`, len(in))
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func stubRoborev(t *testing.T) {
	t.Helper()
	old := Command
	t.Cleanup(func() { Command = old })
	t.Setenv("ROBOREV_TEST_HELPER", "1")
	Command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], args...)
		cmd.Dir = dir
		return cmd
	}
}

func TestEnqueue(t *testing.T) {
	stubRoborev(t)
	id, err := Enqueue("", "seven b", "branch-review")
	if err != nil || id != 7 {
		t.Errorf("Enqueue = %d, %v, want the prompt's length 7", id, err)
	}
	_, err = Enqueue("", "x", "fail")
	if want := "roborev run: exit status 1: daemon is not running"; err == nil || err.Error() != want {
		t.Errorf("Enqueue error = %v, want %q", err, want)
	}
}

func TestParseRunReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, out string
		id        int
		err       string
	}{
		{name: "queued", out: `{"job_id":42,"git_ref":"x","status":"queued"}`, id: 42},
		{name: "without a job", out: `{}`, err: "the roborev run output names no job"},
		{name: "skipped", out: `{"skipped":true,"reason":"branch feat/x is excluded"}`, err: "roborev skipped the review: branch feat/x is excluded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, err := parseRunReceipt([]byte(tc.out))
			got := ""
			if err != nil {
				got = err.Error()
			}
			if id != tc.id || got != tc.err {
				t.Errorf("parseRunReceipt = %d, %q, want %d, %q", id, got, tc.id, tc.err)
			}
		})
	}
}

func TestList(t *testing.T) {
	stubRoborev(t)
	out, err := List("", "--all-branches")
	if want := `{"job_id":0}`; err != nil || string(out) != want {
		t.Errorf("List = %q, %v, want %q", out, err, want)
	}
	_, err = List("", "fail")
	if want := "exit status 1: daemon is not running"; err == nil || err.Error() != want {
		t.Errorf("List error = %v, want %q", err, want)
	}
	Command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "roborev-does-not-exist", args...)
	}
	if _, err := List(""); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("List without roborev = %v, want %v", err, ErrNotInstalled)
	}
}

func TestFindJob(t *testing.T) {
	stubRoborev(t)
	t.Setenv("ROBOREV_TEST_LIST", `[{"id":3,"status":"done","git_ref":"abc"},{"id":4,"status":"failed","git_ref":"def","error":"exit status 1"}]`)
	job, err := FindJob("", 4)
	if want := (Job{ID: 4, Status: "failed", GitRef: "def", Error: "exit status 1"}); err != nil || job != want {
		t.Errorf("FindJob = %+v, %v, want %+v", job, err, want)
	}
	_, err = FindJob("", 5)
	if want := "roborev list lacks the job: job 5"; !errors.Is(err, ErrJobMissing) || err.Error() != want {
		t.Errorf("FindJob error = %v, want %q", err, want)
	}
}

func TestErrorLine(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"agent: claude exited: exit status 1 (stderr: )", "agent: claude exited: exit status 1 (stderr: )"},
		{"stream errors: You've hit your 5-hour limit\n: exit status 1\n", "stream errors: You've hit your 5-hour limit : exit status 1"},
		{"", ""},
	} {
		if got := ErrorLine(tc.in); got != tc.want {
			t.Errorf("ErrorLine(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
