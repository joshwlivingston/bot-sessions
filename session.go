package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/guard"
	"github.com/spf13/cobra"
)

func newSessionCmd(e *env) *cobra.Command {
	var opts sessionOptions
	const summary = "run Claude Code in a session's tab and clean up when it exits"
	cmd := &cobra.Command{
		Use:    strings.TrimPrefix(sessionSynopsis, "bot-sessions "),
		Short:  summary,
		Long:   summary + "\n\nEach tab that bot-sessions opens runs this command.",
		Hidden: true,
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runSession(opts, args, stdout, stderr)
		}),
	}
	flags := cmd.Flags()
	// Claude Code's own flags follow its name.
	flags.SetInterspersed(false)
	flags.IntVar(&opts.issue, "issue", 0, "the session's issue")
	flags.StringVar(&opts.mode, "mode", "", "the session's mode: plan, build, review or draft")
	flags.StringVar(&opts.promptFile, "prompt-file", "", "the file that holds the first prompt, which draft mode needs")
	flags.BoolVar(&opts.replace, "replace", false, "end the session recorded in this worktree before Claude Code starts")
	flags.StringVar(&opts.fresh, "fresh", "", "with --replace, recreate the worktree at this commit and delete the issue's plan files")
	return cmd
}

const sessionSynopsis = "bot-sessions session (--issue N --mode plan|build|review [--replace [--fresh COMMIT]] [--prompt-file PATH] | --mode draft --prompt-file PATH) -- claude ARGS..."

type sessionOptions struct {
	issue int
	mode  string
	// promptFile holds the first prompt of a draft session, or of a
	// session that restart opened with a reason. The wrapper reads it,
	// instead of taking the prompt as an argument, so a message with
	// newlines skips the quoting that wt and tmux do.
	promptFile string
	// replace ends the session recorded in the worktree, as restart asks.
	// The wrapper runs in a new tab, outside the old session's processes,
	// so it keeps running after that session ends.
	replace bool
	// fresh is the commit that a replacing wrapper recreates the worktree
	// from.
	fresh string
}

// modeEnv holds the session's mode, which guard reads.
const modeEnv = guard.ModeEnv

// worktreeEnv holds the session's worktree. Every process that Claude Code
// starts inherits it, so end can tell the session's own processes from
// other programs, even after their parent has exited.
const worktreeEnv = "BOT_SESSIONS_WORKTREE"

// runSession is the program in each tab that bot-sessions opens. It
// records its own PID and Claude Code's, waits for Claude Code to exit and
// cleans up. It exits with status 0 so the terminal closes the tab.
func (e *env) runSession(opts sessionOptions, args []string, stdout, stderr io.Writer) int {
	valid := opts.issue >= 1 && (opts.fresh == "" || opts.replace)
	if opts.mode == "draft" {
		valid = opts.issue == 0 && opts.promptFile != "" && !opts.replace
	}
	if !valid || len(args) == 0 {
		fmt.Fprintln(stderr, "usage: "+sessionSynopsis)
		return 2
	}
	if !slices.Contains(sessionModes, opts.mode) {
		fmt.Fprintf(stderr, "bot-sessions session: --mode is %q; use plan, build, review or draft\n", opts.mode)
		return 2
	}
	// wrapSession moves the process to the main worktree, and the pause
	// after an error waits there too. The process returns to its folder
	// afterward, so a caller in the same process, such as a test, keeps its
	// folder.
	if prev, err := os.Getwd(); err == nil {
		defer os.Chdir(prev)
	}
	if err := e.wrapSession(opts, args, stdout, stderr); err != nil {
		if _, serr := os.Stat(e.path(opts.promptFile)); opts.promptFile != "" && serr == nil {
			err = fmt.Errorf("%v; the first prompt stays in %s", err, opts.promptFile)
		}
		fmt.Fprintf(stderr, "bot-sessions session: %v\n", err)
		e.pause(stdout)
	}
	return 0
}

func (e *env) wrapSession(opts sessionOptions, argv []string, stdout, stderr io.Writer) (err error) {
	worktree := e.dir
	// A wrapper that fails before Claude Code starts waits for Enter. Its
	// record shows the error, and its claim would otherwise block the next
	// command in the worktree until then.
	started := false
	defer func() {
		if err != nil && !started {
			e.failRecord(worktree, os.Getpid(), err.Error())
		}
	}()
	if opts.promptFile != "" {
		prompt, err := os.ReadFile(e.path(opts.promptFile))
		if err != nil {
			return err
		}
		argv = append(argv, string(prompt))
	}
	worktrees, err := e.git.WorktreePaths(e.dir)
	if err != nil {
		return err
	}
	root := filepath.FromSlash(worktrees[0])
	// Windows refuses to remove a folder that a process works in.
	if err := os.Chdir(root); err != nil {
		return err
	}
	e.dir = root
	if opts.replace {
		if err := e.takeOver(worktree); err != nil {
			return err
		}
	}
	if opts.fresh != "" {
		if err := e.startOver(root, opts.issue, opts.mode, worktree, opts.fresh, stdout); err != nil {
			return err
		}
	}
	rec := sessionRecord{
		Issue:      opts.issue,
		Mode:       opts.mode,
		WrapperPID: os.Getpid(),
		Worktree:   worktree,
		Started:    e.now(),
	}
	if err := e.claim(rec); err != nil {
		return err
	}

	// Ctrl+C belongs to Claude Code. Notify, unlike Ignore, leaves the
	// child's handling as it is.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)

	self, err := e.selfPath()
	if err != nil {
		return err
	}
	repoGuard, repoRules := e.repoHooks(worktree, self)
	argv = withSessionSettings(argv, self, opts.mode, repoGuard, repoRules)
	cmd := e.sessionCommand(argv)
	cmd.Dir = worktree
	// A later value wins, so a mode or worktree inherited from an outer
	// session is replaced.
	cmd.Env = append(os.Environ(), modeEnv+"="+opts.mode, worktreeEnv+"="+worktree)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	started = true
	// The file stays until Claude Code starts, so a failed start keeps the
	// message.
	if opts.promptFile != "" {
		os.Remove(e.path(opts.promptFile))
	}
	rec.ClaudePID = cmd.Process.Pid
	// On Windows, the PID checks treat a process created after Started as a
	// reused PID, so Started follows Claude Code's creation.
	rec.Started = e.now()
	if err := e.register(rec); err != nil {
		fmt.Fprintf(stderr, "bot-sessions session: %v\n", err)
	}
	exited, watched := make(chan struct{}), make(chan struct{})
	go func() {
		e.watchHandOff(rec, exited, stderr)
		close(watched)
	}()
	cmd.Wait()
	close(exited)
	// A late Ctrl+C from endClaude would reach the next command.
	<-watched
	next, err := e.takeNext(worktree)
	if err != nil {
		return err
	}
	if next != nil {
		if err := runNext(self, root, next); err != nil {
			// Only this tab shows the error otherwise, and nobody may be
			// at it. end opens no session, so its failure is no failed
			// start.
			if next[0] == "end" {
				return err
			}
			return errors.Join(err, e.failHandOff(rec, err.Error()))
		}
		return e.removeEphemeral(root, stdout)
	}
	// Nobody may be at the tab to answer, and the claim would block every
	// other command while the question waits. end and prune ask instead.
	if _, err := e.closeSession(root, rec, false, false, func(string) bool { return false }, stdout); err != nil {
		return err
	}
	return e.removeEphemeral(root, stdout)
}

// ephemeralMarker is a file in the records' folder. It marks a clone that
// bot-sessions test --draft made for a draft session.
const ephemeralMarker = "ephemeral"

// removeEphemeral removes the marked clone at root once every session
// recorded in it has ended by handing off. Any other record keeps the
// clone, such as a session that runs, or one that closeSession kept for
// its unsaved work. A clone without the marker stays.
func (e *env) removeEphemeral(root string, stdout io.Writer) error {
	// Another session's wrapper may have removed the clone already.
	if _, err := os.Stat(root); err != nil {
		return nil
	}
	dir, err := e.sessionsDir(e)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, ephemeralMarker)); err != nil {
		return nil
	}
	records, err := e.loadSessions()
	handedOff := func(r sessionRecord) bool { return r.WrapperPID == 0 && r.HandOff }
	if err != nil || slices.ContainsFunc(records, func(r sessionRecord) bool { return !handedOff(r) }) {
		return err
	}
	// Windows refuses to remove a folder that a process works in.
	if err := os.Chdir(filepath.Dir(root)); err != nil {
		return err
	}
	if err := os.RemoveAll(root); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "removed %s\n", root)
	return nil
}

// handOffPoll is how often the wrapper checks its record for a hand-off.
const handOffPoll = time.Second

// watchHandOff ends rec's Claude Code once its record says the turn that
// recorded a next command has ended. It returns when exited closes.
func (e *env) watchHandOff(rec sessionRecord, exited <-chan struct{}, stderr io.Writer) {
	tick := time.NewTicker(e.handOffPoll)
	defer tick.Stop()
	for {
		select {
		case <-exited:
			return
		case <-tick.C:
		}
		records, err := e.loadSessions()
		if err != nil {
			continue
		}
		i := slices.IndexFunc(records, func(r sessionRecord) bool { return e.samePath(r.Worktree, rec.Worktree) })
		if i < 0 || !records[i].HandOff || len(records[i].Next) == 0 || records[i].closing() {
			continue
		}
		if err := e.endClaude(rec); err != nil {
			fmt.Fprintf(stderr, "bot-sessions session: %v; %s runs after Claude Code exits\n", err, quoteWords(append([]string{"bot-sessions"}, records[i].Next...)))
		}
		return
	}
}

// takeNext returns the next command recorded in worktree's session when
// the turn that recorded it has ended, and nil otherwise. It marks the
// session as ended, so the next command closes nothing that still runs.
// A session that another process is closing keeps its command.
func (e *env) takeNext(worktree string) ([]string, error) {
	var next []string
	_, err := e.updateRecord(worktree, func(r *sessionRecord) {
		// updateRecord also matches a record of an enclosing folder.
		if !e.samePath(r.Worktree, worktree) || !r.HandOff || len(r.Next) == 0 || r.closing() {
			return
		}
		next = r.Next
		r.Next, r.WrapperPID, r.ClaudePID = nil, 0, 0
	})
	return next, err
}

// takeStoppedNext clears next, the hand-off command recorded in worktree's
// session, when the record still holds it and the session has stopped. It
// marks the session as handed off, as takeNext does. taken is false when
// the record changed, or the session runs or is closing.
func (e *env) takeStoppedNext(worktree string, next []string) (taken bool, err error) {
	_, err = e.updateRecord(worktree, func(r *sessionRecord) {
		// updateRecord also matches a record of an enclosing folder.
		if !e.samePath(r.Worktree, worktree) || !slices.Equal(r.Next, next) || r.closing() || e.sessionRunning(*r) {
			return
		}
		r.Next, r.HandOff, r.WrapperPID, r.ClaudePID = nil, true, 0, 0
		taken = true
	})
	return taken, err
}

// runNext runs bot-sessions with args in the main worktree, in this tab.
// The command's own processes lack the session's variables, because the
// session has ended.
func runNext(self, root string, args []string) error {
	cmd := exec.Command(self, append([]string{"-C", root}, args...)...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, worktreeEnv+"=") || strings.HasPrefix(kv, modeEnv+"=")
	})
	var errOut strings.Builder
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, io.MultiWriter(os.Stderr, &errOut)
	if err := cmd.Run(); err != nil {
		// The command's last line says why, where the exit status only
		// says that it failed. Earlier lines can be warnings.
		lines := strings.FieldsFunc(errOut.String(), func(r rune) bool { return r == '\r' || r == '\n' })
		if len(lines) > 0 {
			return errors.New(strings.TrimSpace(lines[len(lines)-1]))
		}
		return fmt.Errorf("bot-sessions %s: %v", strings.Join(args, " "), err)
	}
	return nil
}

// failHandOff records reason as the error of the session in rec's worktree
// after its hand-off command failed. A record that holds its own error or a
// running wrapper stays as it is. A worktree whose record the command
// removed gets a new failed record.
func (e *env) failHandOff(rec sessionRecord, reason string) error {
	return e.updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
		i := slices.IndexFunc(records, func(r sessionRecord) bool { return e.samePath(r.Worktree, rec.Worktree) })
		if i < 0 {
			return append(records, sessionRecord{Issue: rec.Issue, Mode: rec.Mode, Worktree: rec.Worktree, Started: e.now(), Error: reason}), nil
		}
		if r := &records[i]; r.WrapperPID == 0 && r.Error == "" && !r.closing() {
			r.Error, r.ClaudePID, r.Started = reason, 0, e.now()
		}
		return records, nil
	})
}

// takeOver ends the session recorded in worktree, or drops its record when
// it stopped. The worktree stays.
func (e *env) takeOver(worktree string) error {
	records, err := e.loadSessions()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(records, func(r sessionRecord) bool { return e.samePath(r.Worktree, worktree) })
	if i < 0 {
		return nil
	}
	if r := records[i]; r.WrapperPID > 0 && e.sessionRunning(r) {
		return e.handOver(r)
	}
	return e.dropRecord(worktree)
}

// startOver deletes issue n's plan files and recreates worktree, detached at
// base, with a record in mode. The worktree's branch stays in the
// repository. The old session's record is gone by then, so an error after
// the worktree goes names the command that starts the issue again.
func (e *env) startOver(root string, n int, mode, worktree, base string, stdout io.Writer) error {
	for _, rel := range []string{planFile(n), draftFile(n), approvalFile(n)} {
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	// The tab lacks -C, and the maintainer may run the command elsewhere.
	again := "bot-sessions -C " + shellQuote(root) + " continue --mode plan " + strconv.Itoa(n)
	removeAgain := fmt.Sprintf("git -C %s worktree remove --force %s, then %s", shellQuote(root), shellQuote(worktree), again)
	// On Windows, git worktree remove deletes the files of a worktree that
	// another program works in, and then fails on the folder.
	if err := e.endIdleShells(sessionRecord{Worktree: worktree}, stdout); err != nil {
		return fmt.Errorf("%v; then run %s", err, removeAgain)
	}
	if others := e.otherProcesses(sessionRecord{Worktree: worktree}); len(others) > 0 {
		then := removeAgain
		// bot-sessions end n removes the worktree after it stops the
		// session.
		if slices.Equal(sessionIssues(others), []int{n}) {
			then = again
		}
		return fmt.Errorf("%s stays, because other programs work in it: %s; %s, then run %s", worktree, describeProcesses(others), stopHint(root, others), then)
	}
	if out, err := e.git.Cmd(root, "worktree", "remove", "--force", worktree).CombinedOutput(); err != nil {
		// A failed remove may have deleted the .git file, which git
		// worktree remove then refuses to work without.
		return fmt.Errorf("git worktree remove %s: %v: %s; delete the folder, run git -C %s worktree prune, then run %s", worktree, err, strings.TrimSpace(string(out)), shellQuote(root), again)
	}
	if err := e.addWorktree(root, session{issue: n, mode: mode, dir: worktree}, base); err != nil {
		return fmt.Errorf("%v; run %s", err, again)
	}
	return nil
}

// sessionCommand builds the command that runs argv. Claude Code starts
// through internal/claude. Tests put a fake Claude Code in argv[0].
func (e *env) sessionCommand(argv []string) *exec.Cmd {
	if argv[0] == claude.Program {
		return e.claude.Cmd(context.Background(), argv[1:]...)
	}
	return exec.Command(argv[0], argv[1:]...)
}

// withSessionSettings adds the session's hooks to argv: guard, one
// SessionStart hook per rules call, in a build session the review-gate Stop
// hook, which a review session runs with --branch, and the session-hook
// Stop and UserPromptSubmit hooks. When the
// repository's settings already run guard or a rules call, the session
// leaves out its own, so each runs once. The wrapper adds the settings,
// instead of claudeArgs, so the JSON skips the quoting that wt and tmux do.
func withSessionSettings(argv []string, self, mode string, repoGuard bool, repoRules map[string]bool) []string {
	program := fmt.Sprintf("%q", filepath.ToSlash(self))
	var h claude.Hooks
	if !repoGuard {
		h.Shell = program + " guard"
	}
	for _, call := range rulesCalls() {
		if !repoRules[call] {
			h.Start = append(h.Start, program+" "+call)
		}
	}
	switch mode {
	case "build":
		h.Stop = append(h.Stop, program+" review-gate")
	case "review":
		h.Stop = append(h.Stop, program+" review-gate --branch")
	}
	h.Stop = append(h.Stop, program+" session-hook")
	h.Prompt = []string{program + " session-hook"}
	return claude.WithSettings(argv, h)
}

// claim puts rec in place of the worktree's record before Claude Code
// starts. It refuses when another wrapper that still runs holds the record,
// because the sessions file keeps one record per worktree, and a second
// session would run unrecorded.
func (e *env) claim(rec sessionRecord) error {
	return e.updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
		for i, r := range records {
			if !e.samePath(r.Worktree, rec.Worktree) {
				continue
			}
			if r.WrapperPID > 0 && r.WrapperPID != os.Getpid() && e.sessionRunning(r) {
				return nil, fmt.Errorf("%s already has a %s session in %s (process %d)", r.label(), r.Mode, r.Worktree, r.WrapperPID)
			}
			records[i] = rec
			return records, nil
		}
		return append(records, rec), nil
	})
}

// register fills in Claude Code's process on the record that claim wrote,
// or adds the record when it is missing.
func (e *env) register(rec sessionRecord) error {
	return e.updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
		for i := range records {
			if e.samePath(records[i].Worktree, rec.Worktree) {
				records[i] = rec
				return records, nil
			}
		}
		return append(records, rec), nil
	})
}

// pause keeps the tab open until Enter, so an error stays readable.
func (e *env) pause(stdout io.Writer) {
	fmt.Fprint(stdout, "Press Enter to close this tab.")
	bufio.NewReader(e.stdin).ReadString('\n')
}

// handOff records this run's command on the session that it runs in, for
// the session's wrapper to run in its tab after a turn that ends ready, and
// says so on stdout. It reports false, and records nothing, outside a
// session, when the session's step isn't done, or when the session already
// has a next command. The command then runs at once. Claude Code passes the
// session's worktree variable to every command it runs, whatever folder the
// command works in.
func (e *env) handOff(stdout io.Writer) (bool, error) {
	wt := os.Getenv(worktreeEnv)
	if wt == "" {
		return false, nil
	}
	records, err := e.loadSessions()
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(records, func(r sessionRecord) bool { return e.samePath(r.Worktree, wt) })
	// The Stop hook reports the step's failures.
	if i < 0 || len(records[i].Next) > 0 || !e.stepDone(records[i], io.Discard) {
		return false, nil
	}
	rec := records[i]
	next := slices.Clone(e.runArgs)
	// build approves the draft that the plan session shows now. build again
	// would approve a draft that the session writes after this point, where
	// continue builds only from a plan whose approval matches its draft.
	if len(next) > 0 && next[0] == "build" {
		next[0] = "continue"
	}
	recorded := false
	if _, err := e.updateRecord(wt, func(r *sessionRecord) {
		// Another command may have recorded its own since the check.
		if !e.samePath(r.Worktree, wt) || len(r.Next) > 0 {
			return
		}
		r.Next, r.HandOff = next, false
		recorded = true
	}); err != nil || !recorded {
		return false, err
	}
	fmt.Fprintf(stdout, "the %s session for %s closes after this turn when it is ready, and then %s runs in its tab\n", rec.Mode, rec.label(), quoteWords(append([]string{"bot-sessions"}, next...)))
	return true, nil
}
