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

	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/spf13/cobra"
)

func newStartCmd() *cobra.Command {
	var opts startOptions
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(startSynopsis, "bot-sessions "),
		Short:       "open a plan or build session for each issue, or for the issues a pull request closes",
		Long:        "open a plan or build session for each issue, or for the issues a pull request closes\n\n" + numbersHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev", "claude", "wt", "tmux"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return runStart(opts, args, stdout, stderr)
		}),
	}
	flags := cmd.Flags()
	flags.StringVarP(&opts.mode, "mode", "m", "", "start every issue in this mode: plan or build")
	flags.BoolVarP(&opts.all, "all", "a", false, "start every issue that bot-sessions status lists under \"Ready now\"")
	flags.BoolVarP(&opts.yes, "yes", "y", false, fmt.Sprintf("with --all, start more than %d sessions without asking, and skip the opt-in question", askAbove))
	return cmd
}

// askOptIn would print its question in every test of start. Tests replace
// it.
var askOptIn = offerOptIn

const startSynopsis = "bot-sessions start [--mode plan|build] [--yes] (--all | N...)"

const startUsage = "usage: " + startSynopsis + "\n" + numbersHelp

type startOptions struct {
	mode string
	all  bool
	yes  bool
}

// askAbove is the most sessions that start --all opens without asking.
const askAbove = 5

func runStart(opts startOptions, args []string, stdout, stderr io.Writer) int {
	if opts.mode != "" && opts.mode != "plan" && opts.mode != "build" {
		fmt.Fprintf(stderr, "bot-sessions start: --mode is %q; use plan or build\n", opts.mode)
		return 2
	}
	if opts.yes && !opts.all {
		fmt.Fprintf(stderr, "bot-sessions start: --yes needs --all\n%s\n", startUsage)
		return 2
	}
	if opts.all && len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions start: --all can't be used with numbers\n%s\n", startUsage)
		return 2
	}
	if !opts.all && len(args) == 0 {
		fmt.Fprintf(stderr, "bot-sessions start: name at least one issue or pull request number, or use --all\n%s\n", startUsage)
		return 2
	}
	var issues []int
	seen := map[int]bool{}
	for _, a := range args {
		n, err := strconv.Atoi(a)
		switch {
		case err != nil || n < 1:
			fmt.Fprintf(stderr, "bot-sessions start: %q is not an issue or pull request number\n", a)
			return 2
		case !seen[n]:
			seen[n] = true
			issues = append(issues, n)
		}
	}
	if !preflight("start", stderr) {
		return 1
	}
	var err error
	if opts.all {
		err = startAll(context.Background(), opts.mode, opts.yes, stdout)
	} else {
		err = startNumbers(issues, opts.mode, stdout)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions start: %v\n", err)
		return 1
	}
	return 0
}

// startRoot returns the main worktree.
func startRoot() (string, error) {
	// Plan files are gitignored, so they live in the main worktree only.
	worktrees, err := git.WorktreePaths("")
	if err != nil {
		return "", err
	}
	return filepath.FromSlash(worktrees[0]), nil
}

// startAll starts every issue that bot-sessions status lists under "Ready
// now". It skips an issue with a recorded session, including a plan session
// that start N would replace, because --all only opens new sessions. It asks
// before it opens more than askAbove sessions, unless yes is set.
func startAll(ctx context.Context, mode string, yes bool, stdout io.Writer) error {
	root, err := startRoot()
	if err != nil {
		return err
	}
	items, err := status(ctx)
	if err != nil {
		return err
	}
	ready := readyNow(items)
	if len(ready) == 0 {
		fmt.Fprintln(stdout, "no issue is ready")
		return nil
	}
	records, err := loadSessions()
	if err != nil {
		return err
	}
	var issues []int
	for _, n := range ready {
		if i := slices.IndexFunc(records, func(r sessionRecord) bool { return r.Issue == n && r.known() }); i >= 0 {
			fmt.Fprintf(stdout, "skipping #%d: it has a %s session; end it or run %s\n", n, records[i].Mode, selfCommand("prune"))
			continue
		}
		issues = append(issues, n)
	}
	if len(issues) == 0 {
		return nil
	}
	if len(issues) > askAbove && !yes {
		// The preview leaves the messages to the start that follows.
		sessions, err := plannedSessions(root, issues, mode, io.Discard)
		if err != nil {
			return err
		}
		for _, s := range sessions {
			fmt.Fprintf(stdout, "#%d %s\n", s.issue, s.mode)
		}
		if !newConfirm(stdin, stdout)(fmt.Sprintf("Start %d sessions?", len(sessions))) {
			fmt.Fprintln(stdout, "started no session")
			return nil
		}
	}
	return start(issues, mode, !yes, stdout)
}

// startNumbers starts the issues that the numbers name.
func startNumbers(numbers []int, mode string, stdout io.Writer) error {
	root, err := startRoot()
	if err != nil {
		return err
	}
	issues, err := expandPRs(root, upstreamRemote(root), numbers, numbers, stdout)
	if err != nil || len(issues) == 0 {
		return err
	}
	return start(issues, mode, true, stdout)
}

// start opens a session for each issue. With ask false, as under --yes, it
// skips the opt-in question.
func start(issues []int, mode string, ask bool, stdout io.Writer) error {
	root, err := startRoot()
	if err != nil {
		return err
	}
	sessions, err := plannedSessions(root, issues, mode, stdout)
	if err != nil {
		return err
	}
	records, err := loadSessions()
	if err != nil {
		return err
	}
	// Every check runs before a plan session closes, so a failed start
	// leaves it running.
	var plans []sessionRecord
	for _, s := range sessions {
		if r, ok := planToReplace(s, records); ok {
			plans = append(plans, r)
			continue
		}
		if err := checkWorktreePath(s, records); err != nil {
			return err
		}
	}
	if err := checkOutside(plans); err != nil {
		return err
	}
	return openNew(root, sessions, ask, func() error { return closePlanSessions(root, plans, stdout) }, stdout)
}

// plannedSessions picks each issue's mode: build when its plan file exists
// in root, the main worktree, and was saved after the issue last changed,
// plan otherwise, and mode for every issue when mode is set. Each session
// opens in its own worktree under root. Outside plan mode, an approved
// draft becomes the plan file first. A plan session leaves the draft and
// its approval as they are, because it may still revise the draft.
func plannedSessions(root string, issues []int, mode string, stdout io.Writer) ([]session, error) {
	repo := filepath.Base(root)
	saved := map[int]time.Time{}
	var withPlan []int
	for _, n := range issues {
		if mode != "plan" {
			if err := saveApproved(root, n, stdout); err != nil {
				return nil, err
			}
		}
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(planFile(n))))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		saved[n] = info.ModTime()
		withPlan = append(withPlan, n)
	}
	changed := map[int]time.Time{}
	// An explicit mode needs nothing from GitHub.
	if len(withPlan) > 0 && mode == "" {
		var err error
		if changed, err = fetchChanged(root, upstreamRemote(root), withPlan); err != nil {
			return nil, err
		}
	}
	var sessions []session
	for _, n := range issues {
		num := strconv.Itoa(n)
		t, ok := saved[n]
		current := ok && !t.Before(changed[n])
		m := mode
		switch {
		case m != "":
		case current:
			m = "build"
		default:
			m = "plan"
		}
		sessions = append(sessions, session{
			issue:   n,
			mode:    m,
			planned: ok,
			name:    fmt.Sprintf("%s/%s (%s)", repo, num, m),
			prompt:  m + " " + num,
			dir:     sessionDir(root, n),
		})
	}
	return sessions, nil
}
