package main

import (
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

	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/spf13/cobra"
)

const testSynopsis = "bot-sessions test [--repo OWNER/REPO] [--ref REF] [--watch [--interval DURATION] | --draft [--draft-agent NAME] [--draft-agent-args ARGS] [--draft-auto LIST]]"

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

With --draft, test opens one bot-sessions draft session and leaves the tests to it. The session runs the bot-sessions test command with the same --repo and --ref, and drafts an issue for each failure in its output. When the tests pass, the session files nothing. Without --repo, the draft session opens in the repository in the current folder. With --repo, the draft session opens in a new clone in a temporary folder, which is removed after the last session in it ends. --draft-agent chooses the draft session's agent, and --draft-agent-args passes flags to it. --draft-auto gives each issue that the draft session files a plans/N.auto with LIST, as bot-sessions draft --auto does. --draft can't be used with --watch.`,
		Annotations: withoutApproval(toolsAnnotation("git")),
		Args:        cobra.NoArgs,
	}
	cmd.RunE = runE(func(args []string, stdout, stderr io.Writer) int {
		for _, old := range []struct{ name, want string }{
			{"agent", "use --draft-agent to choose the draft session's agent"},
			{"agent-args", "use --draft-agent-args to pass flags to the draft session"},
		} {
			if cmd.Flags().Changed(old.name) {
				fmt.Fprintf(stderr, "bot-sessions test: %s\nusage: %s\n", old.want, testSynopsis)
				return 2
			}
		}
		if !opts.draft && (e.agent != "" || e.argsSet || e.autoSet) {
			fmt.Fprintf(stderr, "bot-sessions test: --draft-agent, --draft-agent-args and --draft-auto need --draft\nusage: %s\n", testSynopsis)
			return 2
		}
		if opts.draft && opts.watch {
			fmt.Fprintf(stderr, "bot-sessions test: --draft and --watch can't be used together\nusage: %s\n", testSynopsis)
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
	cmd.Flags().BoolVar(&opts.draft, "draft", false, "open a bot-sessions draft session that runs the tests and drafts an issue for each failure")
	addPrefixedAgentFlags(cmd, e, "draft-")
	addNamedAutoFlag(cmd, e, "draft-auto", "write plans/N.auto for each issue that the draft session files")
	// The old names refuse, so a command line that used them fails loudly.
	for _, name := range []string{"agent", "agent-args"} {
		cmd.Flags().String(name, "", "")
		_ = cmd.Flags().MarkHidden(name)
	}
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
		if err := e.requireAgents(e.selectedAgent(0)); err != nil {
			return fail(err)
		}
		return e.draftTests(opts, stdout, stderr)
	}
	if _, err := e.lookPath("go"); err != nil {
		return fail(errors.New("go is not installed or not on PATH; install it from https://go.dev/dl/"))
	}
	ctx, stop := e.testContext()
	defer stop()
	var ws *workspace
	var err error
	if opts.repo != "" {
		ws, err = e.newCloneWorkspace(opts.repo)
	} else {
		var root string
		root, err = e.git.Root(e.dir)
		if err == nil {
			ws, err = e.newLocalWorkspace(filepath.FromSlash(root))
		}
	}
	if err != nil {
		return fail(err)
	}
	defer ws.cleanup()
	if opts.watch {
		if err := e.watch(ctx, ws, opts.ref, opts.interval, stdout, stderr); err != nil {
			return fail(err)
		}
		return 0
	}
	_, passed, err := testOnce(ctx, ws, opts.ref, stdout, stderr)
	if err != nil {
		return fail(err)
	}
	if !passed {
		return 1
	}
	return 0
}

// draftTests opens a draft session that runs the tests itself. The test
// output stays off the session's command line, which Windows caps at
// 32,767 characters. Without --repo, the session opens in the repository
// in the current folder. With --repo, it opens in a new clone that the
// session wrapper removes after the last session in it ends.
func (e *env) draftTests(opts testOptions, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "bot-sessions test: %v\n", err)
		return 1
	}
	var dir string
	var err error
	if opts.repo != "" {
		dir, err = e.newDraftClone(opts.repo)
	} else {
		dir, err = e.git.Root(e.dir)
		dir = filepath.FromSlash(dir)
	}
	if err != nil {
		return fail(err)
	}
	if err := e.startDraft(e, dir, draftMessage(opts), stdout, stderr); err != nil {
		if opts.repo != "" {
			os.RemoveAll(dir)
		}
		return fail(err)
	}
	return 0
}

// draftMessage is the finding that the draft session gets.
func draftMessage(opts testOptions) string {
	command := "bot-sessions test"
	if opts.repo != "" {
		command += " --repo " + opts.repo
	}
	command += " --ref " + opts.ref
	return "Run `" + command + "`, and draft an issue for each failure in its output. When the tests pass, stop and file nothing.\n"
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
	args := e.withAgentArgs([]string{"draft", "--file", file.Name()})
	if e.autoSet {
		// The = form keeps an empty list as one argument.
		args = append(args, "--auto="+strings.Join(e.autoList, ","))
	}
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
	// A draft session runs bot-sessions test, and its tests would pass on
	// that session's worktree and mode.
	cmd.Env = runner.OutsideSession()
	return cmd
}

// testOnce checks out ref and runs its tests, as runTests does.
func testOnce(ctx context.Context, ws *workspace, ref string, stdout, stderr io.Writer) (sha string, passed bool, err error) {
	sha, err = ws.checkout(ref)
	if err != nil {
		return "", false, err
	}
	passed, err = runTests(ctx, ws, sha, ref, stdout, stderr)
	return sha, passed, err
}

// runTests runs the tests of the checked-out commit sha. The output goes to
// stdout and stderr. err is set when the tests could not run or were
// interrupted, and then passed is false.
func runTests(ctx context.Context, ws *workspace, sha, ref string, stdout, stderr io.Writer) (passed bool, err error) {
	fmt.Fprintf(stdout, "testing %s (%s)\n", sha, ref)
	if _, err := os.Stat(filepath.Join(ws.dir, "go.mod")); err != nil {
		return false, fmt.Errorf("%s has no go.mod at the repository root; Go is the only supported language", sha)
	}
	cmd := goTest(ctx, ws.dir)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err = cmd.Run()
	if ctx.Err() != nil {
		return false, errInterrupted{sha}
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return false, fmt.Errorf("go test: %v", err)
	}
	result := "passed"
	if err != nil {
		result = "failed"
	}
	fmt.Fprintf(stdout, "%s: %s\n", sha, result)
	return err == nil, nil
}

// errInterrupted is runTests' error when Ctrl+C or SIGTERM stops go test.
type errInterrupted struct{ sha string }

func (e errInterrupted) Error() string { return "the tests of " + e.sha + " were interrupted" }

// watch tests ref's newest commit every interval until ctx ends. A commit
// with a result is skipped, and an interrupted run records none. A failed fetch is
// printed, and the next poll tries again. watch returns nil when ctx ends.
// It returns an error when a commit's tests cannot run, or when ref names
// nothing before any commit has a result.
func (e *env) watch(ctx context.Context, ws *workspace, ref string, interval time.Duration, stdout, stderr io.Writer) error {
	tested := map[string]bool{}
	for {
		sha, err := ws.checkout(ref)
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.As(err, new(unknownRefError)) && len(tested) == 0:
			// A ref that never resolved is most likely misspelled.
			return err
		case err != nil:
			fmt.Fprintf(stderr, "bot-sessions test: %v\n", err)
		case !tested[sha]:
			_, err := runTests(ctx, ws, sha, ref, stdout, stderr)
			if errors.As(err, new(errInterrupted)) {
				return nil
			}
			if err != nil {
				return err
			}
			tested[sha] = true
		}
		select {
		case <-ctx.Done():
			return nil
		case <-e.after(interval):
		}
	}
}
