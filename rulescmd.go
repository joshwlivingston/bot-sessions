package main

import (
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"
)

func newRulesCmd() *cobra.Command {
	return &cobra.Command{
		Use:         "rules N",
		Short:       "print one part of the shared rules, filled in for the current repository",
		Long:        "print one part of the shared rules, filled in for the current repository\n\n" + rulesNotes(),
		Annotations: toolsAnnotation("git"),
		RunE:        runE(runRules),
	}
}

func rulesNotes() string {
	return "N is the part's number, from 1 to " + strconv.Itoa(len(ruleParts())) + ". Sessions that bot-sessions opens, and every session in a repository that ran bot-sessions opt-in, run this command when they start."
}

func runRules(args []string, stdout, stderr io.Writer) int {
	parts := ruleParts()
	if len(args) != 1 {
		fmt.Fprintf(stderr, "usage: bot-sessions rules N\n%s\n", rulesNotes())
		return 2
	}
	n, err := strconv.Atoi(args[0])
	if err != nil || n < 1 || n > len(parts) {
		fmt.Fprintf(stderr, "bot-sessions rules: part %q is not a number from 1 to %d\n", args[0], len(parts))
		return 2
	}
	if !preflight("rules", stderr) {
		return 1
	}
	root, err := repoRoot()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions rules: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, normalizeRules(renderRules(parts[n-1], rulesParamsFor(root, "main"))))
	return 0
}
