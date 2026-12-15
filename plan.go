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
	numbers, ok := parseNumberArgs("plan", planUsage, args, stderr)
	if !ok {
		return 2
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
	if err := startNumbers(issues, "plan", stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions plan: %v\n", err)
		return 1
	}
	return 0
}
