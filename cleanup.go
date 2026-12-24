package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/codex"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// newConfirm asks questions on w and reads answers from r. Only y or yes
// counts as yes. readLine leaves the input after each answer unread, so the
// next question, from this confirm or another one, gets it.
func newConfirm(r io.Reader, w io.Writer) func(string) bool {
	return func(question string) bool {
		fmt.Fprintf(w, "%s [y/N] ", question)
		line, _ := readLine(r)
		answer := strings.ToLower(strings.TrimSpace(line))
		return answer == "y" || answer == "yes"
	}
}

// closeSession ends a recorded session and removes its worktree. With kill,
// it first ends the session's wrapper and Claude Code, which closes the tab.
// With issue as well, it also ends every other session for the record's
// issue in the worktree, as bot-sessions end does.
// It asks before removing a worktree that holds uncommitted or unpushed
// work. It returns false when the worktree stays. It leaves alone a session
// that another running process is closing.
func (e *env) closeSession(root string, rec session.Session, kill, issue bool, confirm func(string) bool, stdout io.Writer) (bool, error) {
	issue = kill && issue
	found, claimed := false, false
	err := e.updateSessions(func(records []session.Session) ([]session.Session, error) {
		for i := range records {
			r := &records[i]
			if !e.samePath(r.Worktree, rec.Worktree) {
				continue
			}
			found = true
			if !r.Closing() {
				r.ClosingPID, r.ClosingStarted = os.Getpid(), e.now()
				rec = *r
				claimed = true
			}
		}
		return records, nil
	})
	switch {
	case err != nil:
		return false, err
	case !found:
		// Cleanup touches only recorded sessions. A missing folder means
		// another process finished closing the session.
		if _, err := os.Stat(rec.Worktree); !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(stdout, "%s has no session record; to remove it, run: git worktree remove \"%s\"\n", rec.Worktree, rec.Worktree)
		}
		return false, nil
	case !claimed:
		fmt.Fprintf(stdout, "left %s to the process that is closing it\n", rec.Worktree)
		return false, nil
	}
	if e.goos == "windows" && rec.Agent == codex.Program {
		closing := *e
		closing.closingCodex = true
		e = &closing
	}
	_, statErr := os.Stat(rec.Worktree)
	exists := statErr == nil
	if exists {
		registered, err := e.worktreeRegistered(root, rec.Worktree)
		if err != nil {
			_ = e.release(rec.Worktree)
			return false, err
		}
		if !registered {
			return e.removeLeftover(root, rec, kill, issue, stdout)
		}
	}
	// A review's processes work in the worktree until it finishes. Without
	// another process in the worktree, the unsaved-work question comes
	// before any wait. Idle shells end before the removal.
	if exists && len(e.blocking(rec, issue)) > 0 {
		if err := e.awaitReviews(root, rec.Worktree, stdout); err != nil {
			_ = e.release(rec.Worktree)
			return false, err
		}
		// A program found now leaves the session running.
		if err := e.checkUnused(root, rec, e.blocking(rec, issue)); err != nil {
			return false, err
		}
	}
	approved := false
	// proceed asks about unsaved work once, and reports whether to go on.
	proceed := func() (bool, error) {
		work, err := e.unsavedWork(rec.Worktree)
		if err != nil || work == "" || approved {
			return err == nil, err
		}
		if !confirm(fmt.Sprintf("%s has %s. Remove it anyway?", rec.Worktree, work)) {
			fmt.Fprintf(stdout, "kept %s, which has %s\n", rec.Worktree, work)
			return false, e.release(rec.Worktree)
		}
		approved = true
		return true, nil
	}
	if kill && rec.WrapperPID > 0 || issue && len(e.issueSessions(rec)) > 0 {
		// Asking first leaves the session running when the answer is no.
		if exists {
			if ok, err := proceed(); !ok {
				return false, err
			}
		}
		if rec.WrapperPID > 0 {
			if err := e.endSession(rec); err != nil {
				if e.closingCodex {
					_ = e.release(rec.Worktree)
				}
				return false, err
			}
		}
		if issue {
			if err := e.endIssueSessions(rec); err != nil {
				_ = e.release(rec.Worktree)
				return false, err
			}
		}
	}
	if exists {
		// Claude Code may have changed files until it ended.
		if ok, err := proceed(); !ok {
			return false, err
		}
		if err := e.awaitReviews(root, rec.Worktree, stdout); err != nil {
			_ = e.release(rec.Worktree)
			return false, err
		}
		if err := e.endLeftovers(rec, stdout); err != nil {
			_ = e.release(rec.Worktree)
			return false, err
		}
		if err := e.endIdleShells(rec, stdout); err != nil {
			_ = e.release(rec.Worktree)
			return false, err
		}
		// A program may have started during the question or the wait.
		if err := e.checkUnused(root, rec, e.remainingProcesses(rec)); err != nil {
			return false, err
		}
		if err := e.endDeadMultiplexer(rec); err != nil {
			_ = e.release(rec.Worktree)
			return false, err
		}
		e.keepWorktreeState(rec.Worktree, stdout)
		args := []string{"worktree", "remove"}
		if approved {
			args = append(args, "--force")
		}
		if out, err := e.git.Cmd(root, append(args, rec.Worktree)...).CombinedOutput(); err != nil {
			_ = e.release(rec.Worktree)
			return false, fmt.Errorf("git worktree remove %s: %v: %s", rec.Worktree, err, strings.TrimSpace(string(out)))
		}
		fmt.Fprintf(stdout, "removed %s\n", rec.Worktree)
	}
	return true, e.dropRecord(rec.Worktree)
}

// removingSuffix marks a worktree that removeEnded has moved aside for its
// removal. endedWorktrees skips it.
const removingSuffix = ".removing"

// removeEnded removes the worktree of an ended session, which lacks a
// record. As closeSession does, it waits for the worktree's reviews, asks
// before removing uncommitted or unpushed work, and refuses while other
// programs work in the worktree. Under the lock, it keeps a worktree that
// has gained a record, such as a new session's, and otherwise moves the
// worktree aside, so no new session opens there during the removal.
func (e *env) removeEnded(root, worktree string, confirm func(string) bool, stdout io.Writer) error {
	if err := e.awaitReviews(root, worktree, stdout); err != nil {
		return err
	}
	work, err := e.unsavedWork(worktree)
	if err != nil {
		return err
	}
	args := []string{"worktree", "remove"}
	if work != "" {
		if !confirm(fmt.Sprintf("%s has %s. Remove it anyway?", worktree, work)) {
			fmt.Fprintf(stdout, "kept %s, which has %s\n", worktree, work)
			return nil
		}
		args = append(args, "--force")
	}
	e.keepWorktreeState(worktree, stdout)
	used := false
	moved := worktree + removingSuffix
	err = e.updateSessions(func(records []session.Session) ([]session.Session, error) {
		if slices.ContainsFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, worktree) }) {
			used = true
			return records, nil
		}
		if others := e.remainingProcesses(session.Session{Worktree: worktree}); len(others) > 0 {
			return nil, fmt.Errorf("%s stays, because other programs work in it: %s; %s, then run the command again", worktree, describeProcesses(others), stopHint(root, others))
		}
		// The move is a rename, so it holds the lock briefly, and no new
		// session can open in the path once the lock is released.
		if out, err := e.git.Cmd(root, "worktree", "move", worktree, moved).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("git worktree move %s: %v: %s", worktree, err, strings.TrimSpace(string(out)))
		}
		return records, nil
	})
	switch {
	case err != nil:
		return err
	case used:
		fmt.Fprintf(stdout, "kept %s, which a new session now uses\n", worktree)
		return nil
	}
	// git can take seconds to remove a large worktree, so it runs after the
	// lock's release.
	if out, err := e.git.Cmd(root, append(args, moved)...).CombinedOutput(); err != nil {
		err = fmt.Errorf("git worktree remove %s: %v: %s", moved, err, strings.TrimSpace(string(out)))
		// Back at its own path, the worktree is one that end and prune
		// find again.
		if out, merr := e.git.Cmd(root, "worktree", "move", moved, worktree).CombinedOutput(); merr != nil {
			// A removal that stopped partway can take the .git file, which
			// every git worktree command needs.
			return fmt.Errorf("%w; it stays at %s, which git worktree move fails to put back (%v: %s); delete that folder, then run: git -C %s worktree prune", err, moved, merr, strings.TrimSpace(string(out)), shellQuote(root))
		}
		return err
	}
	fmt.Fprintf(stdout, "removed %s\n", worktree)
	return nil
}

// handOver ends a running session and keeps its worktree, so another
// session can open there. The claim makes the session's wrapper leave the
// worktree alone when Claude Code exits.
func (e *env) handOver(rec session.Session) error {
	claimed := false
	err := e.updateSessions(func(records []session.Session) ([]session.Session, error) {
		for i := range records {
			r := &records[i]
			if e.samePath(r.Worktree, rec.Worktree) && !r.Closing() {
				r.ClosingPID, r.ClosingStarted = os.Getpid(), e.now()
				rec = *r
				claimed = true
			}
		}
		return records, nil
	})
	if err != nil {
		return err
	}
	if !claimed {
		return fmt.Errorf("another process is closing the session in %s", rec.Worktree)
	}
	if err := e.endSession(rec); err != nil {
		_ = e.release(rec.Worktree)
		return err
	}
	if !waitEnded(e.newRunner(e), rec.WrapperPID, rec.Started, reviewWait) {
		_ = e.release(rec.Worktree)
		return fmt.Errorf("the session's wrapper, process %d, still runs %s after it was told to end", rec.WrapperPID, reviewWait)
	}
	return e.dropRecord(rec.Worktree)
}

// waitEnded waits up to wait for r to report that pid has stopped running,
// and reports whether it stopped.
func waitEnded(r runner.Runner, pid int, started time.Time, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for r.Running(pid, started) {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
	return true
}

// removeLeftover finishes closing a session whose worktree git has already
// unregistered. Git deletes the worktree's files before it deletes the
// folder, so only an emptied folder stays when a process holds it open.
// Git status in that folder reports the main checkout, so nothing is asked.
// It ends other sessions for the record's issue only with issue, which
// closeSession sets only with kill.
func (e *env) removeLeftover(root string, rec session.Session, kill, issue bool, stdout io.Writer) (bool, error) {
	// Git deletes a worktree's .git file before its folder. A folder that
	// still has one may be a live worktree that git lists by another path
	// form, such as a short name or a resolved link.
	if _, err := os.Lstat(filepath.Join(rec.Worktree, ".git")); !errors.Is(err, fs.ErrNotExist) {
		_ = e.release(rec.Worktree)
		if err != nil {
			return false, fmt.Errorf("check %s for a .git entry: %v", rec.Worktree, err)
		}
		return false, fmt.Errorf("%s has a .git entry, but git doesn't list it as a worktree; check it, then remove it by hand", rec.Worktree)
	}
	if err := e.checkUnused(root, rec, e.blocking(rec, issue)); err != nil {
		return false, err
	}
	if kill && rec.WrapperPID > 0 {
		if err := e.endSession(rec); err != nil {
			_ = e.release(rec.Worktree)
			return false, err
		}
	}
	if issue {
		if err := e.endIssueSessions(rec); err != nil {
			_ = e.release(rec.Worktree)
			return false, err
		}
	}
	if err := e.endLeftovers(rec, stdout); err != nil {
		_ = e.release(rec.Worktree)
		return false, err
	}
	if err := e.endIdleShells(rec, stdout); err != nil {
		_ = e.release(rec.Worktree)
		return false, err
	}
	if err := e.checkUnused(root, rec, e.remainingProcesses(rec)); err != nil {
		return false, err
	}
	if err := e.endDeadMultiplexer(rec); err != nil {
		_ = e.release(rec.Worktree)
		return false, err
	}
	if err := os.RemoveAll(rec.Worktree); err != nil {
		_ = e.release(rec.Worktree)
		return false, fmt.Errorf("remove the leftover folder %s: %v; close the programs whose working directory is in it, then run the command again", rec.Worktree, err)
	}
	fmt.Fprintf(stdout, "removed %s\n", rec.Worktree)
	return true, e.dropRecord(rec.Worktree)
}

// process is a running program that another command may need to name.
// host is the program that started it, and stays empty when that program
// has ended. A zero started means the start time is unknown. An idle
// process is a shell that waits for a command. session is set when the
// process is a bot-sessions session's wrapper or Claude Code.
type process struct {
	pid         int
	name        string
	host        string
	started     time.Time
	idle        bool
	codexHelper bool
	// session is read from its wrapper's command line, and its WrapperPID
	// is the wrapper's PID. It stays nil when the process belongs to no
	// session.
	session *session.Session
}

// sessionIssue is the issue of the session that p belongs to, or 0 when p
// belongs to no session or to one without an issue.
func (p process) sessionIssue() int {
	if p.session == nil || !p.session.HasIssue() {
		return 0
	}
	return p.session.Issue
}

// blocking lists the processes that keep rec's worktree from being removed.
// Closing the session ends the idle shells, so they leave them out. With
// issue, closing the session also ends the other sessions for its issue.
func (e *env) blocking(rec session.Session, issue bool) []process {
	return slices.DeleteFunc(e.otherProcesses(rec), func(p process) bool {
		return p.idle || issue && sameIssue(rec, p) || e.closingCodex && p.codexHelper
	})
}

func (e *env) remainingProcesses(rec session.Session) []process {
	others := e.otherProcesses(rec)
	if !e.closingCodex || !slices.ContainsFunc(others, func(p process) bool { return p.codexHelper }) {
		return others
	}
	// Codex kept both helpers for a minute after acknowledging unsubscribe.
	deadline := time.Now().Add(e.codexUnloadWait + e.killWait)
	for _, p := range others {
		if p.codexHelper {
			waitEnded(e.newRunner(e), p.pid, p.started, time.Until(deadline))
		}
	}
	return e.otherProcesses(rec)
}

// sameIssue reports whether p belongs to a session for rec's issue other
// than rec's own. The error that such a session causes names bot-sessions
// end with rec's issue, so end stops it with rec's session.
func sameIssue(rec session.Session, p process) bool {
	return rec.Issue > 0 && p.sessionIssue() == rec.Issue
}

// issueSessions lists the processes in rec's worktree that belong to
// another session for rec's issue.
func (e *env) issueSessions(rec session.Session) []process {
	return slices.DeleteFunc(e.otherProcesses(rec), func(p process) bool { return !sameIssue(rec, p) })
}

// endIssueSessions ends each other session for rec's issue that works in
// rec's worktree, as endSession ends a recorded one.
func (e *env) endIssueSessions(rec session.Session) error {
	ended := map[int]bool{}
	var errs []error
	for _, p := range e.issueSessions(rec) {
		if ended[p.session.WrapperPID] {
			continue
		}
		ended[p.session.WrapperPID] = true
		s := session.Session{Agent: p.session.Agent, WrapperPID: p.session.WrapperPID, Started: e.now()}
		if p.pid != p.session.WrapperPID {
			s.AgentPID = p.pid
		}
		errs = append(errs, e.endSession(s))
	}
	return errors.Join(errs...)
}

// startedLayout writes a start time as the Windows task bar's clock does.
const startedLayout = "1/2/2006 3:04 PM"

// describeProcesses names each process with its ID, the program that hosts
// it and its local start time, such as cmd.exe (process 14716) in
// WindowsTerminal.exe, started 12/13/2026 4:59 PM. A session's process is
// named with its session instead, such as claude.exe (process 25876), the
// plan session for #422.
func describeProcesses(others []process) string {
	names := make([]string, len(others))
	for i, p := range others {
		names[i] = fmt.Sprintf("%s (process %d)", p.name, p.pid)
		if p.session != nil {
			names[i] += ", " + p.session.Describe()
			continue
		}
		if p.host != "" {
			names[i] += " in " + p.host
		}
		if !p.started.IsZero() {
			names[i] += ", started " + p.started.Local().Format(startedLayout)
		}
	}
	return strings.Join(names, ", ")
}

// checkUnused releases the claim on rec and returns an error that names
// others, the programs that work in its worktree, when there are any. On
// Windows, git worktree remove deletes the files of a worktree that another
// program works in, and then fails to delete the folder.
func (e *env) checkUnused(root string, rec session.Session, others []process) error {
	if len(others) == 0 {
		return nil
	}
	_ = e.release(rec.Worktree)
	return fmt.Errorf("%s stays, because other programs work in it: %s; %s, then run the command again", rec.Worktree, describeProcesses(others), stopHint(root, others))
}

// stopHint says how to stop others, the programs that work in a worktree:
// bot-sessions end stops a session for an issue, and the maintainer closes
// every other program. A draft session lacks an issue for end to name.
func stopHint(root string, others []process) string {
	issues := sessionIssues(others)
	if len(issues) == 0 {
		return "close them"
	}
	numbers := make([]string, len(issues))
	for i, n := range issues {
		numbers[i] = strconv.Itoa(n)
	}
	hint := fmt.Sprintf("run bot-sessions -C %s end %s to stop the session", shellQuote(root), strings.Join(numbers, " "))
	if len(issues) > 1 {
		hint += "s"
	}
	if slices.ContainsFunc(others, func(p process) bool { return p.sessionIssue() == 0 }) {
		hint = "close the other programs, and " + hint
	}
	return hint
}

// sessionIssues lists the issues of the sessions that others belong to,
// each once.
func sessionIssues(others []process) []int {
	var issues []int
	for _, p := range others {
		if n := p.sessionIssue(); n != 0 && !slices.Contains(issues, n) {
			issues = append(issues, n)
		}
	}
	return issues
}

// worktreeRegistered reports whether git lists dir as a worktree of root.
func (e *env) worktreeRegistered(root, dir string) (bool, error) {
	paths, err := e.git.AllWorktreePaths(root)
	if err != nil {
		return false, fmt.Errorf("git worktree list in %s: %v", root, err)
	}
	return slices.ContainsFunc(paths, func(p string) bool { return e.samePath(p, dir) }), nil
}

func (e *env) dropRecord(worktree string) error {
	return e.updateSessions(func(records []session.Session) ([]session.Session, error) {
		kept := records[:0]
		for _, r := range records {
			if !e.samePath(r.Worktree, worktree) {
				kept = append(kept, r)
			}
		}
		return kept, nil
	})
}

// endAgent ends rec's agent and the processes it started, and leaves the
// wrapper running. The wrapper calls it on a hand-off, and ignores the
// Ctrl+C that reaches its console.
func (e *env) endAgent(rec session.Session) error {
	return e.endAgentWith(rec, false)
}

// endAgentWith ends rec's agent as endAgent does. On Windows it sends
// Ctrl+C to Claude Code through rec's multiplexer session first, so Claude
// Code ends its Remote Control session. With skipShared, it skips the Ctrl+C
// when the agent shares this process's console, as it does when a session
// ends itself, because the Ctrl+C would end this process too.
func (e *env) endAgentWith(rec session.Session, skipShared bool) error {
	r := e.newRunner(e)
	a := agentOrDefault(agentList(e.claude), recordedAgent(rec.Agent))
	p := agent.Process{PID: rec.AgentPID, Started: rec.Started, KillWait: e.killWait, End: r.End}
	if e.goos == "windows" && a.Interruptible() && (!skipShared || !e.sharesConsole(rec.AgentPID)) {
		if rec.Name != "" {
			p.Interrupt = func(pid int) error { return r.Interrupt(rec.Name, pid, rec.Started) }
		}
	}
	return a.End(p)
}

// endSession ends a session's agent and its wrapper, then its multiplexer
// session, which remain-on-exit can keep. A session without a running
// wrapper keeps its multiplexer session: a wrapper that runs its hand-off
// command there exits on its own. On Windows the agent ends first, with
// Ctrl+C through the multiplexer session for Claude Code: Ctrl+C from the
// console API fails to reach a process inside psmux. The wrapper then sees
// the claim and exits with status 0. Elsewhere the wrapper's process group
// is ended.
func (e *env) endSession(rec session.Session) error {
	if err := e.endProcesses(rec); err != nil {
		return err
	}
	if rec.WrapperPID == 0 || rec.Name == "" {
		return nil
	}
	// The session ends with its wrapper unless remain-on-exit keeps it, so
	// a failed kill matters only while the session is still listed.
	r := e.newRunner(e)
	if err := r.Kill(rec.Name); err != nil {
		infos, lerr := r.List("")
		if lerr != nil || slices.ContainsFunc(infos, func(i runner.Info) bool { return i.Name == rec.Name }) {
			return err
		}
	}
	// psmux's server for a session that an older release started in the
	// worktree exits a moment after the kill.
	e.waitMultiplexerGone(rec.Worktree, e.killWait)
	return nil
}

// endDeadMultiplexer ends rec's multiplexer session when its process has
// exited and remain-on-exit keeps it. On Windows, the psmux server of a
// session that an older release started in the worktree holds the folder
// until the session ends. A live session stays, because a wrapper without a
// record may still run its hand-off command there. The kill also drops the
// record, which the session's options hold.
func (e *env) endDeadMultiplexer(rec session.Session) error {
	if rec.Name == "" {
		return nil
	}
	r := e.newRunner(e)
	infos, err := r.List("")
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(infos, func(i runner.Info) bool { return i.Name == rec.Name && i.Dead }) {
		return nil
	}
	if err := r.Kill(rec.Name); err != nil {
		return err
	}
	e.waitMultiplexerGone(rec.Worktree, e.killWait)
	return nil
}

// endProcesses ends rec's agent and wrapper, as endSession describes.
func (e *env) endProcesses(rec session.Session) error {
	r := e.newRunner(e)
	if e.goos == "windows" && rec.AgentPID > 0 {
		if err := e.endAgentWith(rec, true); err != nil {
			return err
		}
		wait := e.killWait
		if e.closingCodex {
			// The wrapper still needs to interrupt the turn and unsubscribe.
			wait += e.codexUnloadWait
		}
		if waitEnded(r, rec.WrapperPID, rec.Started, wait) {
			return nil
		}
		if e.closingCodex {
			return fmt.Errorf("the %s wrapper (process %d) is still leaving its Codex thread", rec.Mode, rec.WrapperPID)
		}
	}
	return r.End(rec.WrapperPID, rec.Started)
}

// defaultNewRunner starts, finds and ends sessions in tmux, or psmux on
// Windows.
func defaultNewRunner(e *env) runner.Runner {
	return runner.Multiplexer{KillWait: e.killWait, Fields: session.OptionNames()}
}

// startGrace is how long a record may wait for its wrapper to start.
const startGrace = 2 * time.Minute

// sessionRunning reports whether the session's wrapper runs, or may still
// be starting. A session whose wrapper took its next command has ended, and
// a session that failed to start never runs.
func (e *env) sessionRunning(r session.Session) bool {
	if r.Error != "" {
		return false
	}
	if r.WrapperPID == 0 {
		return !r.HandedOff() && time.Since(r.Started) < startGrace
	}
	return e.newRunner(e).Running(r.WrapperPID, r.Started)
}

// checkStarted refuses a session that is still starting. handOver can't end
// a wrapper that hasn't recorded its process yet, and the old session would
// run next to the new one.
func (e *env) checkStarted(r session.Session) error {
	if r.WrapperPID == 0 && e.sessionRunning(r) {
		return fmt.Errorf("#%d's session in %s is still starting; run the command again after its tab opens", r.Issue, r.Worktree)
	}
	return nil
}

// release gives up the claim on a session that stays.
func (e *env) release(worktree string) error {
	return e.updateSessions(func(records []session.Session) ([]session.Session, error) {
		for i := range records {
			if e.samePath(records[i].Worktree, worktree) {
				records[i].ClosingPID, records[i].ClosingStarted = 0, time.Time{}
			}
		}
		return records, nil
	})
}

// unsavedWork describes the uncommitted files and the commits that every
// remote branch lacks, or returns "" when there are none.
func (e *env) unsavedWork(worktree string) (string, error) {
	dirty, err := e.git.Dirty(worktree)
	if err != nil {
		return "", fmt.Errorf("git status in %s: %v", worktree, err)
	}
	unpushed, err := e.git.Unpushed(worktree)
	if err != nil {
		return "", fmt.Errorf("git rev-list in %s: %v", worktree, err)
	}
	var parts []string
	if dirty {
		parts = append(parts, "uncommitted changes")
	}
	switch unpushed {
	case 0:
	case 1:
		parts = append(parts, "1 unpushed commit")
	default:
		parts = append(parts, fmt.Sprintf("%d unpushed commits", unpushed))
	}
	return strings.Join(parts, " and "), nil
}

// reviewWait is how long closeSession waits for a worktree's reviews.
const reviewWait = 5 * time.Minute

// defaultWaitReviews returns when the jobs finish or the timeout passes.
func defaultWaitReviews(e *env, dir string, ids []int, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	e.roborev.Wait(ctx, dir, ids)
}

// worktreeReviews returns the queued or running roborev jobs' ids for
// worktree.
func (e *env) worktreeReviews(root, worktree string) ([]int, error) {
	jobs, err := e.listReviews(e, root, "--all-branches")
	if err != nil {
		return nil, err
	}
	var ids []int
	for _, j := range jobs {
		if (j.Status == "queued" || j.Status == "running") && j.WorktreePath != "" && e.samePath(j.WorktreePath, worktree) {
			ids = append(ids, j.ID)
		}
	}
	return ids, nil
}

// awaitReviews waits for the roborev reviews that run in worktree, because
// on Windows their git processes keep git worktree remove from deleting it.
// It returns an error when a review still runs after reviewWait. Without
// roborev, it returns nil at once.
func (e *env) awaitReviews(root, worktree string, stdout io.Writer) error {
	ids, err := e.worktreeReviews(root, worktree)
	if err != nil || len(ids) == 0 {
		return nil
	}
	fmt.Fprintf(stdout, "waiting for roborev review %s in %s\n", joinIDs(ids), worktree)
	e.waitReviews(e, root, ids, reviewWait)
	if ids, err = e.worktreeReviews(root, worktree); err != nil || len(ids) == 0 {
		return nil
	}
	return fmt.Errorf("roborev review %s still runs in %s; run the command again after it finishes", joinIDs(ids), worktree)
}

func joinIDs(ids []int) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = fmt.Sprint(id)
	}
	return strings.Join(parts, " ")
}
