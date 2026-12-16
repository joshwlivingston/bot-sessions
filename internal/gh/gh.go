// Package gh runs the GitHub CLI. Every gh command starts through a GH
// value, and every run goes through its run method.
package gh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/version"
)

// GH runs gh. Its zero value runs the gh on PATH.
type GH struct {
	// Command builds a gh command that runs in dir, or in the current
	// folder when dir is empty. A test sets it to stub gh. When it is nil,
	// the command runs the gh on PATH.
	Command func(ctx context.Context, dir string, args ...string) *exec.Cmd
	// GraphQL replaces the gh api graphql run in Query. A test sets it to
	// stub GitHub's answers.
	GraphQL func(ctx context.Context, host, repo, query string, vars map[string]string) ([]byte, error)
}

// command builds a gh command through g.Command, or else through gh on
// PATH.
func (g GH) command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	if g.Command != nil {
		return g.Command(ctx, dir, args...)
	}
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	return cmd
}

// TokenEnv names the environment variable that holds bot-sessions' own
// GitHub token. A session's token can be read-only, and bot-sessions needs
// a token that can push and open pull requests.
const TokenEnv = "BOT_SESSIONS_GH_TOKEN"

// TokenVars returns the environment entries that make gh use the token in
// TokenEnv, for github.com and for a GitHub Enterprise host, or nil when
// TokenEnv is unset or empty. Without them, gh uses the credentials it
// inherits.
func TokenVars() []string {
	token := os.Getenv(TokenEnv)
	if token == "" {
		return nil
	}
	return []string{"GH_TOKEN=" + token, "GH_ENTERPRISE_TOKEN=" + token}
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

// run runs gh in dir with TokenVars and then env added to the environment.
// A nil stdout or
// stderr is captured: run returns stdout, and puts stderr in the *Error.
// It returns stdout with the error too, because a GraphQL query whose
// number names nothing fails yet prints the other results.
func (g GH) run(ctx context.Context, dir string, env []string, stdout, stderr io.Writer, args ...string) ([]byte, error) {
	cmd := g.command(ctx, dir, args...)
	env = append(TokenVars(), env...)
	if len(env) > 0 {
		// cmd.Environ keeps the environment that g.Command set.
		cmd.Env = append(cmd.Environ(), env...)
	}
	var outBuf, errBuf bytes.Buffer
	if stdout == nil {
		stdout = &outBuf
	}
	if stderr == nil {
		stderr = &errBuf
	}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, ErrNotInstalled
	}
	if err != nil {
		return outBuf.Bytes(), &Error{Err: err, Stderr: strings.TrimSpace(errBuf.String())}
	}
	return outBuf.Bytes(), nil
}

// Output runs gh in dir with env added to the environment, and returns its
// output. A failure other than a missing gh is an *Error.
func (g GH) Output(dir string, env []string, args ...string) ([]byte, error) {
	return g.run(context.Background(), dir, env, nil, nil, args...)
}

// Version runs gh --version and reads its output.
func (g GH) Version() (version.Info, error) {
	out, err := g.Output("", nil, "--version")
	return version.Parse(string(out)), err
}

// Stream runs gh in dir with env added to the environment, and sends its
// output to stdout and stderr.
func (g GH) Stream(dir string, env []string, stdout, stderr io.Writer, args ...string) error {
	_, err := g.run(context.Background(), dir, env, stdout, stderr, args...)
	return err
}

// Clone runs gh repo clone, which clones repo, as OWNER/NAME, into dir.
func (g GH) Clone(repo, dir string) error {
	args := []string{"repo", "clone", repo, dir}
	_, err := g.Output("", nil, args...)
	return wrap(args, err)
}

// Query runs query with gh api graphql against repo, in the
// HOST/OWNER/NAME form, and fills in $owner and $name from it. Without
// GH_REPO, gh picks a repository with its own rules, which can pick a fork.
// gh api sends the request to its default host unless --hostname names one,
// so a GitHub Enterprise repository needs both. An empty host and repo
// leave the choice to gh. vars holds the other variables. It returns the
// output with the error, as run does. When g.GraphQL is set, Query returns
// its answer instead.
func (g GH) Query(ctx context.Context, host, repo, query string, vars map[string]string) ([]byte, error) {
	if g.GraphQL != nil {
		return g.GraphQL(ctx, host, repo, query, vars)
	}
	args := []string{"api"}
	if host != "" {
		args = append(args, "--hostname", host)
	}
	var env []string
	if repo != "" {
		env = []string{"GH_REPO=" + repo}
	}
	args = append(args, "graphql", "-F", "owner={owner}", "-F", "name={repo}", "-f", "query="+query)
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		args = append(args, "-f", k+"="+vars[k])
	}
	out, err := g.run(ctx, "", env, nil, nil, args...)
	return out, wrap([]string{"api", "graphql"}, err)
}

// wrap names the gh command in err, as gh <a> <b>, and quotes gh's stderr.
// A missing gh stays ErrNotInstalled.
func wrap(args []string, err error) error {
	var ge *Error
	if !errors.As(err, &ge) {
		return err
	}
	return fmt.Errorf("gh %s %s: %v: %s", args[0], args[1], ge.Err, ge.Stderr)
}
