// Package gh runs the GitHub CLI. Every gh command starts through a GH
// value, and every run goes through its run method.
package gh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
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

// GHPathEnv names the environment variable that holds the real gh's path in
// a session. The gh first on a session's PATH runs bot-sessions gh.
const GHPathEnv = "BOT_SESSIONS_GH_PATH"

// command builds a gh command through g.Command, or else through the gh in
// GHPathEnv, or else through gh on PATH.
func (g GH) command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	if g.Command != nil {
		return g.Command(ctx, dir, args...)
	}
	path := os.Getenv(GHPathEnv)
	if path == "" {
		path = "gh"
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	return cmd
}

// LookPathOutside finds gh on PATH, skipping the folder skip, which holds
// the shim that runs bot-sessions gh.
func LookPathOutside(skip string) (string, error) {
	skipInfo, skipErr := os.Stat(skip)
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		if info, err := os.Stat(dir); err == nil && skipErr == nil && os.SameFile(info, skipInfo) {
			continue
		}
		if path, err := exec.LookPath(filepath.Join(dir, "gh")); err == nil {
			return path, nil
		}
	}
	return "", ErrNotInstalled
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

// call describes one gh run. A nil stdout or stderr is captured. stdin is
// nil when gh reads nothing. session leaves out TokenVars, so gh runs with
// the credentials that bot-sessions inherited, as a session's own gh does.
type call struct {
	dir            string
	env            []string
	stdin          io.Reader
	stdout, stderr io.Writer
	session        bool
}

// run runs gh as c describes, with TokenVars, unless c.session is set, and
// then c.env added to the environment. run returns the captured stdout, and
// puts the captured stderr in the *Error. It returns stdout with the error
// too, because a GraphQL query whose number names nothing fails yet prints
// the other results.
func (g GH) run(ctx context.Context, c call, args ...string) ([]byte, error) {
	cmd := g.command(ctx, c.dir, args...)
	env := c.env
	if !c.session {
		env = append(TokenVars(), env...)
	}
	if len(env) > 0 {
		// cmd.Environ keeps the environment that g.Command set.
		cmd.Env = append(cmd.Environ(), env...)
	}
	var outBuf, errBuf bytes.Buffer
	stdout, stderr := c.stdout, c.stderr
	if stdout == nil {
		stdout = &outBuf
	}
	if stderr == nil {
		stderr = &errBuf
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = c.stdin, stdout, stderr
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
	return g.run(context.Background(), call{dir: dir, env: env}, args...)
}

// Input sends the checked draft bytes without reopening a mutable file.
func (g GH) Input(dir string, stdin io.Reader, args ...string) ([]byte, error) {
	return g.run(context.Background(), call{dir: dir, stdin: stdin}, args...)
}

// Version runs gh --version and reads its output.
func (g GH) Version() (version.Info, error) {
	out, err := g.Output("", nil, "--version")
	return version.Parse(string(out)), err
}

// Stream runs gh in dir with env added to the environment, and sends its
// output to stdout and stderr.
func (g GH) Stream(dir string, env []string, stdout, stderr io.Writer, args ...string) error {
	_, err := g.run(context.Background(), call{dir: dir, env: env, stdout: stdout, stderr: stderr}, args...)
	return err
}

// Pass runs gh in dir with the session's own credentials, and connects it
// to stdin, stdout and stderr.
func (g GH) Pass(dir string, stdin io.Reader, stdout, stderr io.Writer, args ...string) error {
	_, err := g.run(context.Background(), call{dir: dir, stdin: stdin, stdout: stdout, stderr: stderr, session: true}, args...)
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
	out, err := g.run(ctx, call{env: env}, args...)
	return out, wrap([]string{"api", "graphql"}, err)
}

// Probe sends one REST request to path on host with gh api, and returns
// the answer's HTTP status and the message in its JSON body. A method other
// than GET sends the body {}. The caller picks a path whose request body
// has a required field: GitHub checks the token's permission, and then
// rejects the empty body without changing anything. An endpoint without a
// required field, such as POST repos/{owner}/{repo}/forks, acts on {}.
// session sends the request with the credentials that
// bot-sessions inherited instead of TokenEnv. gh exits with an error on
// every status from 400 up, so Probe returns an error only when gh printed
// no status line.
func (g GH) Probe(ctx context.Context, host, method, path string, session bool) (status int, message string, err error) {
	args := []string{"api", "--include", "--method", method, "--hostname", host, path}
	c := call{session: session}
	if method != "GET" {
		args = append(args, "--input", "-")
		c.stdin = strings.NewReader("{}")
	}
	out, err := g.run(ctx, c, args...)
	status, message, ok := parseAnswer(out)
	if !ok {
		if err == nil {
			return 0, "", fmt.Errorf("gh api %s: the answer lacks an HTTP status line", path)
		}
		return 0, "", wrap([]string{"api", path}, err)
	}
	return status, message, nil
}

// parseAnswer reads the status from the first line of gh api --include's
// output, such as HTTP/2.0 422 Unprocessable Entity, and the message from
// the JSON body after the headers.
func parseAnswer(out []byte) (status int, message string, ok bool) {
	text := strings.ReplaceAll(string(out), "\r\n", "\n")
	first, rest, _ := strings.Cut(text, "\n")
	fields := strings.Fields(first)
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "HTTP/") {
		return 0, "", false
	}
	status, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, "", false
	}
	_, body, _ := strings.Cut(rest, "\n\n")
	var answer struct {
		Message string `json:"message"`
	}
	// A successful read answers with a list, which lacks a message.
	_ = json.Unmarshal([]byte(body), &answer)
	return status, answer.Message, true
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
