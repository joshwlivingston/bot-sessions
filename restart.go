package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

func newRestartCmd(e *env) *cobra.Command {
	var mode, reason string
	var fresh, all bool
	var kinds kindFlags
	const summary = "open a new session in each issue's worktree and mode, and close the old one"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(restartSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\nThe new session starts a new conversation. Its tab closes the old session before Claude Code starts, so a session can restart itself. Without --fresh, the worktree's branch, commits and uncommitted files stay as they are. A session that already stopped restarts too.\n\n" + restartHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev", "claude", "wt", "tmux"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runRestart(mode, reason, fresh, all, kinds, args, stdout, stderr)
		}),
	}
	cmd.Flags().StringVarP(&mode, "mode", "m", "", "open every new session in this mode instead: plan, build or review")
	cmd.Flags().BoolVar(&fresh, "fresh", false, "with --mode plan, start over: delete the issue's plan files, and recreate each worktree from the default branch, which discards its uncommitted files")
	cmd.Flags().StringVar(&reason, "reason", "", "add this reason for going back to each new session's first prompt")
	cmd.Flags().BoolVarP(&all, "all", "a", false, "restart every recorded plan, build and review session")
	addKindFlags(cmd.Flags(), &kinds)
	return cmd
}

const restartSynopsis = "bot-sessions restart [--mode plan|build|review] [--fresh] [--reason TEXT] (--all | N...)"

const restartUsage = "usage: " + restartSynopsis

const restartHelp = selectionHelp + " " + prClosesHelp + " --all names every recorded plan, build and review session."

func (e *env) runRestart(mode, reason string, fresh, all bool, kinds kindFlags, args []string, stdout, stderr io.Writer) int {
	if mode != "" && mode != "plan" && mode != "build" && mode != "review" {
		fmt.Fprintf(stderr, "bot-sessions restart: --mode is %q; use plan, build or review\n", mode)
		return 2
	}
	// A build session needs the plan file that --fresh deletes.
	if fresh && mode != "plan" {
		fmt.Fprintf(stderr, "bot-sessions restart: --fresh needs --mode plan\n%s\n", restartUsage)
		return 2
	}
	s := selector{name: "restart", usage: restartUsage, kinds: kinds, recorded: true, candidates: func(e *env) ([]candidate, error) {
		return recordCandidates(e, func(r sessionRecord) bool { return r.Mode != "draft" })
	}}
	sel, code, ok := e.selectIssues(s, all, args, stdout, stderr)
	if !ok {
		return code
	}
	if err := e.restart(sel.issues, mode, reason, fresh, sel.lookupErr, stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions restart: %v\n", err)
		return 1
	}
	return 0
}

// restart opens a new session in each issue's recorded worktree, in mode or
// else in the recorded session's mode. The new tab's wrapper ends the
// recorded session before Claude Code starts, so restart can run inside the
// session that it replaces. An issue that can't restart is reported in the
// error, and the other issues restart. A reason goes into each new
// session's first prompt. With fresh, each new session's wrapper recreates
// the worktree from the default branch and deletes the plan files. earlier
// is an error from before restart, which it reports with its own.
func (e *env) restart(issues []int, mode, reason string, fresh bool, earlier error, stdout io.Writer) error {
	root, err := e.startRoot()
	if err != nil {
		return errors.Join(earlier, err)
	}
	records, err := e.loadSessions()
	if err != nil {
		return errors.Join(earlier, err)
	}
	errs := []error{earlier}
	var targets []sessionRecord
	for _, n := range issues {
		found := false
		for _, r := range records {
			if r.Issue != n || r.Mode == "draft" || !r.known() {
				continue
			}
			found = true
			if err := e.checkRestartable(root, r); err != nil {
				errs = append(errs, err)
				continue
			}
			targets = append(targets, r)
		}
		if !found {
			errs = append(errs, fmt.Errorf("#%d has no recorded session; run %s", n, e.selfCommand("start", strconv.Itoa(n))))
		}
	}
	// Inside a ready session, the session's tab runs the command after the
	// session's turn ends, so nothing is written before then. An error
	// keeps the command here, where the session shows it.
	if len(targets) > 0 && errors.Join(errs...) == nil {
		if ok, err := e.handOff(stdout); ok || err != nil {
			return errors.Join(append(errs, err)...)
		}
	}
	var base string
	if fresh && len(targets) > 0 {
		if base, err = e.freshBase(root, e.upstreamRemote(root)); err != nil {
			return errors.Join(append(errs, err)...)
		}
	}
	self, err := e.selfPath()
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	repo := filepath.Base(root)
	var sessions []session
	for _, r := range targets {
		m := mode
		if m == "" {
			m = r.Mode
		}
		if m == "build" {
			if err := e.saveApproved(root, r.Issue, stdout); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		// A review checks the branch, which a detached worktree lacks.
		if m == "review" {
			branch, err := e.hasBranch(r.Worktree)
			if err == nil && !branch {
				err = fmt.Errorf("#%d has no branch: %s is detached", r.Issue, r.Worktree)
			}
			if err != nil {
				errs = append(errs, err)
				continue
			}
		}
		num := strconv.Itoa(r.Issue)
		s := session{
			issue:    r.Issue,
			mode:     m,
			name:     fmt.Sprintf("%s/%s (%s)", repo, num, m),
			prompt:   m + " " + num,
			dir:      r.Worktree,
			existing: true,
			replace:  true,
			fresh:    base,
		}
		if reason != "" {
			file, err := e.writeRestartPrompt(r.Issue, s.prompt+"\n\nReason for going back: "+reason)
			if err != nil {
				errs = append(errs, fmt.Errorf("#%d: %v", r.Issue, err))
				continue
			}
			s.prompt, s.promptFile = "", file
		}
		sessions = append(sessions, s)
	}
	if len(sessions) == 0 {
		return errors.Join(errs...)
	}
	// The new tab of the session that restart runs in ends restart, so
	// that tab opens last. It stays closed after an error, which then stays
	// readable in the session.
	var own []session
	if i := slices.IndexFunc(sessions, func(s session) bool { return e.runsIn(s.dir) }); i >= 0 {
		own = sessions[i : i+1]
		sessions = slices.Delete(slices.Clone(sessions), i, i+1)
	}
	if len(sessions) > 0 {
		errs = append(errs, e.launch(root, self, "", sessions, stdout))
	}
	if len(own) == 0 {
		return errors.Join(errs...)
	}
	if err := errors.Join(errs...); err != nil {
		if own[0].promptFile != "" {
			os.Remove(own[0].promptFile)
		}
		return fmt.Errorf("%w\n#%d's session stays open, so these errors stay readable; run the command again for #%d", err, own[0].issue, own[0].issue)
	}
	// The new tab's wrapper can end this session before or after its turn
	// ends, so the mark goes on before the tab opens.
	mark := func(on bool) error {
		_, err := e.updateRecord(own[0].dir, func(r *sessionRecord) { r.Restarted = on })
		return err
	}
	if err := mark(true); err != nil {
		if own[0].promptFile != "" {
			os.Remove(own[0].promptFile)
		}
		return err
	}
	if err := e.launch(root, self, "", own, stdout); err != nil {
		return errors.Join(err, mark(false))
	}
	return nil
}

// writeRestartPrompt writes prompt to a new file in the drafts folder, which
// the session wrapper reads and deletes. A file keeps the reason's newlines
// and quotes out of the tab's command line.
func (e *env) writeRestartPrompt(n int, prompt string) (string, error) {
	dir, err := e.sessionsDir(e)
	if err != nil {
		return "", err
	}
	prompts := filepath.Join(dir, draftsFolder)
	if err := os.MkdirAll(prompts, 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(prompts, "restart-"+strconv.Itoa(n)+"-*.md")
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(prompt)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// runsIn reports whether the folder that bot-sessions started in, before
// any -C, is inside worktree.
func (e *env) runsIn(worktree string) bool {
	wd := e.callerDir
	if wd == "" {
		wd = e.dir
	}
	return wd != "" && e.within(worktree, wd)
}

// checkRestartable refuses a session whose worktree is gone or isn't one
// that git lists, because the new session would open outside the branch.
func (e *env) checkRestartable(root string, r sessionRecord) error {
	if r.closing() {
		return fmt.Errorf("another process is closing #%d's session in %s", r.Issue, r.Worktree)
	}
	// handOver can't end a wrapper that hasn't recorded its process yet,
	// and the old session would run next to the new one.
	if r.WrapperPID == 0 && e.sessionRunning(r) {
		return fmt.Errorf("#%d's session in %s is still starting; run the command again after its tab opens", r.Issue, r.Worktree)
	}
	num := strconv.Itoa(r.Issue)
	advice := fmt.Sprintf("run %s, then %s", e.selfCommand("end", num), e.selfCommand("start", num))
	if _, err := os.Stat(r.Worktree); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("#%d's worktree %s is missing; %s", r.Issue, r.Worktree, advice)
	} else if err != nil {
		return err
	}
	// Git in an unlisted folder acts on the main checkout.
	registered, err := e.worktreeRegistered(root, r.Worktree)
	if err != nil {
		return err
	}
	if !registered {
		return fmt.Errorf("git doesn't list #%d's folder %s as a worktree; %s", r.Issue, r.Worktree, advice)
	}
	return nil
}
