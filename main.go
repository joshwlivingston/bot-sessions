// Command bot-sessions sets up repositories for issue, plan and build sessions.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/codex"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/keys"
	"github.com/joshwlivingston/bot-sessions/internal/roborev"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/singledash"
	vers "github.com/joshwlivingston/bot-sessions/internal/version"
	"github.com/spf13/cobra"
)

// version is set at build time.
var version = "dev"

// versionFrom returns the version set at build time, or else the module
// version from the build info. A binary from go install lacks a build-time
// version, and its module version names the commit it came from.
func versionFrom(set string, info *debug.BuildInfo, ok bool) string {
	if set != "dev" {
		return set
	}
	if ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

// On Windows, Cobra lists every process before each command, to tell
// whether Explorer started the program. The list takes about 30 ms, and
// bot-sessions always runs from a terminal or an agent.
func init() {
	cobra.MousetrapHelpText = ""
}

func main() {
	e, err := newEnv()
	if err != nil {
		fmt.Fprintf(os.Stderr, "bot-sessions: %v\n", err)
		os.Exit(1)
	}
	exe, _ := os.Executable()
	args, err := mainArgs(os.Args, exe)
	if err != nil {
		fmt.Fprintf(os.Stderr, "bot-sessions gh: %v\n", err)
		os.Exit(1)
	}
	os.Exit(e.run(args, os.Stdout, os.Stderr))
}

// mainArgs returns the arguments that bot-sessions runs for the command
// line argv. Run as gh, the shim on a session's PATH, it runs bot-sessions gh
// with argv's arguments. exe is the running program's file. argv[0] can be
// a bare gh, which names no folder.
func mainArgs(argv []string, exe string) ([]string, error) {
	if strings.TrimSuffix(strings.ToLower(filepath.Base(argv[0])), ".exe") != "gh" {
		return argv[1:], nil
	}
	// bot-sessions gh runs the gh in gh.GHPathEnv, so the shim there, or
	// first on PATH, would run itself without end.
	if path := os.Getenv(gh.GHPathEnv); path == "" || sameFile(path, exe) {
		real, err := gh.LookPathOutside(filepath.Dir(exe))
		if err != nil {
			return nil, err
		}
		os.Setenv(gh.GHPathEnv, real)
	}
	return append([]string{"gh"}, argv[1:]...), nil
}

// sameFile reports whether a and b name the same file.
func sameFile(a, b string) bool {
	ai, aErr := os.Stat(a)
	bi, bErr := os.Stat(b)
	return aErr == nil && bErr == nil && os.SameFile(ai, bi)
}

// env is what one run reads from its process: the folder it runs in, its
// standard input and its arguments. Tests build their own env, so that tests
// in one process run in parallel without changing the process's folder.
type env struct {
	// localOnly makes each read use local files only, and start no other
	// program. bot-sessions status sets it.
	localOnly bool
	// stoppedNoticed is whether a read under localOnly has checked for
	// the background refresh.
	stoppedNoticed bool
	// localFiles holds git's files for e.dir's repository, which files read
	// under localOnly, or nil before the first read.
	localFiles  *git.Files
	approved    *approval.Action
	liveSession bool
	liveMode    string
	// liveWorktree is the worktree of the live session that bot-sessions
	// runs in, as its broker reports it.
	liveWorktree string
	// dir is the folder that the commands run in, after the -C options. It
	// is absolute.
	dir string
	// callerDir is the folder bot-sessions started in, before any -C option.
	callerDir string
	// callerDirs holds the -C values as typed, so that a printed command
	// runs from the same folder as the command that printed it.
	callerDirs []string
	// runArgs holds this run's arguments after the -C options, so that a
	// session's wrapper can run the command again after the session ends.
	runArgs []string
	agentOptions
	// A poll removes ready issues before running their shared handoff.
	dequeuedAgents map[int]string
	// A queued choice takes precedence over an older stopped handoff.
	handOffAgent string
	// A nested bot-sessions N sees hand-offs its parent will already have taken.
	resolvedHandOffs []string
	handOffArgsOnly  bool
	// batch is shared by every command that one bot-sessions N runs, and
	// is nil outside bot-sessions N.
	batch *launchBatch
	// reviewerArgs holds the words of this run's --reviewer-args, which the
	// roborev review that the run queues gets.
	reviewerArgs []string
	// reviewerSet is set when the run has --reviewer-agent or
	// --reviewer-args, which replace each branch reviewer's default.
	reviewerSet bool
	// stdin is the input that commands read, such as the answers to
	// cleanup's questions and the approval hook's input.
	stdin io.Reader
	// git runs git. A test sets its Command to stub git.
	git git.Git
	// gh runs gh. A test sets its Command or GraphQL to stub gh.
	gh gh.GH
	// claude runs Claude Code. A test sets its Command to stub Claude Code.
	claude claude.Claude
	// roborev runs roborev. A test sets its Command to stub roborev.
	roborev roborev.Roborev

	// The fields that follow reach the system and GitHub. Tests replace
	// them. A function that takes an env gets the env it runs in, because
	// run copies its env.

	// goos is the operating system.
	goos string
	// lookPath finds a program on PATH.
	lookPath func(file string) (string, error)
	// ghShim makes the gh shim that runs self as bot-sessions gh, and
	// returns its folder.
	ghShim func(e *env, self string) (string, error)
	// selfPath is the bot-sessions program that each tab runs.
	selfPath func() (string, error)
	// pathBinaries lists each executable named name on PATH.
	pathBinaries func(name string) []string
	// toolVersion runs the named tool's version command.
	toolVersion func(e *env, name string) (vers.Info, error)
	// ghAuth fails when gh is signed out.
	ghAuth func(e *env) error
	// codexHooks loads the hooks that a Codex session in the repository at
	// root needs, as codex.CheckHooks does.
	codexHooks func(e *env, root string) (problems, untrusted []string, err error)
	// codexSandbox runs the checks that a Codex session in the repository at
	// root runs before it writes its drafts, as codex.CheckSandbox does, and
	// returns the draft folders that it checked.
	codexSandbox func(e *env, root string) (folders []string, err error)
	// codexDaemon reports a Codex background server that runs another
	// bot-sessions program, as codexDaemonCheck does.
	codexDaemon func(e *env) (doctorCheck, bool)
	// newRunner opens, finds and ends sessions.
	newRunner func(e *env) runner.Runner
	// sharesConsole reports whether a process runs on this process's
	// console, where Ctrl+C would reach this process too.
	sharesConsole func(pid int) bool
	// killWait is how long ending a session waits for a process to end.
	killWait time.Duration
	// The shared Codex server can keep helpers in a Codex session's worktree, in any step, until unsubscribe finishes.
	closingCodex    bool
	codexUnloadWait time.Duration
	// fetchNumbers asks GitHub which numbers name pull requests, and
	// returns each one's closing issues.
	fetchNumbers func(e *env, root, remote string, numbers []int) (map[int][]int, error)
	// fetchChanged asks GitHub when each issue last changed.
	fetchChanged func(e *env, root, remote string, issues []int) (map[int]time.Time, error)
	// fetchChanges asks GitHub for the changes made to issue n at or after
	// since, oldest first.
	fetchChanges func(e *env, root, remote string, n int, since time.Time) ([]gh.Change, error)
	// fetchUnlabeled asks GitHub which of the issues are open and lack
	// gh.ReadyLabel, and returns them with the repository as gh's --repo
	// takes it: OWNER/NAME on github.com, and HOST/OWNER/NAME elsewhere.
	fetchUnlabeled func(e *env, root, remote string, issues []int) (unlabeled []int, repo string, err error)
	// askOptIn asks whether to opt the repository in for an agent.
	askOptIn func(e *env, root string, a agent.Agent, stdout io.Writer) error
	// runCommand runs one command that bot-sessions N prints. With ask
	// false, plan and build skip the opt-in question.
	runCommand func(e *env, s step, ask bool, stdout, stderr io.Writer) error
	// now is the clock.
	now func() time.Time
	// sleep waits for d and reports false if ctx ends first.
	sleep func(ctx context.Context, d time.Duration) bool
	// ghRepo is the host and the HOST/OWNER/NAME of a remote's repository.
	ghRepo func(e *env, root, remote string) (host, repo string, err error)
	// loadRepo reads the open issues and pull requests of a remote's
	// repository.
	loadRepo func(e *env, ctx context.Context, root, remote string) (gh.Repo, error)
	// fetchClosedIssues returns each of the numbers that names a closed
	// issue, with its title and labels, in the order of numbers.
	fetchClosedIssues func(e *env, root, remote string, numbers []int) ([]gh.Issue, error)
	// rangeIssues lists, sorted, the issues numbered from first to last.
	rangeIssues func(e *env, first, last int) ([]int, error)
	// rangePRs lists, sorted, the pull requests numbered from first to
	// last.
	rangePRs func(e *env, first, last int) ([]int, error)
	// stdinIsTerminal reports whether a person can answer a question on
	// stdin.
	stdinIsTerminal func() bool
	// pickInput turns on raw input and returns the input that the picker
	// reads, with a function that restores the console.
	pickInput func() (io.Reader, func(), error)
	// watchKeys turns on raw input and returns the keys that the status
	// watch reads, with a function that restores the console.
	watchKeys func() (<-chan keys.Key, func())
	// termWidth and termHeight are the size of w's terminal, or 0 when w
	// isn't a terminal.
	termWidth, termHeight func(w io.Writer) int
	// isTerminal reports whether w writes to a terminal.
	isTerminal func(w io.Writer) bool
	// spinEvery is how often the status watch's spinner turns.
	spinEvery time.Duration
	// listBranchPRs returns the open pull requests whose head is branch.
	listBranchPRs func(e *env, root, remote, branch string) ([]gh.BranchPR, error)
	// fetchIssueTexts reads each issue's title, body and comments.
	fetchIssueTexts func(e *env, root, remote string, issues []int) ([]gh.IssueThread, error)
	// enqueueRun queues prompt as a roborev task and returns the job's id.
	enqueueRun func(e *env, dir, prompt, label string) (int, error)
	// branchReviewPassed reports whether both branch reviews of pull
	// request pr's head are done and closed.
	branchReviewPassed func(e *env, root, remote string, pr int) bool
	// fetchMergeTargets asks GitHub for each issue's merge target.
	fetchMergeTargets func(e *env, root, remote string, numbers []int) (map[int]gh.MergeTarget, error)
	// mergePR squash-merges pull request pr if its head is still head.
	mergePR func(e *env, root, remote string, pr int, head string, stdout, stderr io.Writer) error
	// createPR opens a pull request from head, as OWNER:BRANCH, into base,
	// and returns its number.
	createPR func(e *env, root, remote, base, head, title, body string) (int, error)
	// editPR sets pull request pr's title and body.
	editPR func(e *env, root, remote string, pr int, title, body string) error
	// fetchPRHead asks GitHub for pull request pr's head.
	fetchPRHead func(e *env, root, remote string, pr int) (gh.Head, error)
	// pushRepository is the push remote and its repository as OWNER/NAME.
	pushRepository func(e *env, root string) (remote, repo string, err error)
	// findJob finds a roborev job by its id.
	findJob func(e *env, dir string, id int) (roborev.Job, error)
	// listReviews runs roborev list in dir, with args as extra flags.
	listReviews func(e *env, dir string, args ...string) ([]roborev.Job, error)
	// waitReviews returns when roborev's jobs finish or the timeout passes.
	waitReviews func(e *env, dir string, ids []int, timeout time.Duration)
	// fetchIssueStates asks GitHub for the issues' states.
	fetchIssueStates func(e *env, root, remote string, numbers []int) (map[int]string, error)
	// mergedPR reports whether a merged pull request has branch as its head.
	mergedPR func(e *env, dir, branch string) (bool, error)
	// fetchCommitRuns lists the workflow runs that a push of commit sha
	// started in a remote's repository.
	fetchCommitRuns func(e *env, root, remote, sha string) ([]gh.Run, error)
	// rerunRun reruns workflow run id in a remote's repository.
	rerunRun func(e *env, root, remote string, id int64) error
	// fetchRun reads workflow run id in a remote's repository.
	fetchRun func(e *env, root, remote string, id int64) (gh.Run, error)
	// fetchReleasePRs lists the pull requests in a remote's repository whose
	// head is branch in that repository, in any state.
	fetchReleasePRs func(e *env, root, remote, branch string) ([]gh.HeadPR, error)
	// closingIssues asks GitHub for a remote's repository's URL and the
	// issues that the pull requests prs close.
	closingIssues func(e *env, root, remote string, prs []int) (string, []gh.ClosedIssue, error)
	// renameThread sets the name of the Codex thread threadID, from a
	// session in dir.
	renameThread func(dir, threadID, name string) error
	// sessionsDir is the folder that holds the lock and the queue.
	sessionsDir func(e *env) (string, error)
	// sessionsRoot is the main worktree whose sessions the records are.
	sessionsRoot func(e *env) (string, error)
	// lockTimeout is how long a process waits for the records' lock.
	lockTimeout time.Duration
	// handOffPoll is how often the wrapper checks its record for a
	// hand-off.
	handOffPoll time.Duration
	// launchWait is how long launch waits for each new tab's wrapper to
	// claim its record. 0 skips the wait.
	launchWait time.Duration
	// waitInterval is how often wait reads the records.
	waitInterval time.Duration
	// runGh runs gh and returns its output, or an error that holds what gh
	// printed to stderr.
	runGh func(e *env, args ...string) ([]byte, error)
	// probe sends one request to GitHub on host, as the session's
	// credentials when session is set, and returns the answer's status and
	// message.
	probe func(e *env, session bool, host, method, path string) (int, string, error)
	// sshHostname is the host that ssh connects to for alias.
	sshHostname func(alias string) string
	// userRulesDir is the user level's rules folder.
	userRulesDir func() (string, error)
	// userAutoFile is the user level's auto file.
	userAutoFile func() (string, error)
	// userDefaultsFile is the account's defaults file.
	userDefaultsFile func() (string, error)
	// autoSet is whether the command has --auto, and autoList holds its
	// commands.
	autoSet  bool
	autoList []string
	// machineRulesDir is the machine level's rules folder.
	machineRulesDir func() string
	// testContext ends when the test command stops, on Ctrl+C or SIGTERM.
	testContext func() (context.Context, context.CancelFunc)
	// after waits between the test command's polls.
	after func(d time.Duration) <-chan time.Time
	// startDraft runs bot-sessions draft in dir with message.
	startDraft func(e *env, dir, message string, stdout, stderr io.Writer) error
	// startPoller starts the queue's poller in root as a background
	// process, and returns its process id and a time after it started.
	startPoller func(e *env, root string, restarted bool) (pid int, started time.Time, err error)
	// queueInterval is how long the poller waits between checks.
	queueInterval time.Duration
	// copyDir is the folder that holds the local copy of GitHub, its log
	// and its lock.
	copyDir func() (string, error)
	// localCopy opens the local copy for a remote's repository, as
	// localCopy does. The caller closes it.
	localCopy func(e *env, root, remote string) (*ghcopy.DB, ghcopy.Repo, error)
	// restarted says that the process runs the installed bot-sessions in
	// place of a background process that met a newer local copy.
	restarted bool
	// startRefresher starts the background refresh, and returns its process
	// id and a time after it started.
	startRefresher func(e *env, restarted bool) (pid int, started time.Time, err error)
	// killProcess ends a process.
	killProcess func(pid int) error
	// refreshInterval is how long the background refresh waits between
	// passes.
	refreshInterval time.Duration
	// checkCopy refreshes the local copy of a remote's repository in the
	// foreground, before a command decides from it.
	checkCopy func(e *env, root, remote string) error
	// fetchHeadPRs asks GitHub for the pull requests in a remote's
	// repository whose head is branch in a repository that headOwner owns.
	fetchHeadPRs func(e *env, root, remote, branch, headOwner string) ([]gh.HeadPR, error)
	// updateCopy reads the numbers that a write touched into the local
	// copy.
	updateCopy func(e *env, root string, targets []copyTarget) error
	// copyTick is how often status --watch reads the local copy's
	// generation, or 0 to redraw on the interval only.
	copyTick time.Duration
	// processAlive reports whether process pid, started at started, runs.
	processAlive func(pid int, started time.Time) bool
	// notices receives the lines that a read prints about the local copy.
	notices io.Writer
	// version is the version that the build set, or "dev".
	version string
}

// newEnv is the env of this process.
func newEnv() (*env, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	return newEnvIn(wd, os.Stdin), nil
}

// newEnvIn is an env that runs in dir and reads stdin, with every field
// that reaches the system set to its real function.
func newEnvIn(dir string, stdin io.Reader) *env {
	return &env{
		dir:                dir,
		callerDir:          dir,
		stdin:              stdin,
		goos:               runtime.GOOS,
		lookPath:           exec.LookPath,
		ghShim:             defaultGhShim,
		selfPath:           os.Executable,
		restarted:          os.Getenv(restartedEnv) == "1",
		pathBinaries:       binariesOnPath,
		toolVersion:        defaultToolVersion,
		ghAuth:             defaultGhAuth,
		codexHooks:         defaultCodexHooks,
		codexSandbox:       defaultCodexSandbox,
		codexDaemon:        codexDaemonCheck,
		newRunner:          defaultNewRunner,
		sharesConsole:      runner.SharesConsole,
		killWait:           runner.DefaultKillWait,
		codexUnloadWait:    time.Minute,
		fetchNumbers:       defaultFetchNumbers,
		fetchChanged:       defaultFetchChanged,
		fetchChanges:       defaultFetchChanges,
		fetchUnlabeled:     defaultFetchUnlabeled,
		askOptIn:           (*env).offerOptIn,
		runCommand:         (*env).runStepCommand,
		now:                time.Now,
		sleep:              sleepContext,
		ghRepo:             defaultGhRepo,
		loadRepo:           defaultLoadRepo,
		fetchClosedIssues:  defaultFetchClosedIssues,
		rangeIssues:        defaultRangeIssues,
		rangePRs:           defaultRangePRs,
		stdinIsTerminal:    stdinTerminal,
		pickInput:          terminalInput,
		watchKeys:          terminalKeys,
		termWidth:          terminalWidth,
		termHeight:         terminalHeight,
		isTerminal:         writesToTerminal,
		spinEvery:          spinEvery,
		listBranchPRs:      defaultListBranchPRs,
		fetchIssueTexts:    defaultFetchIssueTexts,
		enqueueRun:         defaultEnqueueRun,
		branchReviewPassed: defaultBranchReviewPassed,
		fetchMergeTargets:  defaultFetchMergeTargets,
		mergePR:            defaultMergePR,
		createPR:           defaultCreatePR,
		editPR:             defaultEditPR,
		fetchPRHead:        defaultFetchPRHead,
		pushRepository:     defaultPushRepository,
		findJob:            defaultFindJob,
		listReviews:        defaultListReviews,
		waitReviews:        defaultWaitReviews,
		fetchIssueStates:   defaultFetchIssueStates,
		mergedPR:           defaultMergedPR,
		fetchCommitRuns:    defaultFetchCommitRuns,
		rerunRun:           defaultRerunRun,
		fetchRun:           defaultFetchRun,
		fetchReleasePRs:    defaultFetchReleasePRs,
		closingIssues:      defaultClosingIssues,
		renameThread:       codex.Rename,
		sessionsDir:        defaultSessionsDir,
		sessionsRoot:       func(e *env) (string, error) { return e.mainWorktree(e.dir) },
		lockTimeout:        lockTimeout,
		handOffPoll:        handOffPoll,
		launchWait:         launchWait,
		waitInterval:       waitInterval,
		runGh:              defaultRunGh,
		probe:              defaultProbe,
		sshHostname:        defaultSSHHostname,
		userRulesDir:       defaultUserRulesDir,
		userAutoFile:       defaultUserAutoFile,
		userDefaultsFile:   defaultUserDefaultsFile,
		machineRulesDir:    defaultMachineRulesDir,
		testContext:        signalContext,
		after:              time.After,
		startDraft:         defaultStartDraft,
		startPoller:        defaultStartPoller,
		queueInterval:      queueInterval,
		copyDir:            ghcopy.Dir,
		localCopy:          localCopy,
		startRefresher:     defaultStartRefresher,
		killProcess:        defaultKillProcess,
		refreshInterval:    refreshInterval,
		processAlive:       runner.Alive,
		copyTick:           time.Second,
		updateCopy:         defaultUpdateCopy,
		fetchHeadPRs:       defaultFetchHeadPRs,
		checkCopy:          defaultCheckCopy,
		notices:            os.Stderr,
		version:            version,
	}
}

// path resolves p against e.dir, as the system resolves a path against the
// working directory.
func (e *env) path(p string) string {
	return resolvePath(e.dir, p)
}

// resolvePath resolves p against dir. On Windows, a path such as
// \projects\app starts at dir's drive, which filepath.IsAbs calls relative.
func resolvePath(dir, p string) string {
	switch {
	case filepath.IsAbs(p):
		return filepath.Clean(p)
	case filepath.VolumeName(p) != "":
		// A drive-relative path, such as C:app, starts at dir when dir is on
		// that drive. On another drive, it starts at the drive's own folder,
		// which only the system knows.
		if vol := filepath.VolumeName(p); strings.EqualFold(vol, filepath.VolumeName(dir)) {
			return filepath.Join(dir, p[len(vol):])
		}
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return filepath.Clean(p)
	case p != "" && os.IsPathSeparator(p[0]):
		return filepath.Join(filepath.VolumeName(dir)+string(filepath.Separator), p)
	}
	return filepath.Join(dir, p)
}

// newRootCmd builds the command tree. Each call builds a new tree, so the
// parsed flags of one run never reach the next.
func newRootCmd(e *env, stdout, stderr io.Writer) *cobra.Command {
	info, ok := debug.ReadBuildInfo()
	root := &cobra.Command{
		Use:           "bot-sessions",
		Short:         "set up repositories for issue, plan and build sessions",
		Version:       versionFrom(e.version, info, ok),
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetVersionTemplate("{{.Version}}\n")
	root.Flags().BoolP("version", "v", false, "print the version")
	// run handles -C before Cobra parses. The flag is declared so that each
	// command's help lists it, and so that -C after the command fails in
	// PersistentPreRunE.
	root.PersistentFlags().StringP("C", "C", "", "run as if bot-sessions started in `DIR`")
	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		if cmd.Flags().Changed("C") {
			return errors.New("-C comes before the command")
		}
		return e.checkApproval(cmd)
	}
	// pflag lacks flags with only a short name, and -C lacks a long form.
	// Cobra's template functions are global, so the width goes into the
	// template itself.
	// A tree built only to look up a command has an env without a terminal.
	width := "0"
	if e.termWidth != nil {
		width = fmt.Sprint(e.termWidth(stdout))
	}
	root.SetUsageTemplate(strings.NewReplacer(
		"FlagUsages |", "FlagUsages | shortOnlyC | wrapFlags "+width+" |",
		"{{rpad .Name .NamePadding }} {{.Short}}", "{{rpad .Name .NamePadding }} {{wrapCommand .Short .NamePadding "+width+"}}",
	).Replace(root.UsageTemplate()))
	// Cobra adds the help flag only to the command it runs, and the usage
	// for an unknown command would leave it out.
	root.InitDefaultHelpFlag()
	root.AddCommand(
		newApproveCmd(e),
		newAttachCmd(e),
		newBuildCmd(e),
		newDefaultsCmd(e),
		newDoctorCmd(e),
		newDraftCmd(e),
		newEndCmd(e),
		newGhCmd(e),
		newApprovalCmd(e),
		newInfoCmd(e),
		newIssueCmd(e),
		newMergeCmd(e),
		newOptInCmd(e),
		newPlanCmd(e),
		newProjectHookCmd(e),
		newPruneCmd(e),
		newQueueCmd(e),
		newReadyCmd(e),
		newRefreshCmd(e),
		newReleaseCmd(e),
		newRenderPlanCmd(e),
		newReplanCmd(e),
		newRestartCmd(e),
		newReviewCmd(e),
		newReviewBranchCmd(e),
		newReviewGateCmd(e),
		newRulesCmd(e),
		newSearchCmd(e),
		newSessionCmd(e),
		newSessionHookCmd(e),
		newSessionsCmd(e),
		newSetupCmd(e),
		newShowCmd(e),
		newStatusCmd(e),
		newSubmitCmd(e),
		newTestCmd(e),
		newWaitCmd(e),
	)
	addNextFlags(root, e)
	// Each Use line already names the command's flags.
	root.DisableFlagsInUseLine = true
	for _, c := range allCommands(root) {
		c.DisableFlagsInUseLine = true
	}
	return root
}

func init() {
	cobra.AddTemplateFunc("shortOnlyC", func(usages string) string {
		return strings.Replace(usages, "-C, --C DIR", "-C DIR     ", 1)
	})
	cobra.AddTemplateFunc("wrapCommand", wrapCommand)
	cobra.AddTemplateFunc("wrapFlags", wrapFlags)
}

// wrapCommand wraps a command's description for a terminal width columns
// wide, after the two-space indent and the name padded to padding columns.
func wrapCommand(short string, padding, width int) string {
	return wrapColumn(short, 2+padding+1, width)
}

// wrapFlags wraps each flag's description in pflag's usages for a terminal
// width columns wide. A description starts after the first run of two or
// more spaces that follows the flag's name.
func wrapFlags(width int, usages string) string {
	lines := strings.Split(usages, "\n")
	for i, line := range lines {
		name := len(line) - len(strings.TrimLeft(line, " "))
		gap := strings.Index(line[name:], "  ")
		if gap < 0 {
			continue
		}
		col := name + gap + len(line[name+gap:]) - len(strings.TrimLeft(line[name+gap:], " "))
		lines[i] = line[:col] + wrapColumn(line[col:], col, width)
	}
	return strings.Join(lines, "\n")
}

// wrapColumn wraps text at spaces into the column that starts at col, and
// indents each later line to col. A width of 0, from output that isn't a
// terminal, or a column narrower than minTitleWidth leaves text on one line.
func wrapColumn(text string, col, width int) string {
	// Some consoles add a blank line after a row that fills the last column.
	room := width - 1 - col
	if width == 0 || room < minTitleWidth {
		return text
	}
	// A word wider than the column, such as a URL, stays whole on its own
	// line, so that a terminal can still open it.
	return strings.Join(packWords(strings.Fields(text), room), "\n"+strings.Repeat(" ", col))
}

// selfCommand returns the bot-sessions command line that runs args with the
// same -C options as this run.
func (e *env) selfCommand(args ...string) string {
	words := []string{"bot-sessions"}
	for _, d := range e.callerDirs {
		words = append(words, "-C", shellQuote(d))
	}
	return strings.Join(append(words, args...), " ")
}

// selfCommandElsewhere returns the bot-sessions command line that runs args
// in this run's folder, for a hint that tells the caller to change folders
// first. A relative -C value would resolve against the new folder, so the
// line names the folder that the -C options led to.
func (e *env) selfCommandElsewhere(args ...string) string {
	if len(e.callerDirs) == 0 {
		return e.selfCommand(args...)
	}
	return strings.Join(append([]string{"bot-sessions", "-C", shellQuote(e.dir)}, args...), " ")
}

// shellQuote wraps s in double quotes when a shell would split it or read a
// character specially. Double quotes work the same in PowerShell, cmd and
// POSIX shells for a path with spaces. They leave $, backticks and % to the
// shell, which folder names rarely contain.
func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"$&|;<>()`*?[]{}#~!%^,=@") {
		return s
	}
	// A backslash before the closing quote would escape it, as in
	// "C:\My dir\". Doubling the trailing backslashes keeps the quote.
	trimmed := strings.TrimRight(s, `\`)
	return `"` + trimmed + strings.Repeat(`\\`, len(s)-len(trimmed)) + `"`
}

// quoteWords joins words into a command line, with each word quoted as
// shellQuote quotes it. A word with a double quote and without a single
// quote goes in single quotes instead, such as an --agent-args value that
// quotes a phrase. Single quotes keep a double quote as written in
// PowerShell and POSIX shells.
func quoteWords(words []string) string {
	quoted := make([]string, len(words))
	for i, w := range words {
		if strings.Contains(w, `"`) && !strings.Contains(w, "'") {
			quoted[i] = "'" + w + "'"
		} else {
			quoted[i] = shellQuote(w)
		}
	}
	return strings.Join(quoted, " ")
}

// cutDirs removes the -C DIR pairs that come before the command.
func cutDirs(args []string) (dirs, rest []string) {
	for len(args) > 1 && args[0] == "-C" {
		dirs = append(dirs, args[1])
		args = args[2:]
	}
	return dirs, args
}

// enterDir resolves each folder that dirs name in turn against the one
// before, starting at from, as git -C does. The last folder must be inside a
// Git repository. For status, git's files decide, because status starts no
// other program.
func (e *env) enterDir(from string, dirs []string, status bool) (string, error) {
	dir := from
	for _, d := range dirs {
		dir = resolvePath(dir, d)
		info, err := os.Stat(dir)
		if err != nil {
			var pathErr *fs.PathError
			if errors.As(err, &pathErr) {
				err = pathErr.Err
			}
			return "", fmt.Errorf("-C %s: %v", d, err)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("-C %s: the path is a file, not a folder", d)
		}
	}
	if status {
		f, err := git.OpenFiles(dir)
		if err != nil {
			return "", fmt.Errorf("-C %s: %v", dirs[len(dirs)-1], git.ErrNotRepository)
		}
		// Status reads the same files again for dir.
		e.localFiles = f
		return dir, nil
	}
	if err := e.git.CheckRepo(dir); err != nil {
		return "", fmt.Errorf("-C %s: %v", dirs[len(dirs)-1], err)
	}
	return dir, nil
}

// run runs one bot-sessions command line. It reads the -C options into a
// copy of e, so that e stays as it is.
func (e *env) run(args []string, stdout, stderr io.Writer) int {
	e2 := *e
	e = &e2
	e.callerDir = e.dir
	dirs, args := cutDirs(args)
	e.callerDirs = dirs
	e.runArgs = args
	if len(dirs) > 0 {
		dir, err := e.enterDir(e.dir, dirs, len(args) > 0 && args[0] == "status")
		if err != nil {
			fmt.Fprintf(stderr, "bot-sessions: %v\n", err)
			return 2
		}
		e.dir = dir
	}
	root := newRootCmd(e, stdout, stderr)
	// A root flag with one dash, as in bot-sessions -mode plan 1, would let
	// Cobra read plan as the command.
	if len(args) > 0 && strings.HasPrefix(args[0], "-") {
		if err := singledash.Check(root.Flags(), args[:1]); err != nil {
			fmt.Fprintf(stderr, "bot-sessions: %v\n%s", err, root.UsageString())
			return 2
		}
	}
	// Cobra finds a command after flags, as in bot-sessions --title T issue.
	// Approval reads the command from the first word, so the command must come
	// first. The root command's own flags, as in bot-sessions --mode build 42,
	// come first.
	if cmd, _, err := root.Find(args); (err != nil || cmd != root) && len(args) > 1 && strings.HasPrefix(args[0], "-") {
		fmt.Fprintf(stderr, "bot-sessions: %s comes before the command; name the command first\n%s", args[0], root.UsageString())
		return 2
	}
	// Cobra also finds a subcommand after flags, as in bot-sessions rules
	// --level repo export. Approval reads the subcommand from the word after its
	// parent.
	if cmd, _, err := root.Find(args); err == nil {
		var path []*cobra.Command
		for c := cmd; c.HasParent(); c = c.Parent() {
			path = append([]*cobra.Command{c}, path...)
		}
		for i := 1; i < len(path); i++ {
			if args[i] != path[i].Name() {
				parent := path[i-1]
				parent.InitDefaultHelpFlag()
				fmt.Fprintf(stderr, "%s: %s comes before the subcommand; name the subcommand first\n%s", parent.CommandPath(), args[i], parent.UsageString())
				return 2
			}
		}
	}
	// Windows PowerShell 5.1 shows a completion request's stderr on the
	// console, and Cobra writes a debug line there. Cobra writes flag parse
	// errors to os.Stderr directly, past SetErr.
	completing := len(args) > 0 && (args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd)
	if completing {
		root.SetErr(io.Discard)
		if null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0); err == nil {
			defer null.Close()
			saved := os.Stderr
			os.Stderr = null
			defer func() { os.Stderr = saved }()
		}
	}
	// pflag reads a long flag with one dash, such as -mode plan, as short
	// flags without an error when the first letter takes a value. A
	// completion request reports its flag errors as a completion directive.
	if cmd, rest, err := root.Find(args); err == nil && !completing && !cmd.DisableFlagParsing {
		cmd.InitDefaultHelpFlag()
		if err := singledash.Check(cmd.Flags(), rest); err != nil {
			fmt.Fprintf(stderr, "%s: %v\n%s", cmd.CommandPath(), err, cmd.UsageString())
			return 2
		}
	}
	// The root command's flags would fail first in a mistyped command with a
	// flag, as in bot-sessions stauts --watch, and hide the suggestion.
	if len(args) > 0 && !completing {
		root.InitDefaultHelpCmd()
		root.InitDefaultCompletionCmd(args...)
		if cmd, _, err := root.Find(args); err == nil && cmd == root {
			if word := singledash.FirstArg(root.Flags(), args); word != "" {
				if err := root.Args(root, []string{word}); err != nil {
					fmt.Fprintf(stderr, "bot-sessions: %v\n%s", err, root.UsageString())
					return 2
				}
			}
		}
	}
	// Cobra reads os.Args when the arguments are nil.
	root.SetArgs(append([]string{}, args...))
	cmd, err := root.ExecuteC()
	var exit exitCodeError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		return exit.code
	default:
		fmt.Fprintf(stderr, "%s: %v\n%s", cmd.CommandPath(), err, cmd.UsageString())
		return 2
	}
}

// exitCodeError carries a command's nonzero exit code. The command has
// already printed its own message.
type exitCodeError struct{ code int }

func (e exitCodeError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

// runE adapts a command's run function to Cobra. Help is handled by Cobra
// before it calls the function, because some commands read standard input
// or start other programs before they look at their arguments.
func runE(f func(args []string, stdout, stderr io.Writer) int) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if code := f(args, cmd.OutOrStdout(), cmd.ErrOrStderr()); code != 0 {
			return exitCodeError{code}
		}
		return nil
	}
}

// commandTools returns the programs that a command runs. preflight checks
// them.
func commandTools(cmd *cobra.Command) []string {
	if s := cmd.Annotations["tools"]; s != "" {
		return strings.Fields(s)
	}
	return nil
}

// findCommand returns the command at path, such as "rules export", or the
// root command for "".
func findCommand(path string) *cobra.Command {
	cmd, _, err := newRootCmd(&env{}, io.Discard, io.Discard).Find(strings.Fields(path))
	if err != nil || cmd.CommandPath() != commandLine(path) {
		panic("bot-sessions: no command named " + path)
	}
	return cmd
}

// commandLine is the command line of the command at path, such as
// "bot-sessions rules export", or "bot-sessions" for "".
func commandLine(path string) string {
	if path == "" {
		return "bot-sessions"
	}
	return "bot-sessions " + path
}

// allCommands returns every command under root, subcommands included.
func allCommands(root *cobra.Command) []*cobra.Command {
	var found []*cobra.Command
	for _, c := range root.Commands() {
		found = append(found, c)
		found = append(found, allCommands(c)...)
	}
	return found
}

// toolsAnnotation lists the programs that a command runs.
func toolsAnnotation(names ...string) map[string]string {
	return map[string]string{"tools": strings.Join(names, " ")}
}

// approvalAnnotation is the annotation that declares when the approval hook
// asks before a top-level command runs. A command without it asks.
const approvalAnnotation = "approval"

// withoutApproval declares, in annotations, that the command runs without a
// prompt.
func withoutApproval(annotations map[string]string) map[string]string {
	return withAnnotation(annotations, approvalAnnotation, "none")
}

// withHandOff declares, in annotations, that the hook asks before the
// command, and that a ready session hands its tab to the command.
func withHandOff(annotations map[string]string) map[string]string {
	return withAnnotation(annotations, approvalAnnotation, "handoff")
}

func withAnnotation(annotations map[string]string, key, value string) map[string]string {
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[key] = value
	return annotations
}

// approvalCommands returns each top-level command's approval declaration,
// with the root command under "".
func approvalCommands() approval.Commands {
	approvalOnce.Do(func() { approvalOnce.commands = declaredCommands(newRootCmd(&env{}, io.Discard, io.Discard)) })
	return approvalOnce.commands
}

// approvalOnce keeps one copy of the declarations per process. A variable
// that sync.OnceValue initializes would form an initialization cycle through
// newRootCmd.
var approvalOnce struct {
	sync.Once
	commands approval.Commands
}

// declaredCommands returns the approval declarations of root and each of
// its top-level commands.
func declaredCommands(root *cobra.Command) approval.Commands {
	// Cobra adds help and completion only when it runs a command.
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	commands := approval.Commands{"": approvalDeclaration(root)}
	for _, c := range root.Commands() {
		if c.Name() == "help" || c.Name() == "completion" {
			c.Annotations = withoutApproval(c.Annotations)
		}
		commands[c.Name()] = approvalDeclaration(c)
	}
	return commands
}

func approvalDeclaration(c *cobra.Command) approval.Command {
	switch c.Annotations[approvalAnnotation] {
	case "none":
		return approval.Command{NoApproval: true}
	case "handoff":
		return approval.Command{HandOff: true}
	}
	return approval.Command{}
}
