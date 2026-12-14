package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/spf13/cobra"
)

func newRulesCmd() *cobra.Command {
	return &cobra.Command{
		Use:         "rules TOPIC",
		Short:       "print one topic of the shared rules, filled in for the current repository",
		Long:        "print one topic of the shared rules, filled in for the current repository\n\n" + rulesNotes(),
		Annotations: toolsAnnotation("git"),
		RunE:        runE(runRules),
	}
}

func rulesNotes() string {
	return "Sessions that bot-sessions opens, and every session in a repository that ran bot-sessions opt-in, run this command once per topic when they start. The topics, in order:\n\n  " + strings.Join(ruleTopics, "\n  ")
}

func runRules(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintf(stderr, "usage: bot-sessions rules TOPIC\n%s\n", rulesNotes())
		return 2
	}
	text, ok := ruleTopic(args[0])
	if !ok {
		fmt.Fprintf(stderr, "bot-sessions rules: topic %q is unknown\n%s\n", args[0], rulesNotes())
		return 2
	}
	if !preflight("rules", stderr) {
		return 1
	}
	root, err := git.Root("")
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions rules: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, normalizeRules(renderRules(text, rulesParamsFor(root, "main"))))
	return 0
}
