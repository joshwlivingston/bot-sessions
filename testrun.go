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
	"strings"
	"syscall"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/spf13/cobra"
)

const testSynopsis = "bot-sessions test [--repo OWNER/REPO] [--ref REF]"

func newTestCmd() *cobra.Command {
	var opts testOptions
	const summary = "run a repository's tests on a branch or commit"
	cmd := &cobra.Command{
		Use:   strings.TrimPrefix(testSynopsis, "bot-sessions "),
		Short: summary,
		Long: summary + `

Without --repo, test fetches the repository in the current folder from its upstream remote, or from origin when upstream is missing. It tests REF in a temporary worktree, and your checkout stays as it is. With --repo, test clones OWNER/REPO from GitHub into a temporary folder. test removes the worktree or the clone when it exits.

Go is the only supported language. test runs go test ./... in a module whose go.mod is at the repository's root.

test prints the commit it tested and the result. It exits 0 when the tests pass, and 1 when they fail or cannot run.`,
		Annotations: toolsAnnotation("git"),
		Args:        cobra.NoArgs,
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return runTest(opts, args, stdout, stderr)
		}),
	}
	cmd.Flags().StringVar(&opts.repo, "repo", "", "clone `OWNER/REPO` from GitHub and test it")
	cmd.Flags().StringVar(&opts.ref, "ref", "main", "test `REF`, a branch on the remote or a commit")
	return cmd
}

type testOptions struct {
	repo, ref string
}

// cloneRepo clones repo into dir. Tests replace it to clone a local
// repository.
var cloneRepo = gh.Clone

func runTest(opts testOptions, _ []string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "bot-sessions test: %v\n", err)
		return 1
	}
	if !preflight("test", stderr) {
		return 1
	}
	if opts.repo != "" && !checkTools("test", toolsNamed("gh"), stderr) {
		return 1
	}
	if _, err := lookPath("go"); err != nil {
		return fail(errors.New("go is not installed or not on PATH; install it from https://go.dev/dl/"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var ws *workspace
	var err error
	if opts.repo != "" {
		ws, err = newCloneWorkspace(opts.repo)
	} else {
		var root string
		root, err = git.Root("")
		if err == nil {
			ws, err = newLocalWorkspace(root)
		}
	}
	if err != nil {
		return fail(err)
	}
	defer ws.cleanup()
	_, passed, _, err := testOnce(ctx, ws, opts.ref, stdout, stderr)
	if err != nil {
		return fail(err)
	}
	if !passed {
		return 1
	}
	return 0
}

// workspace is a folder that test checks commits out in. remote is the
// remote that it fetches.
type workspace struct {
	dir, remote string
	cleanup     func()
}

// newLocalWorkspace adds a detached worktree of the repository at root in a
// temporary folder, so the tests leave root's checkout as it is.
func newLocalWorkspace(root string) (*workspace, error) {
	dir, err := os.MkdirTemp("", "bot-sessions-test-")
	if err != nil {
		return nil, err
	}
	if err := git.Run(root, "worktree", "add", "--detach", dir); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return &workspace{
		dir:    dir,
		remote: upstreamRemote(root),
		cleanup: func() {
			git.Run(root, "worktree", "remove", "--force", dir)
			os.RemoveAll(dir)
			git.Run(root, "worktree", "prune")
		},
	}, nil
}

// newCloneWorkspace clones repo into a temporary folder.
func newCloneWorkspace(repo string) (*workspace, error) {
	dir, err := os.MkdirTemp("", "bot-sessions-test-")
	if err != nil {
		return nil, err
	}
	if err := cloneRepo(repo, dir); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return &workspace{dir: dir, remote: "origin", cleanup: func() { os.RemoveAll(dir) }}, nil
}

// checkout fetches the remote and checks out ref detached. ref is a branch
// on the remote, or else any commit that git can resolve.
func (ws *workspace) checkout(ref string) (string, error) {
	if err := git.Run(ws.dir, "fetch", "--quiet", ws.remote); err != nil {
		return "", err
	}
	sha, err := git.Output(ws.dir, "rev-parse", "--verify", "--quiet", "refs/remotes/"+ws.remote+"/"+ref+"^{commit}")
	if err != nil {
		sha, err = git.Output(ws.dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	}
	if err != nil {
		return "", fmt.Errorf("%s names neither a branch on %s nor a commit", ref, ws.remote)
	}
	if err := git.Run(ws.dir, "checkout", "--quiet", "--force", "--detach", sha); err != nil {
		return "", err
	}
	return sha, nil
}

// goTest builds the go test command. Tests replace it.
var goTest = func(ctx context.Context, dir string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "go", "test", "./...")
	cmd.Dir = dir
	return cmd
}

// testOnce checks out ref and runs its tests. The output goes to stdout and
// stderr, and a copy comes back in output. err is set when the tests could
// not run, and then passed is false.
func testOnce(ctx context.Context, ws *workspace, ref string, stdout, stderr io.Writer) (sha string, passed bool, output string, err error) {
	sha, err = ws.checkout(ref)
	if err != nil {
		return "", false, "", err
	}
	fmt.Fprintf(stdout, "testing %s (%s)\n", sha, ref)
	if _, err := os.Stat(filepath.Join(ws.dir, "go.mod")); err != nil {
		return sha, false, "", fmt.Errorf("%s has no go.mod at the repository root; Go is the only supported language", sha)
	}
	var buf bytes.Buffer
	cmd := goTest(ctx, ws.dir)
	cmd.Stdout = io.MultiWriter(stdout, &buf)
	cmd.Stderr = io.MultiWriter(stderr, &buf)
	err = cmd.Run()
	if ctx.Err() != nil {
		return sha, false, buf.String(), fmt.Errorf("the tests of %s were interrupted", sha)
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return sha, false, buf.String(), fmt.Errorf("go test: %v", err)
	}
	result := "passed"
	if err != nil {
		result = "failed"
	}
	fmt.Fprintf(stdout, "%s: %s\n", sha, result)
	return sha, err == nil, buf.String(), nil
}
