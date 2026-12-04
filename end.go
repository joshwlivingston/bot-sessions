package main

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
)

func init() {
	commands = append(commands, command{
		name:    "end",
		summary: "close each issue's recorded sessions and remove their worktrees",
		tools:   []string{"git"},
		run:     runEnd,
	})
}

const endUsage = "usage: bot-sessions end N..."

// runEnd closes sessions on request. Claude Code records nothing when a
// session is archived, so after an archive you run end.
func runEnd(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintf(stderr, "bot-sessions end: name at least one issue number\n%s\n", endUsage)
		return 2
	}
	var issues []int
	seen := map[int]bool{}
	for _, a := range args {
		n, err := strconv.Atoi(a)
		if err != nil || n < 1 {
			fmt.Fprintf(stderr, "bot-sessions end: %q is not an issue number\n", a)
			return 2
		}
		if !seen[n] {
			seen[n] = true
			issues = append(issues, n)
		}
	}
	if !preflight("end", stderr) {
		return 1
	}
	if err := end(issues, stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions end: %v\n", err)
		return 1
	}
	return 0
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
