// Package gh runs the GitHub CLI. Every gh command starts through Command,
// except the tool checks in tools.go, which bot-sessions doctor and most
// commands' preflight run.
package gh

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
)

// Command builds a gh command that runs in dir, or in the current folder
// when dir is empty. Tests replace it to stub gh.
var Command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	return cmd
}

// ErrNotInstalled replaces exec.ErrNotFound, whose text names only the
// program's file.
var ErrNotInstalled = errors.New("gh is not installed or not on PATH")

// Error is a failed gh run. Its text is what gh printed to stderr, or Err's
// text when gh printed nothing.
type Error struct {
	Err    error
	Stderr string
}

func (e *Error) Error() string {
	if e.Stderr != "" {
		return e.Stderr
	}
	return e.Err.Error()
}

func (e *Error) Unwrap() error { return e.Err }

// Output runs gh in dir with env added to the environment, and returns its
// output. A failure other than a missing gh is an *Error.
func Output(dir string, env []string, args ...string) ([]byte, error) {
	cmd := Command(context.Background(), dir, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, ErrNotInstalled
	}
	if err != nil {
		return out, &Error{Err: err, Stderr: strings.TrimSpace(stderr.String())}
	}
	return out, nil
}

// API builds a gh api command that acts on repo, in the HOST/OWNER/NAME
// form. Without GH_REPO, gh picks a repository with its own rules, which
// can pick a fork. gh api sends the request to its default host unless
// --hostname names one, so a GitHub Enterprise repository needs both.
func API(ctx context.Context, host, repo string, args ...string) *exec.Cmd {
	cmd := Command(ctx, "", append([]string{"api", "--hostname", host}, args...)...)
	cmd.Env = append(os.Environ(), "GH_REPO="+repo)
	return cmd
}
