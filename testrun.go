package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/changes"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/spf13/cobra"
)

const testSynopsis = "bot-sessions test [--repo OWNER/REPO] [--ref REF] [--watch [--interval DURATION]] [--draft [--provider NAME] [--provider-args ARGS]]"

func newTestCmd(e *env) *cobra.Command {
	var opts testOptions
	const summary = "run a repository's tests on a branch or commit"
	cmd := &cobra.Command{
		Use:   strings.TrimPrefix(testSynopsis, "bot-sessions "),
		Short: summary,
		Long: summary + `

Without --repo, test fetches the repository in the current folder from its upstream remote, or from origin when upstream is missing. It tests REF in a temporary worktree, and your checkout stays as it is. With --repo, test clones OWNER/REPO from GitHub into a temporary folder. test removes the worktree or the clone when it exits.

Go is the only supported language. test runs go test ./... in a module whose go.mod is at the repository's root.

test prints the commit it tested and the result. It exits 0 when the tests pass, and 1 when they fail or cannot run.

With --watch, test fetches REF every --interval and tests its newest commit when that commit has no result yet. The results stay in memory until test exits. A failed fetch prints the error, and the next poll tries again. When REF names neither a branch nor a commit hash before its first test, test exits 1. Ctrl+C stops the watch, and test exits 0.

With --draft, each failed commit starts one bot-sessions draft session. Its message names the commit, the test output, and the commits and merged pull requests since the last commit that passed in the same test process. Without --repo, the draft session opens in the repository in the current folder. With --repo, each draft session opens in a new clone in a temporary folder, which is removed after the last session in it ends.`,
		Annotations: toolsAnnotation("git"),
		Args:        cobra.NoArgs,
	}
	cmd.RunE = runE(func(args []string, stdout, stderr io.Writer) int {
		if !opts.draft && (e.provider != "" || e.argsSet) {
			fmt.Fprintf(stderr, "bot-sessions test: --provider and --provider-args need --draft\nusage: %s\n", testSynopsis)
			return 2
		}
		if cmd.Flags().Changed("interval") && !opts.watch {
			fmt.Fprintf(stderr, "bot-sessions test: --interval needs --watch\nusage: %s\n", testSynopsis)
			return 2
		}
		if opts.interval <= 0 {
			fmt.Fprintf(stderr, "bot-sessions test: --interval is %s; give a positive duration\nusage: %s\n", opts.interval, testSynopsis)
			return 2
		}
		return e.runTest(opts, stdout, stderr)
	})
	cmd.Flags().StringVar(&opts.repo, "repo", "", "clone `OWNER/REPO` from GitHub and test it")
	cmd.Flags().StringVar(&opts.ref, "ref", "main", "test `REF`, a branch on the remote or a commit hash")
	cmd.Flags().BoolVar(&opts.watch, "watch", false, "keep testing each new commit on REF until Ctrl+C")
	cmd.Flags().BoolVar(&opts.draft, "draft", false, "start a bot-sessions draft session for each failed commit")
	addProviderFlags(cmd, e)
	cmd.Flags().DurationVar(&opts.interval, "interval", 30*time.Minute, "wait `DURATION` between fetches with --watch")
	return cmd
}

type testOptions struct {
	repo, ref string
	watch     bool
	interval  time.Duration
	draft     bool
}

// signalContext ends on Ctrl+C or SIGTERM.
func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

func (e *env) runTest(opts testOptions, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "bot-sessions test: %v\n", err)
		return 1
	}
	if !e.preflight("test", stderr) {
		return 1
	}
	if opts.repo != "" && !e.checkTools("test", e.toolsNamed("gh"), stderr) {
		return 1
	}
	if opts.draft {
		if !e.checkTools("test", e.toolsFor("draft"), stderr) {
			return 1
		}
		if err := e.requireProviders(e.selectedProvider(0)); err != nil {
			return fail(err)
		}
	}
	if _, err := e.lookPath("go"); err != nil {
		return fail(errors.New("go is not installed or not on PATH; install it from https://go.dev/dl/"))
	}
	ctx, stop := e.testContext()
	defer stop()
	var ws *workspace
	var root string
	var err error
	if opts.repo != "" {
		ws, err = e.newCloneWorkspace(opts.repo)
	} else {
		root, err = e.git.Root(e.dir)
		if err == nil {
			root = filepath.FromSlash(root)
			ws, err = e.newLocalWorkspace(root)
		}
	}
	if err != nil {
		return fail(err)
	}
	defer ws.cleanup()
	var onFailure func(sha, output string, results map[string]string)
	if opts.draft {
		onFailure = func(sha, output string, results map[string]string) {
			e.draftFailure(opts, root, ws, sha, output, results, stdout, stderr)
		}
	}
	if opts.watch {
		if err := e.watch(ctx, ws, opts.ref, opts.interval, onFailure, stdout, stderr); err != nil {
			return fail(err)
		}
		return 0
	}
	sha, passed, output, err := testOnce(ctx, ws, opts.ref, stdout, stderr)
	if err != nil {
		return fail(err)
	}
	if !passed {
		if onFailure != nil {
			onFailure(sha, output, map[string]string{sha: "failure"})
		}
		return 1
	}
	return 0
}

// draftFailure starts a draft session for the failed commit sha. Without
// --repo, the session opens in the repository at root. With --repo, it
// opens in a new clone that the session wrapper removes after the last
// session in it ends. A failure is printed, and the caller goes on.
func (e *env) draftFailure(opts testOptions, root string, ws *workspace, sha, output string, results map[string]string, stdout, stderr io.Writer) {
	text, err := changes.Since(ws.git, ws.dir, sha, results)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions test: %v\n", err)
	}
	repo := opts.repo
	if repo == "" {
		repo = e.git.RemoteRepo(root, ws.remote)
	}
	if repo == "" {
		repo = root
	}
	message := draftMessage(repo, opts.ref, sha, output, text)
	dir := root
	if opts.repo != "" {
		dir, err = e.newDraftClone(opts.repo)
		if err != nil {
			fmt.Fprintf(stderr, "bot-sessions test: the draft for %s: %v\n", sha, err)
			return
		}
	}
	if err := e.startDraft(e, dir, message, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "bot-sessions test: the draft for %s: %v\n", sha, err)
		if opts.repo != "" {
			os.RemoveAll(dir)
		}
	}
}

// draftMessage is the finding that a draft session gets for a failed
// commit. changesText is changes.Since's text.
func draftMessage(repo, ref, sha, output, changesText string) string {
	return fmt.Sprintf("The tests failed on %s of %s at %s, in bot-sessions test.\n\nOutput:\n\n```\n%s\n```\n\n%s",
		sha, repo, ref, strings.TrimRight(output, "\n"), changesText)
}

// newDraftClone clones repo into a temporary folder and marks it for
// removal after its last session ends.
func (e *env) newDraftClone(repo string) (string, error) {
	dir, err := os.MkdirTemp("", "bot-sessions-draft-")
	if err != nil {
		return "", err
	}
	if err := e.gh.Clone(repo, dir); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	common, err := e.git.CommonDir(dir)
	if err == nil {
		marker := filepath.Join(filepath.FromSlash(common), "bot-sessions")
		if err = os.MkdirAll(marker, 0o755); err == nil {
			err = os.WriteFile(filepath.Join(marker, ephemeralMarker), nil, 0o644)
		}
	}
	if err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

// defaultStartDraft runs bot-sessions draft in dir with message.
func defaultStartDraft(e *env, dir, message string, stdout, stderr io.Writer) error {
	self, err := e.selfPath()
	if err != nil {
		return err
	}
	file, err := os.CreateTemp("", "bot-sessions-draft-*.md")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(message)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	args := e.withProviderArgs([]string{"draft", "--file", file.Name()})
	cmd := exec.Command(self, append([]string{"-C", dir}, args...)...)
	// A test that runs inside a session would pass on that session's
	// worktree and mode.
	cmd.Env = runner.OutsideSession()
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("bot-sessions draft: %v", err)
	}
	return nil
}

// workspace is a folder that test checks commits out in. remote is the
// remote that it fetches, and git runs git there.
type workspace struct {
	dir, remote string
	git         git.Git
	cleanup     func()
}

// newLocalWorkspace adds a detached worktree of the repository at root in a
// temporary folder, so the tests leave root's checkout as it is.
func (e *env) newLocalWorkspace(root string) (*workspace, error) {
	dir, err := os.MkdirTemp("", "bot-sessions-test-")
	if err != nil {
		return nil, err
	}
	if err := e.git.Run(root, "worktree", "add", "--detach", dir); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return &workspace{
		dir:    dir,
		remote: e.upstreamRemote(root),
		git:    e.git,
		cleanup: func() {
			_ = e.git.Run(root, "worktree", "remove", "--force", dir)
			os.RemoveAll(dir)
			_ = e.git.Run(root, "worktree", "prune")
		},
	}, nil
}

// newCloneWorkspace clones repo into a temporary folder.
func (e *env) newCloneWorkspace(repo string) (*workspace, error) {
	dir, err := os.MkdirTemp("", "bot-sessions-test-")
	if err != nil {
		return nil, err
	}
	if err := e.gh.Clone(repo, dir); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return &workspace{dir: dir, remote: "origin", git: e.git, cleanup: func() { os.RemoveAll(dir) }}, nil
}

// unknownRefError is checkout's error for a ref that names nothing.
type unknownRefError struct{ ref, remote string }

func (e unknownRefError) Error() string {
	return e.ref + " names neither a branch on " + e.remote + " nor a commit hash"
}

// checkout fetches ref from the remote and checks it out detached. ref is
// a branch on the remote, or else a commit's hash. A local branch never
// stands in for a remote one.
func (ws *workspace) checkout(ref string) (string, error) {
	var sha string
	if err := ws.git.Run(ws.dir, "fetch", "--quiet", ws.remote, "refs/heads/"+ref); err == nil {
		sha, err = ws.git.Output(ws.dir, "rev-parse", "--verify", "--quiet", "FETCH_HEAD^{commit}")
		if err != nil {
			return "", fmt.Errorf("git rev-parse FETCH_HEAD after fetching %s: %v", ref, err)
		}
	} else {
		// The branch is missing, or the remote is unreachable.
		if err := ws.git.Run(ws.dir, "fetch", "--quiet", ws.remote); err != nil {
			return "", err
		}
		if !commitHash.MatchString(ref) {
			return "", unknownRefError{ref, ws.remote}
		}
		if sha, err = ws.git.Output(ws.dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
			return "", unknownRefError{ref, ws.remote}
		}
	}
	if err := ws.git.Run(ws.dir, "checkout", "--quiet", "--force", "--detach", sha); err != nil {
		return "", err
	}
	return sha, nil
}

// commitHash matches a full or abbreviated commit hash.
var commitHash = regexp.MustCompile(`^[0-9a-fA-F]{4,64}$`)

// goTest builds the go test command.
func goTest(ctx context.Context, dir string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "go", "test", "./...")
	cmd.Dir = dir
	return cmd
}

// testOnce checks out ref and runs its tests, as runTests does.
func testOnce(ctx context.Context, ws *workspace, ref string, stdout, stderr io.Writer) (sha string, passed bool, output string, err error) {
	sha, err = ws.checkout(ref)
	if err != nil {
		return "", false, "", err
	}
	passed, output, err = runTests(ctx, ws, sha, ref, stdout, stderr)
	return sha, passed, output, err
}

// runTests runs the tests of the checked-out commit sha. The output goes to
// stdout and stderr, and a copy comes back in output. err is set when the
// tests could not run or were interrupted, and then passed is false.
func runTests(ctx context.Context, ws *workspace, sha, ref string, stdout, stderr io.Writer) (passed bool, output string, err error) {
	fmt.Fprintf(stdout, "testing %s (%s)\n", sha, ref)
	if _, err := os.Stat(filepath.Join(ws.dir, "go.mod")); err != nil {
		return false, "", fmt.Errorf("%s has no go.mod at the repository root; Go is the only supported language", sha)
	}
	var buf bytes.Buffer
	cmd := goTest(ctx, ws.dir)
	cmd.Stdout = io.MultiWriter(stdout, &buf)
	cmd.Stderr = io.MultiWriter(stderr, &buf)
	err = cmd.Run()
	if ctx.Err() != nil {
		return false, buf.String(), errInterrupted{sha}
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return false, buf.String(), fmt.Errorf("go test: %v", err)
	}
	result := "passed"
	if err != nil {
		result = "failed"
	}
	fmt.Fprintf(stdout, "%s: %s\n", sha, result)
	return err == nil, buf.String(), nil
}

// errInterrupted is runTests' error when Ctrl+C or SIGTERM stops go test.
type errInterrupted struct{ sha string }

func (e errInterrupted) Error() string { return "the tests of " + e.sha + " were interrupted" }

// watch tests ref's newest commit every interval until ctx ends. results
// maps each tested commit to "success" or "failure". onFailure, when set,
// runs once for each failed commit. A commit with a result
// is skipped, and an interrupted run records none. A failed fetch is
// printed, and the next poll tries again. watch returns nil when ctx ends.
// It returns an error when a commit's tests cannot run, or when ref names
// nothing before any commit has a result.
func (e *env) watch(ctx context.Context, ws *workspace, ref string, interval time.Duration, onFailure func(sha, output string, results map[string]string), stdout, stderr io.Writer) error {
	results := map[string]string{}
	for {
		sha, err := ws.checkout(ref)
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.As(err, new(unknownRefError)) && len(results) == 0:
			// A ref that never resolved is most likely misspelled.
			return err
		case err != nil:
			fmt.Fprintf(stderr, "bot-sessions test: %v\n", err)
		case results[sha] == "":
			passed, output, err := runTests(ctx, ws, sha, ref, stdout, stderr)
			if errors.As(err, new(errInterrupted)) {
				return nil
			}
			if err != nil {
				return err
			}
			if passed {
				results[sha] = "success"
				break
			}
			results[sha] = "failure"
			if onFailure != nil {
				onFailure(sha, output, results)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-e.after(interval):
		}
	}
}
