package main

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

func newEndCmd() *cobra.Command {
	return &cobra.Command{
		Use:         strings.TrimPrefix(endSynopsis, "bot-sessions "),
		Short:       "close the recorded sessions of each issue, or of the issues a pull request closes, and remove their worktrees",
		Long:        "close the recorded sessions of each issue, or of the issues a pull request closes, and remove their worktrees\n\n" + numbersHelp,
		Annotations: toolsAnnotation("git"),
		RunE:        runE(runEnd),
	}
}

const endSynopsis = "bot-sessions end N..."

const endUsage = "usage: " + endSynopsis + "\n" + numbersHelp

// numbersHelp explains the numbers that start and end accept.
const numbersHelp = "Each N is an issue number or a pull request number. A pull request number names the issues in this repository that the pull request closes."

// runEnd closes sessions on request. Claude Code records nothing when a
// session is archived, so after an archive you run end.
func runEnd(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintf(stderr, "bot-sessions end: name at least one issue or pull request number\n%s\n", endUsage)
		return 2
	}
	var numbers []int
	for _, a := range args {
		n, err := strconv.Atoi(a)
		if err != nil || n < 1 {
			fmt.Fprintf(stderr, "bot-sessions end: %q is not an issue or pull request number\n", a)
			return 2
		}
		numbers = append(numbers, n)
	}
	if !preflight("end", stderr) {
		return 1
	}
	records, err := loadSessions()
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
		root, remote, lookupErr = endRemote()
	}
	var issues []int
	if lookupErr == nil {
		issues, lookupErr = expandPRs(root, remote, numbers, lookup, stdout)
	}
	if lookupErr != nil {
		// Without a lookup, expandPRs only drops repeated issues.
		issues, _ = expandPRs("", "", recorded, nil, io.Discard)
	}
	if err := end(issues, stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions end: %v\n", err)
		return 1
	}
	if lookupErr != nil {
		fmt.Fprintf(stderr, "bot-sessions end: %v\n", lookupErr)
		return 1
	}
	return 0
}

// endRemote is the main worktree and its upstream remote, which the pull
// request lookup reads.
func endRemote() (root, remote string, err error) {
	worktrees, err := worktreePaths()
	if err != nil {
		return "", "", err
	}
	root = filepath.FromSlash(worktrees[0])
	remote, err = upstreamRemote(root)
	return root, remote, err
}

func end(issues []int, stdout io.Writer) error {
	worktrees, err := worktreePaths()
	if err != nil {
		return err
	}
	root := filepath.FromSlash(worktrees[0])
	records, err := loadSessions()
	if err != nil {
		return err
	}
	confirm := newConfirm(stdin, stdout)
	var errs []error
	for _, n := range issues {
		found := false
		for _, r := range records {
			if r.Issue != n {
				continue
			}
			found = true
			fmt.Fprintf(stdout, "closing the %s session for #%d\n", r.Mode, r.Issue)
			if _, err := closeSession(root, r, true, confirm, stdout); err != nil {
				errs = append(errs, err)
			}
		}
		if !found {
			fmt.Fprintf(stdout, "#%d has no recorded session\n", n)
		}
	}
	return errors.Join(errs...)
}
