package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

func newSessionCmd(e *env) *cobra.Command {
	opts := opening{Session: &session.Session{}}
	const summary = "run Claude Code or Codex CLI in a session's tab and clean up when it exits"
	cmd := &cobra.Command{
		Use:    strings.TrimPrefix(sessionSynopsis, "bot-sessions "),
		Short:  summary,
		Long:   summary + "\n\nEach tab that bot-sessions opens runs this command.",
		Hidden: true,
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runSession(opts, args, stdout, stderr)
		}),
		Annotations: withoutApproval(nil),
	}
	flags := cmd.Flags()
	// The agent's own flags follow its name.
	flags.SetInterspersed(false)
	flags.IntVar(&opts.Issue, "issue", 0, "the session's issue")
	flags.StringVar(&opts.Mode, "mode", "", "the session's mode: plan, build, review or draft; without it, the session lacks an issue and a step")
	flags.StringVar(&opts.promptFile, "prompt-file", "", "the file that holds the first prompt, which draft mode needs")
	flags.BoolVar(&opts.replace, "replace", false, "end the session recorded in this worktree before the agent starts")
	flags.StringVar(&opts.fresh, "fresh", "", "with --replace, recreate the worktree at this commit and delete the issue's plan files")
	flags.StringVar(&opts.resume, "resume", "", "continue the agent's conversation with this ID instead of starting one")
	flags.StringVar(&opts.Model, "model", "", "the agent's model, which the session's record keeps")
	flags.StringVar(&opts.Effort, "effort", "", "the agent's effort, which the session's record keeps")
	return cmd
}

const sessionSynopsis = "bot-sessions session [--issue N --mode plan|build|review [--replace [--fresh COMMIT]] [--prompt-file PATH | --resume ID] | --mode draft --prompt-file PATH] -- claude|codex ARGS..."

// modeEnv holds the session's mode, which the approval hook reads.
const modeEnv = session.ModeEnv

// worktreeEnv holds the session's worktree. Every process that Claude Code
// starts inherits it, so end can tell the session's own processes from
// other programs, even after their parent has exited.
const worktreeEnv = runner.WorktreeEnv

// runSession is the program in each tab that bot-sessions opens. It
// records both PIDs, waits for the agent to exit and
// cleans up. It exits with status 0 so the terminal closes the tab.
func (e *env) runSession(opts opening, args []string, stdout, stderr io.Writer) int {
	st, known := session.Lookup(opts.Mode)
	valid := opts.Issue >= 1 && (opts.fresh == "" || opts.replace)
	switch {
	case opts.Mode == "":
		valid = opts.Issue == 0 && opts.promptFile == "" && !opts.replace && opts.fresh == ""
	// Only bot-sessions setup opens a setup session.
	case opts.Mode == session.SetupMode:
		valid = false
	case known && !st.HasIssue():
		valid = opts.Issue == 0 && opts.promptFile != "" && !opts.replace
	}
	// A resumed session continues an issue's conversation, which needs
	// neither a first prompt nor a new worktree.
	if opts.resume != "" && (!known || !st.HasIssue() || opts.promptFile != "" || opts.fresh != "") {
		valid = false
	}
	if !valid || len(args) == 0 {
		fmt.Fprintln(stderr, "usage: "+sessionSynopsis)
		return 2
	}
	if !known && opts.Mode != "" {
		fmt.Fprintf(stderr, "bot-sessions session: --mode is %q; use plan, build, review, draft or release\n", opts.Mode)
		return 2
	}
	// wrapSession moves the process to the main worktree, and the pause
	// after an error waits there too. The process returns to its folder
	// afterward, so a caller in the same process, such as a test, keeps its
	// folder.
	if prev, err := os.Getwd(); err == nil {
		defer func() { _ = os.Chdir(prev) }()
	}
	if err := e.wrapSession(&opts, args, stdout, stderr); err != nil {
		if _, serr := os.Stat(e.path(opts.promptFile)); opts.promptFile != "" && !opts.messageNamed && serr == nil {
			err = fmt.Errorf("%v; the first prompt stays in %s", err, opts.promptFile)
		}
		fmt.Fprintf(stderr, "bot-sessions session: %v\n", err)
		if !e.keepOnExit() {
			e.pause(stdout)
		}
	}
	return 0
}

// wrapSession runs opts's session. After a failed start, opts names the
// file that holds a draft's message.
func (e *env) wrapSession(opts *opening, argv []string, stdout, stderr io.Writer) (err error) {
	worktree := e.dir
	var message []byte
	moved := false
	// launch removes a failed draft's worktree and prompt file. The message
	// moves out first, so draft --file can start it again.
	keepMessage := func() {
		if opts.Mode != "draft" || message == nil {
			return
		}
		if kept, err := keepDraftMessage(message); err == nil {
			_ = os.Remove(e.path(opts.promptFile))
			opts.promptFile, message, moved = kept, nil, true
		}
	}
	// A wrapper that fails before the agent starts waits for Enter. Its
	// record shows the error, and its claim would otherwise block the next
	// command in the worktree until then.
	started := false
	defer func() {
		switch {
		case err == nil || started:
		// A session without a mode, or a setup session, leaves another
		// session's record alone, and removes its own record, which no
		// command but prune would.
		case opts.InPlace():
			_ = e.dropOwnRecord(worktree, os.Getpid())
		default:
			keepMessage()
			reason := err.Error()
			// launch prints the recorded error, and the tab may be hidden.
			if moved && !opts.messageNamed {
				reason += "; the first prompt stays in " + opts.promptFile
			}
			_ = e.failRecord(worktree, os.Getpid(), reason)
		}
	}()
	if opts.promptFile != "" {
		data, err := os.ReadFile(e.path(opts.promptFile))
		if err != nil {
			return err
		}
		message = data
		prompt := string(data)
		// A draft's prompt file holds the message alone, so draft --file
		// can start it again.
		if opts.Mode == "draft" {
			prompt = session.Draft{}.MessagePrompt(prompt)
		}
		argv = append(argv, prompt)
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
	a := e.agentFor(argv[0])
	opts.Agent = recordAgent(a.Name())
	// The caller checked the default agent before it opened the tab.
	if a.Name() != defaultAgent {
		if err := e.requireAgents(a.Name()); err != nil {
			return err
		}
	}
	if opts.replace {
		if err := e.takeOver(worktree); err != nil {
			return err
		}
	}
	if opts.fresh != "" {
		if err := e.startOver(root, opts.Issue, opts.Mode, opts.Agent, worktree, opts.fresh, stdout); err != nil {
			return err
		}
	}
	rec := session.Session{
		Agent:      opts.Agent,
		Model:      opts.Model,
		Effort:     opts.Effort,
		Issue:      opts.Issue,
		Mode:       opts.Mode,
		WrapperPID: os.Getpid(),
		Worktree:   worktree,
		Started:    e.now(),
	}
	if err := e.claim(rec); err != nil {
		return err
	}

	// Ctrl+C belongs to the agent. Notify, unlike Ignore, leaves the
	// child's handling as it is.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)

	self, err := e.selfPath()
	if err != nil {
		return err
	}
	rules, err := e.sessionRules(worktree)
	if err != nil {
		return fmt.Errorf("loading session rules: %w", err)
	}
	approvals, err := broker.NewBroker(a, opts.Mode, worktree, self, approvalCommands())
	if err != nil {
		return err
	}
	defer func() {
		if !started {
			_ = approvals.Close()
		}
	}()
	shim := e.ghShimEnv(self, stderr)
	start, err := a.Settings(agent.Launch{
		Worktree:     worktree,
		Root:         root,
		Self:         self,
		Endpoint:     approvals.Endpoint(),
		Token:        approvals.Token(),
		Mode:         opts.Mode,
		Argv:         argv,
		Resume:       opts.resume,
		Step:         opts.Step(),
		InPlace:      opts.InPlace(),
		Rules:        rules,
		RuleCalls:    rulesCalls(),
		RepoRules:    func() map[string]bool { return e.repoRules(worktree) },
		Identify:     managedCalls,
		DraftFolders: draftFolders(root, opts.Mode),
		Env:          shim,
	})
	if errors.Is(err, agent.ErrAccess) {
		keepMessage()
		// Only a draft's Retry command names its prompt file.
		opts.messageNamed = opts.Mode == "draft"
		return fmt.Errorf("%w\n  Retry:  %s", err, quoteWords(e.retryStart(root, *opts)))
	}
	if err != nil {
		return err
	}
	argv = start.Argv
	leave := func() {}
	if start.ServerPID != 0 {
		// The approval helper and the shell commands descend from the shared
		// server, and the broker tells the session's own apart by its token.
		if err := approvals.StartShared(start.ServerPID); err != nil {
			return err
		}
		if argv, start.Conversation, leave, err = start.Open(); err != nil {
			return fmt.Errorf("starting the %s thread: %w", a.Name(), err)
		}
	}
	cmd := e.sessionCommand(argv)
	cmd.Dir = worktree
	// A later value wins, so a mode or worktree inherited from an outer
	// session is replaced.
	cmd.Env = append(os.Environ(), modeEnv+"="+opts.Mode, worktreeEnv+"="+worktree, runner.AgentEnv+"="+approvals.Endpoint(), runner.ProgramEnv+"="+filepath.ToSlash(self))
	cmd.Env = append(cmd.Env, shim...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		leave()
		return err
	}
	rec.AgentPID = cmd.Process.Pid
	if start.ServerPID == 0 {
		if err := approvals.Start(rec.AgentPID); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return err
		}
	}
	// On Windows, the PID checks treat a process created after Started as a
	// reused PID, so Started follows the agent's creation.
	rec.Started = e.now()
	if err := e.register(rec); err != nil {
		killErr := cmd.Process.Kill()
		_ = cmd.Wait()
		leave()
		return errors.Join(err, killErr)
	}
	started = true
	if rec.HasIssue() && start.Conversation != "" {
		if err := e.recordConversation(rec, start.Conversation); err != nil {
			fmt.Fprintf(stderr, "bot-sessions session: warning: bot-sessions resume %d can't continue this session: %v\n", rec.Issue, err)
		}
	}
	if opts.promptFile != "" {
		os.Remove(e.path(opts.promptFile))
	}
	exited, watched := make(chan struct{}), make(chan struct{})
	go func() {
		e.watchHandOff(rec, exited, stderr)
		close(watched)
	}()
	// A broken broker drops the session's approvals, so the session ends.
	broken := make(chan struct{})
	go func() {
		select {
		case <-approvals.Broken():
			close(broken)
			_ = cmd.Process.Kill()
		case <-exited:
		}
	}()
	_ = cmd.Wait()
	leave()
	// A hand-off runs after the agent exits and must not inherit its approvals.
	_ = approvals.Close()
	close(exited)
	// A late Ctrl+C from endAgent would reach the next command.
	<-watched
	select {
	case <-broken:
		return broker.ErrBroken
	default:
	}
	// A session without a mode, or a setup session, runs in a folder that
	// bot-sessions didn't create, and has no next step.
	if opts.InPlace() {
		return e.dropRecord(worktree)
	}
	next, err := e.takeNext(worktree)
	if err != nil {
		return err
	}
	if next != nil {
		if err := runNext(self, root, next); err != nil {
			err = fmt.Errorf("%w\nretry with %s", err, quoteWords(append([]string{"bot-sessions", "-C", root}, next...)))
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
	pending := e.pendingNext(worktree)
	// Nobody may be at the tab to answer, and the claim would block every
	// other command while the question waits. end and prune ask instead.
	if _, err := e.closeSession(root, rec, false, false, func(string) bool { return false }, stdout); err != nil {
		return err
	}
	if err := e.removeEphemeral(root, stdout); err != nil {
		return err
	}
	if pending != nil {
		// The error keeps the tab open until Enter, so the reason stays
		// readable.
		return errors.New(missedHandOff(self, root, pending))
	}
	return nil
}

// keepDraftMessage writes a failed draft's message to a new file in the
// system's temporary folder, and returns the file's path.
func keepDraftMessage(message []byte) (string, error) {
	f, err := os.CreateTemp("", "bot-sessions-draft-*.md")
	if err != nil {
		return "", err
	}
	_, err = f.Write(message)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// retryStart is the command that starts opts's session again after a
// failed start, with root as the main worktree. A draft session reads its
// message from the file that keepDraftMessage wrote.
func (e *env) retryStart(root string, opts opening) []string {
	if opts.Mode == "draft" {
		return []string{"bot-sessions", "-C", root, "draft", "--file", e.path(opts.promptFile)}
	}
	return []string{"bot-sessions", "-C", root, "restart", strconv.Itoa(opts.Issue)}
}

// pendingNext returns the next command that worktree's session recorded and
// never ran, because no turn ended ready afterward. A session that another
// process is closing has none.
func (e *env) pendingNext(worktree string) []string {
	records, err := e.loadSessions()
	if err != nil {
		return nil
	}
	i := slices.IndexFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, worktree) })
	if i < 0 || records[i].Closing() {
		return nil
	}
	return records[i].Next()
}

// missedHandOff says why next did not run after Claude Code exited, and
// how to run it. The Stop hook marks a turn ready, and it fails when it
// finds neither self nor bot-sessions on PATH.
func missedHandOff(self, root string, next []string) string {
	reason := "no turn ended ready after it was recorded"
	if _, err := os.Stat(self); err != nil && liveProgram(self) == self {
		reason = fmt.Sprintf("the session's hooks found neither %s nor bot-sessions on PATH", self)
	}
	return fmt.Sprintf("%s did not run, because %s; run %s", quoteWords(append([]string{"bot-sessions"}, next...)), reason, quoteWords(append([]string{"bot-sessions", "-C", root}, next...)))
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
	handedOff := func(r session.Session) bool { return r.WrapperPID == 0 && r.HandedOff() }
	if err != nil || slices.ContainsFunc(records, func(r session.Session) bool { return !handedOff(r) }) {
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

// watchHandOff ends rec's agent once its record says the turn that
// recorded a next command has ended. It returns when exited closes.
func (e *env) watchHandOff(rec session.Session, exited <-chan struct{}, stderr io.Writer) {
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
		i := slices.IndexFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, rec.Worktree) })
		if i < 0 || !records[i].HandedOff() || len(records[i].Next()) == 0 || records[i].Closing() {
			continue
		}
		// The wrapper's own copy lacks the multiplexer session's name,
		// which the Ctrl+C on Windows needs.
		rec.Name = records[i].Name
		if err := e.endAgent(rec); err != nil {
			fmt.Fprintf(stderr, "bot-sessions session: %v; %s runs after the agent exits\n", err, quoteWords(append([]string{"bot-sessions"}, records[i].Next()...)))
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
	_, err := e.updateRecord(worktree, func(r *session.Session) {
		// updateRecord also matches a record of an enclosing folder.
		if !e.samePath(r.Worktree, worktree) || !r.HandedOff() || len(r.Next()) == 0 || r.Closing() {
			return
		}
		next = r.TakeNext()
	})
	return next, err
}

// takeStoppedNext clears next, the hand-off command recorded in worktree's
// session, when the record still holds it and the session has stopped. It
// marks the session as handed off, as takeNext does. taken is false when
// the record changed, or the session runs or is closing.
func (e *env) takeStoppedNext(worktree string, next []string) (taken bool, err error) {
	_, err = e.updateRecord(worktree, func(r *session.Session) {
		// updateRecord also matches a record of an enclosing folder.
		if !e.samePath(r.Worktree, worktree) || !slices.Equal(r.Next(), next) || r.Closing() || e.sessionRunning(*r) {
			return
		}
		r.TakeNext()
		taken = true
	})
	return taken, err
}

// runNext runs bot-sessions with args in the main worktree, in this tab.
// The command's own processes lack the session's variables, because the
// session has ended.
func runNext(self, root string, args []string) error {
	cmd := exec.Command(liveProgram(self), append([]string{"-C", root}, args...)...)
	cmd.Env = runner.OutsideSession()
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
func (e *env) failHandOff(rec session.Session, reason string) error {
	return e.updateSessions(func(records []session.Session) ([]session.Session, error) {
		i := slices.IndexFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, rec.Worktree) })
		if i < 0 {
			return append(records, session.Session{Agent: rec.Agent, Issue: rec.Issue, Mode: rec.Mode, Worktree: rec.Worktree, Started: e.now(), Error: reason}), nil
		}
		if r := &records[i]; r.WrapperPID == 0 && r.Error == "" && !r.Closing() {
			r.Error, r.AgentPID, r.Started = reason, 0, e.now()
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
	i := slices.IndexFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, worktree) })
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
func (e *env) startOver(root string, n int, mode, chosenAgent, worktree, base string, stdout io.Writer) error {
	for _, rel := range []string{planFile(n), draftFile(n), approvalFile(n), planFormFile(n)} {
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	// The tab lacks -C, and the maintainer may run the command elsewhere.
	again := "bot-sessions -C " + shellQuote(root) + " --mode plan " + strconv.Itoa(n)
	removeAgain := fmt.Sprintf("git -C %s worktree remove --force %s, then %s", shellQuote(root), shellQuote(worktree), again)
	// On Windows, git worktree remove deletes the files of a worktree that
	// another program works in, and then fails on the folder.
	if err := e.endIdleShells(session.Session{Worktree: worktree}, stdout); err != nil {
		return fmt.Errorf("%v; then run %s", err, removeAgain)
	}
	if others := e.otherProcesses(session.Session{Worktree: worktree}); len(others) > 0 {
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
	if err := e.addWorktree(root, opening{Session: &session.Session{Agent: chosenAgent, Issue: n, Mode: mode, Worktree: worktree}}, base); err != nil {
		return fmt.Errorf("%v; run %s", err, again)
	}
	return nil
}

// ghShimEnv returns the environment entries that put the gh shim first on
// a session's PATH, and name the real gh in gh.GHPathEnv. In the session, a
// plain gh write then fails and names bot-sessions gh. A failure warns, and
// the session starts without the shim.
func (e *env) ghShimEnv(self string, stderr io.Writer) []string {
	bin, err := e.ghShim(e, self)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions session: warning: the session starts without the gh shim, so plain gh writes run: %v\n", err)
		return nil
	}
	if bin == "" {
		return nil
	}
	// An outer session's PATH starts with its shim, and its gh.GHPathEnv
	// names the real gh.
	real := os.Getenv(gh.GHPathEnv)
	if real == "" {
		if real, err = e.lookPath("gh"); err != nil {
			// Without gh, a plain gh write fails anyway.
			return nil
		}
	}
	if sameFile(filepath.Dir(real), bin) {
		if real, err = gh.LookPathOutside(bin); err != nil {
			return nil
		}
	}
	return []string{gh.GHPathEnv + "=" + real, pathName(os.Environ(), runtime.GOOS) + "=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")}
}

// pathName returns the name that environ gives the PATH variable. Windows
// matches variable names in any case, and a shared Codex server that holds
// both Path and PATH can pass either one to a shell command.
func pathName(environ []string, goos string) string {
	if goos == "windows" {
		for _, entry := range environ {
			if name, _, _ := strings.Cut(entry, "="); strings.EqualFold(name, "PATH") {
				return name
			}
		}
	}
	return "PATH"
}

// defaultGhShim makes the gh shim in the bin folder of the folder that
// holds the session records.
func defaultGhShim(e *env, self string) (string, error) {
	dir, err := e.sessionsDir(e)
	if err != nil {
		return "", err
	}
	return ensureGhShim(filepath.Join(dir, "bin"), self)
}

// ensureGhShim makes gh in bin, or gh.exe on Windows, a hard link to self,
// or a copy when linking fails, and returns bin. It keeps a gh that is
// self, or that holds self's bytes.
func ensureGhShim(bin, self string) (string, error) {
	name := "gh"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(bin, name)
	selfInfo, err := os.Stat(self)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(path); err == nil {
		if os.SameFile(info, selfInfo) || sameBytes(path, self) {
			return bin, nil
		}
		// Windows refuses to delete a running program, but renames it.
		old := path + ".old-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		if err := os.Rename(path, old); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return "", err
	}
	// An old shim that still runs stays until a later start removes it.
	if olds, _ := filepath.Glob(path + ".old-*"); len(olds) > 0 {
		for _, old := range olds {
			_ = os.Remove(old)
		}
	}
	if err := os.Link(self, path); err == nil {
		return bin, nil
	}
	// Another session can link the shim first.
	if info, err := os.Stat(path); err == nil && (os.SameFile(info, selfInfo) || sameBytes(path, self)) {
		return bin, nil
	}
	data, err := os.ReadFile(self)
	if err != nil {
		return "", err
	}
	// A rename never truncates a running shim.
	tmp, err := os.CreateTemp(bin, name+".new-*")
	if err != nil {
		return "", err
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o755)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return bin, nil
}

// sameBytes reports whether the files a and b hold the same bytes.
func sameBytes(a, b string) bool {
	ad, aErr := os.ReadFile(a)
	bd, bErr := os.ReadFile(b)
	return aErr == nil && bErr == nil && bytes.Equal(ad, bd)
}

// sessionCommand builds the command that runs argv through its agent.
// Tests put a fake Claude Code in argv[0].
func (e *env) sessionCommand(argv []string) *exec.Cmd {
	return e.agentFor(argv[0]).Command(argv)
}

// liveProgram returns self when its file exists, and otherwise the
// bot-sessions on PATH, as claude.HookProgram does. Without either, it returns
// self, whose start then fails with the missing file.
func liveProgram(self string) string {
	if _, err := os.Stat(self); err == nil {
		return self
	}
	if p, err := exec.LookPath("bot-sessions"); err == nil {
		return p
	}
	return self
}

// claim puts rec in place of the worktree's record before Claude Code
// starts. It refuses when another wrapper that still runs holds the record,
// because the sessions file keeps one record per worktree, and a second
// session would run unrecorded. A session without a mode, and a setup
// session, also refuse the record of an issue's session that has ended,
// which end and prune still need.
func (e *env) claim(rec session.Session) error {
	return e.updateSessions(func(records []session.Session) ([]session.Session, error) {
		for i, r := range records {
			if !e.samePath(r.Worktree, rec.Worktree) {
				continue
			}
			if r.WrapperPID > 0 && r.WrapperPID != os.Getpid() && e.sessionRunning(r) {
				if r.Mode == "" {
					return nil, fmt.Errorf("a session already runs in %s (process %d)", r.Worktree, r.WrapperPID)
				}
				return nil, fmt.Errorf("%s already has a %s session in %s (process %d)", r.Label(), r.Mode, r.Worktree, r.WrapperPID)
			}
			if rec.InPlace() && !r.InPlace() {
				return nil, fmt.Errorf("%s holds the record of the %s session for %s", r.Worktree, r.Mode, r.Label())
			}
			// The wrapper's record lacks the auto list that the opening
			// command recorded.
			if rec.Auto == nil && rec.Mode == r.Mode && rec.Issue == r.Issue {
				rec.Auto = r.Auto
			}
			rec.Name = r.Name
			records[i] = rec
			return records, nil
		}
		return append(records, rec), nil
	})
}

// dropOwnRecord removes the record of the session without a mode, or the
// setup session, in worktree that the wrapper pid holds, and leaves every other record.
func (e *env) dropOwnRecord(worktree string, pid int) error {
	return e.updateSessions(func(records []session.Session) ([]session.Session, error) {
		return slices.DeleteFunc(records, func(r session.Session) bool {
			return e.samePath(r.Worktree, worktree) && r.InPlace() && r.WrapperPID == pid
		}), nil
	})
}

// keepOnExit keeps the wrapper's multiplexer session, with its output,
// after the wrapper exits, so bot-sessions attach shows why it failed. A
// session without a record ends with the wrapper: it would replace another
// session, whose record holds the error. It reports false when the wrapper
// runs outside a multiplexer session, and the wrapper then waits for Enter.
func (e *env) keepOnExit() bool {
	r := e.newRunner(e)
	infos, err := r.List("")
	if err != nil {
		return false
	}
	for _, info := range infos {
		if info.PanePID != os.Getpid() || info.Dead {
			continue
		}
		if info.Options[runner.RootOption] == "" {
			return true
		}
		return r.Set(info.Name, map[string]string{runner.RemainOnExit: "on"}) == nil
	}
	return false
}

// A delayed wrapper must leave a replacement's claim alone. A session
// without a mode, and a setup session, may run outside a multiplexer
// session, and then lack a record.
func (e *env) register(rec session.Session) error {
	return e.updateSessions(func(records []session.Session) ([]session.Session, error) {
		for i := range records {
			if e.samePath(records[i].Worktree, rec.Worktree) && records[i].WrapperPID == rec.WrapperPID {
				records[i].AgentPID = rec.AgentPID
				records[i].Started = rec.Started
				return records, nil
			}
		}
		if rec.InPlace() {
			return records, nil
		}
		return nil, fmt.Errorf("lost the session claim in %s", rec.Worktree)
	})
}

// pause keeps the tab open until Enter, so an error stays readable.
func (e *env) pause(stdout io.Writer) {
	fmt.Fprint(stdout, "Press Enter to close this tab.")
	_, _ = bufio.NewReader(e.stdin).ReadString('\n')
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
	i := slices.IndexFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, wt) })
	// The Stop hook reports the step's failures.
	if i < 0 || len(records[i].Next()) > 0 || !e.stepDone(records[i], io.Discard) {
		return false, nil
	}
	rec := records[i]
	next := e.withKeepAgent(rec.Step().NextCommand(e.runArgs))
	recorded := false
	if _, err := e.updateRecord(wt, func(r *session.Session) {
		// Another command may have recorded its own since the check.
		if !e.samePath(r.Worktree, wt) {
			return
		}
		recorded = r.RecordNext(next)
	}); err != nil || !recorded {
		return false, err
	}
	fmt.Fprintf(stdout, "the %s session for %s closes after this turn when it is ready, and then %s runs in its tab\n", rec.Mode, rec.Label(), quoteWords(append([]string{"bot-sessions"}, next...)))
	return true, nil
}
