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

func newRestartCmd() *cobra.Command {
	var mode, reason string
	var fresh bool
	const summary = "open a new session in each issue's worktree and mode, and close the old one"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(restartSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\nThe new session starts a new conversation. Its tab closes the old session before Claude Code starts, so a session can restart itself. The worktree's branch, commits and uncommitted files stay as they are. A session that already stopped restarts too.\n\n" + numbersHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev", "claude", "wt", "tmux"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return runRestart(mode, reason, fresh, args, stdout, stderr)
		}),
	}
	cmd.Flags().StringVarP(&mode, "mode", "m", "", "open every new session in this mode instead: plan or build")
	cmd.Flags().BoolVar(&fresh, "fresh", false, "with --mode plan, start over: recreate each worktree from the default branch and delete the issue's plan files")
	cmd.Flags().StringVar(&reason, "reason", "", "add this reason for going back to each new session's first prompt")
	return cmd
}

const restartSynopsis = "bot-sessions restart [--mode plan|build] [--fresh] [--reason TEXT] N..."

const restartUsage = "usage: " + restartSynopsis + "\n" + numbersHelp

func runRestart(mode, reason string, fresh bool, args []string, stdout, stderr io.Writer) int {
	if mode != "" && mode != "plan" && mode != "build" {
		fmt.Fprintf(stderr, "bot-sessions restart: --mode is %q; use plan or build\n", mode)
		return 2
	}
	// A build session needs the plan file that --fresh deletes.
	if fresh && mode != "plan" {
		fmt.Fprintf(stderr, "bot-sessions restart: --fresh needs --mode plan\n%s\n", restartUsage)
		return 2
	}
	numbers, ok := parseNumberArgs("restart", restartUsage, args, stderr)
	if !ok {
		return 2
	}
	if !preflight("restart", stderr) {
		return 1
	}
	issues, lookupErr, err := resolveRecorded(numbers, stdout)
	if err == nil {
		err = restart(issues, mode, reason, fresh, stdout)
	}
	if err = errors.Join(err, lookupErr); err != nil {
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
// the worktree from the default branch and deletes the plan files.
func restart(issues []int, mode, reason string, fresh bool, stdout io.Writer) error {
	root, err := startRoot()
	if err != nil {
		return err
	}
	records, err := loadSessions()
	if err != nil {
		return err
	}
	var errs []error
	var targets []sessionRecord
	for _, n := range issues {
		found := false
		for _, r := range records {
			if r.Issue != n || r.Mode == "draft" || !r.known() {
				continue
			}
			found = true
			if err := checkRestartable(root, r); err != nil {
				errs = append(errs, err)
				continue
			}
			targets = append(targets, r)
		}
		if !found {
			errs = append(errs, fmt.Errorf("#%d has no recorded session; run %s", n, selfCommand("start", strconv.Itoa(n))))
		}
	}
	var base string
	if fresh && len(targets) > 0 {
		if base, err = freshBase(root, upstreamRemote(root)); err != nil {
			return errors.Join(append(errs, err)...)
		}
	}
	repo := filepath.Base(root)
	// The new tab ends the session that restart runs in, so that tab opens
	// last, after every other tab.
	if i := slices.IndexFunc(targets, runsIn); i >= 0 {
		own := targets[i]
		targets = append(slices.Delete(targets, i, i+1), own)
	}
	var sessions []session
	for _, r := range targets {
		m := mode
		if m == "" {
			m = r.Mode
		}
		if m == "build" {
			if err := saveApproved(root, r.Issue, stdout); err != nil {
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
			file, err := writeRestartPrompt(r.Issue, s.prompt+"\n\nReason for going back: "+reason)
			if err != nil {
				errs = append(errs, fmt.Errorf("#%d: %v", r.Issue, err))
				continue
			}
			s.prompt, s.promptFile = "", file
		}
		sessions = append(sessions, s)
	}
	if len(sessions) > 0 {
		self, err := selfPath()
		if err == nil {
			err = launch(root, self, "", sessions, stdout)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// writeRestartPrompt writes prompt to a new file in the drafts folder, which
// the session wrapper reads and deletes. A file keeps the reason's newlines
// and quotes out of the tab's command line.
func writeRestartPrompt(n int, prompt string) (string, error) {
	dir, err := sessionsDir()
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

// runsIn reports whether restart runs inside r's worktree.
func runsIn(r sessionRecord) bool {
	wd := callerDir
	if wd == "" {
		wd, _ = os.Getwd()
	}
	return wd != "" && within(r.Worktree, wd)
}

// checkRestartable refuses a session whose worktree is gone or isn't one
// that git lists, because the new session would open outside the branch.
func checkRestartable(root string, r sessionRecord) error {
	if r.closing() {
		return fmt.Errorf("another process is closing #%d's session in %s", r.Issue, r.Worktree)
	}
	// handOver can't end a wrapper that hasn't recorded its process yet,
	// and the old session would run next to the new one.
	if r.WrapperPID == 0 && sessionRunning(r) {
		return fmt.Errorf("#%d's session in %s is still starting; run the command again after its tab opens", r.Issue, r.Worktree)
	}
	num := strconv.Itoa(r.Issue)
	advice := fmt.Sprintf("run %s, then %s", selfCommand("end", num), selfCommand("start", num))
	if _, err := os.Stat(r.Worktree); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("#%d's worktree %s is missing; %s", r.Issue, r.Worktree, advice)
	} else if err != nil {
		return err
	}
	// Git in an unlisted folder acts on the main checkout.
	registered, err := worktreeRegistered(root, r.Worktree)
	if err != nil {
		return err
	}
	if !registered {
		return fmt.Errorf("git doesn't list #%d's folder %s as a worktree; %s", r.Issue, r.Worktree, advice)
	}
	return nil
}
