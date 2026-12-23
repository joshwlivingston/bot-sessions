package roborev

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// TestMain runs the test binary as roborev when ROBOREV_TEST_HELPER is
// set. The fake roborev prints one job for --all-branches, prints a version
// for version, and fails when its last argument is "fail". With ROBOREV_TEST_LIST set, it prints that
// variable. Otherwise it prints a receipt whose job id is its stdin's
// length.
func TestMain(m *testing.M) {
	if os.Getenv("ROBOREV_TEST_HELPER") == "1" {
		in, _ := io.ReadAll(os.Stdin)
		switch os.Args[len(os.Args)-1] {
		case "fail":
			fmt.Fprintln(os.Stderr, "daemon is not running")
			os.Exit(1)
		case "version":
			fmt.Println("roborev v0.69.0")
			os.Exit(0)
		case "--all-branches":
			fmt.Print(`[{"id":7,"status":"running","closed":false,"worktree_path":"/w","git_ref":"abc"}]`)
			os.Exit(0)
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

// stubRoborev runs the test binary as roborev, with env added to its
// environment.
func stubRoborev(env ...string) Roborev {
	return Roborev{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), append([]string{"ROBOREV_TEST_HELPER=1"}, env...)...)
		return cmd
	}}
}

func TestEnqueue(t *testing.T) {
	t.Parallel()
	r := stubRoborev()
	id, err := r.Enqueue("", "seven b", "branch-review")
	if err != nil || id != 7 {
		t.Errorf("Enqueue = %d, %v, want the prompt's length 7", id, err)
	}
	_, err = r.Enqueue("", "x", "fail")
	if want := "roborev run: exit status 1: daemon is not running"; err == nil || err.Error() != want {
		t.Errorf("Enqueue error = %v, want %q", err, want)
	}
}

func TestEnqueuePassesExtraFlags(t *testing.T) {
	t.Parallel()
	var got []string
	stub := stubRoborev()
	r := Roborev{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		got = args
		return stub.Command(ctx, dir, args...)
	}}
	if _, err := r.Enqueue("", "x", "branch-review", "--agent", "codex"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"run", "--agent", "codex", "--json", "--label", "branch-review"}; !slices.Equal(got, want) {
		t.Errorf("args = %q, want %q", got, want)
	}
}

func TestParseRunReceipt(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	r := stubRoborev()
	jobs, err := r.List("", "--all-branches")
	if want := []Job{{ID: 7, Status: "running", WorktreePath: "/w", GitRef: "abc"}}; err != nil || !slices.Equal(jobs, want) {
		t.Errorf("List = %+v, %v, want %+v", jobs, err, want)
	}
	if _, err := r.List(""); err == nil || err.Error() != "json: cannot unmarshal object into Go value of type []roborev.Job" {
		t.Errorf("List of output that isn't a job list = %v, want the decoder's error", err)
	}
	_, err = r.List("", "fail")
	if want := "exit status 1: daemon is not running"; err == nil || err.Error() != want {
		t.Errorf("List error = %v, want %q", err, want)
	}
	missing := Roborev{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "roborev-does-not-exist", args...)
	}}
	if _, err := missing.List(""); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("List without roborev = %v, want %v", err, ErrNotInstalled)
	}
}

func TestVersion(t *testing.T) {
	t.Parallel()
	r := stubRoborev()
	if info, err := r.Version(); err != nil || info.Line != "roborev v0.69.0" || info.Number != "0.69.0" {
		t.Errorf("Version() = %+v, %v, want roborev v0.69.0", info, err)
	}
	failing := Roborev{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		return r.Command(ctx, dir, "fail")
	}}
	if info, err := failing.Version(); err == nil || err.Error() != "exit status 1" || info.Line != "" {
		t.Errorf("Version() when roborev fails = %+v, %v, want exit status 1", info, err)
	}
}

func TestFindJob(t *testing.T) {
	t.Parallel()
	r := stubRoborev(`ROBOREV_TEST_LIST=[{"id":3,"status":"done","git_ref":"abc"},{"id":4,"status":"failed","git_ref":"def","error":"exit status 1"}]`)
	job, err := r.FindJob("", 4)
	if want := (Job{ID: 4, Status: "failed", GitRef: "def", Error: "exit status 1"}); err != nil || job != want {
		t.Errorf("FindJob = %+v, %v, want %+v", job, err, want)
	}
	_, err = r.FindJob("", 5)
	if want := "roborev list lacks the job: job 5"; !errors.Is(err, ErrJobMissing) || err.Error() != want {
		t.Errorf("FindJob error = %v, want %q", err, want)
	}
}

func TestErrorLine(t *testing.T) {
	t.Parallel()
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

func TestRunArgs(t *testing.T) {
	t.Parallel()
	if got, want := RunArgs("codex", "gpt-5", "high"), []string{"--agent", "codex", "--model", "gpt-5", "--reasoning", "high"}; !slices.Equal(got, want) {
		t.Errorf("RunArgs = %q, want %q", got, want)
	}
	if got, want := RunArgs("claude-code", "", ""), []string{"--agent", "claude-code"}; !slices.Equal(got, want) {
		t.Errorf("RunArgs = %q, want %q", got, want)
	}
}

func TestConfigArgv(t *testing.T) {
	t.Parallel()
	var argvs [][]string
	stub := stubRoborev("ROBOREV_TEST_LIST=claude-code\n")
	r := Roborev{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		argvs = append(argvs, args)
		return stub.Command(ctx, dir, args...)
	}}
	got, err := r.ConfigGet("", "review_agent")
	if err != nil || got != "claude-code" {
		t.Errorf("ConfigGet = %q, %v, want claude-code", got, err)
	}
	for _, global := range []bool{false, true} {
		if err := r.ConfigSet("", global, "review_model", "opus"); err != nil {
			t.Fatal(err)
		}
	}
	want := [][]string{
		{"config", "get", "review_agent"},
		{"config", "set", "review_model", "opus", "--local"},
		{"config", "set", "review_model", "opus", "--global"},
	}
	if !slices.EqualFunc(argvs, want, slices.Equal) {
		t.Errorf("argv = %q, want %q", argvs, want)
	}
	if _, err := stubRoborev().ConfigGet("", "fail"); err == nil || !strings.Contains(err.Error(), "daemon is not running") {
		t.Errorf("ConfigGet error = %v, want roborev's stderr", err)
	}
}
