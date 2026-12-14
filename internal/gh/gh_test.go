package gh

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// TestMain runs the test binary as gh when GH_TEST_HELPER is set. The fake
// gh prints its arguments and GH_REPO, and fails when its first argument
// is "fail".
func TestMain(m *testing.M) {
	if os.Getenv("GH_TEST_HELPER") == "1" {
		args := os.Args[1:]
		if len(args) > 0 && args[0] == "fail" {
			fmt.Fprintln(os.Stderr, "HTTP 404: Not Found")
			os.Exit(1)
		}
		fmt.Printf("%s GH_REPO=%s", strings.Join(args, " "), os.Getenv("GH_REPO"))
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func stubGh(t *testing.T) {
	t.Helper()
	old := Command
	t.Cleanup(func() { Command = old })
	t.Setenv("GH_TEST_HELPER", "1")
	Command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], args...)
		cmd.Dir = dir
		return cmd
	}
}

func TestAPI(t *testing.T) {
	stubGh(t)
	cmd := API(context.Background(), "ghe.example.com", "ghe.example.com/o/r", "graphql")
	if want := []string{"api", "--hostname", "ghe.example.com", "graphql"}; !slices.Equal(cmd.Args[1:], want) {
		t.Errorf("args = %q, want %q", cmd.Args[1:], want)
	}
	out, err := cmd.Output()
	if want := "api --hostname ghe.example.com graphql GH_REPO=ghe.example.com/o/r"; err != nil || string(out) != want {
		t.Errorf("output = %q, %v, want %q", out, err, want)
	}
}

func TestOutput(t *testing.T) {
	stubGh(t)
	out, err := Output("", []string{"GH_REPO=o/r"}, "pr", "list")
	if want := "pr list GH_REPO=o/r"; err != nil || string(out) != want {
		t.Errorf("Output(pr list) = %q, %v, want %q", out, err, want)
	}
	_, err = Output("", nil, "fail")
	if err == nil || err.Error() != "HTTP 404: Not Found" {
		t.Errorf("Output(fail) error = %v, want gh's stderr", err)
	}
	var ge *Error
	if !errors.As(err, &ge) || ge.Err.Error() != "exit status 1" {
		t.Errorf("Output(fail) error = %#v, want an *Error with exit status 1", err)
	}
}

func TestOutputMissingGh(t *testing.T) {
	old := Command
	t.Cleanup(func() { Command = old })
	Command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "gh-does-not-exist", args...)
	}
	out, err := Output("", nil, "pr", "list")
	if !errors.Is(err, ErrNotInstalled) || out != nil {
		t.Errorf("Output without gh = %q, %v, want %v", out, err, ErrNotInstalled)
	}
}
