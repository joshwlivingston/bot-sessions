package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
	"github.com/spf13/cobra"
)

func newEndCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:         strings.TrimPrefix(endSynopsis, "bot-sessions "),
		Short:       "close each issue's sessions and remove their worktrees",
		Long:        "close each issue's sessions and remove their worktrees\n\n" + numbersHelp + " " + endInsideHelp,
		Annotations: toolsAnnotation("git"),
		RunE:        runE(e.runEnd),
	}
}

const endSynopsis = "bot-sessions end N..."

// endInsideHelp explains end inside one of the sessions that it closes.
const endInsideHelp = "Run inside a session whose step is done, end waits for a turn that ends ready, ends the session, and then runs in the session's tab. Inside a named session whose step isn't done, end refuses."

const endUsage = "usage: " + endSynopsis + "\n" + numbersHelp

// numbersHelp explains the numbers that plan, end and restart accept.
const numbersHelp = "Each N is an issue number or a pull request number. A pull request number names the issues in this repository that the pull request closes. " + rangeHelp

// rangeHelp explains the range that each command accepts in place of N.
const rangeHelp = "A range FIRST:LAST, such as 395:400, names every issue numbered from FIRST to LAST. A range of more than 10 issues asks before the command acts, when stdin is a terminal."

// runEnd closes sessions on request. Claude Code records nothing when a
// session is archived, so after an archive you run end.
func (e *env) runEnd(args []string, stdout, stderr io.Writer) int {
	numbers, code, ok := e.parseNumberArgs("end", endUsage, args, stdout, stderr)
	if !ok {
		return code
	}
	if !e.preflight("end", stderr) {
		return 1
	}
	records, err := e.loadSessions()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions end: %v\n", err)
		return 1
	}
	// Sessions are recorded by issue, and issues and pull requests share
	// one sequence of numbers, so a recorded number is an issue.
	var recorded, lookup []int
	for _, n := range numbers {
		if slices.ContainsFunc(records, func(r sessionRecord) bool { return r.Issue == n }) {
			recorded = append(recorded, n)
		} else {
			lookup = append(lookup, n)
		}
	}
	// The config matters only for a lookup, so a broken config leaves
	// recorded issues to end.
	var root, remote string
	var lookupErr error
	if len(lookup) > 0 {
		root, remote, lookupErr = e.endRemote()
	}
	var issues []int
	if lookupErr == nil {
		issues, lookupErr = e.expandPRs(root, remote, numbers, lookup, stdout)
	}
	if lookupErr != nil {
		// Without a lookup, expandPRs only drops repeated issues.
		issues, _ = e.expandPRs("", "", recorded, nil, io.Discard)
	}
	if err := e.end(issues, stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions end: %v\n", err)
		return 1
	}
	if lookupErr != nil {
		fmt.Fprintf(stderr, "bot-sessions end: %v\n", lookupErr)
		return 1
	}
	return 0
}

// parseNumberArgs reads the issue and pull request numbers that the named
// command takes. When ok is false, it has printed the problem, and the
// command returns code.
func (e *env) parseNumberArgs(name, usage string, args []string, stdout, stderr io.Writer) (numbers []int, code int, ok bool) {
	if len(args) == 0 {
		fmt.Fprintf(stderr, "bot-sessions %s: name at least one issue or pull request number\n%s\n", name, usage)
		return nil, 2, false
	}
	var items issuerange.Selection
	for _, a := range args {
		r, isRange, err := issuerange.Parse(a)
		n, numErr := strconv.Atoi(a)
		switch {
		case err != nil:
			fmt.Fprintf(stderr, "bot-sessions %s: %v\n%s\n", name, err, usage)
			return nil, 2, false
		case isRange:
			items = append(items, issuerange.Item{Range: r})
		case numErr != nil || n < 1:
			fmt.Fprintf(stderr, "bot-sessions %s: %q is not an issue or pull request number\n", name, a)
			return nil, 2, false
		default:
			items = append(items, issuerange.Item{Number: n})
		}
	}
	s := selector{name: name, usage: usage, kinds: kindFlags{issuesOnly: true}}
	sel, code, ok := e.expandRanges(s, items, stdout, stderr)
	return sel.issues, code, ok
}

// endRemote is the main worktree and its upstream remote, which the pull
// request lookup reads.
func (e *env) endRemote() (root, remote string, err error) {
	worktrees, err := e.git.WorktreePaths(e.dir)
	if err != nil {
		return "", "", err
	}
	root = filepath.FromSlash(worktrees[0])
	return root, e.upstreamRemote(root), nil
}

func (e *env) end(issues []int, stdout io.Writer) error {
	worktrees, err := e.git.WorktreePaths(e.dir)
	if err != nil {
		return err
	}
	root := filepath.FromSlash(worktrees[0])
	for _, n := range issues {
		if err := e.adoptSessions(root, n, stdout); err != nil {
			return err
		}
	}
	records, err := e.loadSessions()
	if err != nil {
		return err
	}
	// Inside a ready session, the whole command runs once, from that
	// session's tab after its turn ends.
	if ok, err := e.handOff(stdout); ok || err != nil {
		return err
	}
	// Closing the session that end runs in would end end too.
	if wt := os.Getenv(worktreeEnv); wt != "" {
		for _, r := range records {
			if !slices.Contains(issues, r.Issue) || !e.samePath(r.Worktree, wt) {
				continue
			}
			if len(r.Next) > 0 {
				return fmt.Errorf("the %s session for %s runs this command and already hands off to %s, so it stays open", r.Mode, r.label(), strings.Join(append([]string{"bot-sessions"}, r.Next...), " "))
			}
			return fmt.Errorf("the %s session for %s runs this command and its step isn't done, so it stays open", r.Mode, r.label())
		}
	}
	confirm := newConfirm(e.stdin, stdout)
	var errs []error
	for _, n := range issues {
		found := false
		for _, r := range records {
			if r.Issue != n {
				continue
			}
			found = true
			fmt.Fprintf(stdout, "closing the %s session for #%d\n", r.Mode, r.Issue)
			if _, err := e.closeSession(root, r, true, true, confirm, stdout); err != nil {
				errs = append(errs, err)
			}
		}
		if !found {
			fmt.Fprintf(stdout, "#%d has no recorded session\n", n)
		}
	}
	return errors.Join(errs...)
}
