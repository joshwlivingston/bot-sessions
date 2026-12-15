package main

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

func newPlanCmd() *cobra.Command {
	const summary = "open a plan session for each issue, or for the issues a pull request closes"
	return &cobra.Command{
		Use:         strings.TrimPrefix(planSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + numbersHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev", "claude", "wt", "tmux"),
		RunE:        runE(runPlan),
	}
}

const planSynopsis = "bot-sessions plan N..."

const planUsage = "usage: " + planSynopsis + "\n" + numbersHelp

func runPlan(args []string, stdout, stderr io.Writer) int {
	numbers, code, ok := parseNumberArgs("plan", planUsage, args, stdout, stderr)
	if !ok {
		return code
	}
	var issues []int
	for _, n := range numbers {
		if !slices.Contains(issues, n) {
			issues = append(issues, n)
		}
	}
	if !preflight("plan", stderr) {
		return 1
	}
	if err := planSessions(issues, true, stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions plan: %v\n", err)
		return 1
	}
	return 0
}

// planSessions opens a plan session for each issue that the numbers name. A
// pull request number names the issues that the pull request closes. With
// ask false, it skips the opt-in question. Inside a ready session, it
// records the command for the session's tab instead.
func planSessions(numbers []int, ask bool, stdout io.Writer) error {
	root, err := startRoot()
	if err != nil {
		return err
	}
	issues, err := expandPRs(root, upstreamRemote(root), numbers, numbers, stdout)
	if err != nil || len(issues) == 0 {
		return err
	}
	records, err := loadSessions()
	if err != nil {
		return err
	}
	sessions := make([]session, len(issues))
	for i, n := range issues {
		sessions[i] = newSession(root, n, "plan")
		if err := checkWorktreePath(sessions[i], records); err != nil {
			return err
		}
	}
	// Inside a ready session, the session's tab runs the command after the
	// session's turn ends.
	if ok, err := handOff(stdout); ok || err != nil {
		return err
	}
	return openNew(root, sessions, ask, nil, stdout)
}
