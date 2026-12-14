package main

import (
	"fmt"
	"io"
	"strings"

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
	return "Sessions that bot-sessions opens, and every session in a repository that ran bot-sessions opt-in, run this command once per topic when they start. The topics, in order:\n\n  " + strings.Join(ruleTopics, "\n  ") + `

A file at one of three levels replaces a topic. The first level that holds override/TOPIC.md wins:

  repo     .bot-sessions/rules in the repository
  user     bot-sessions/rules in the user's config folder
  machine  %ProgramData%\bot-sessions\rules on Windows, /etc/bot-sessions/rules elsewhere

An empty file turns the topic off.`
}

func runRules(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintf(stderr, "usage: bot-sessions rules TOPIC\n%s\n", rulesNotes())
		return 2
	}
	if _, ok := ruleTopic(args[0]); !ok {
		fmt.Fprintf(stderr, "bot-sessions rules: topic %q is unknown\n%s\n", args[0], rulesNotes())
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
	text, _, err := resolveTopic(root, args[0])
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions rules: %v\n", err)
		return 1
	}
	printRules(stdout, text, root)
	return 0
}

// printRules prints text rendered for the repository at root. Text that
// holds only white space turns the topic off and prints nothing.
func printRules(stdout io.Writer, text, root string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	fmt.Fprintln(stdout, normalizeRules(renderRules(text, rulesParamsFor(root, "main"))))
}
