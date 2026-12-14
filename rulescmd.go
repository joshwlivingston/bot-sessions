package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

func newRulesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:         "rules TOPIC",
		Short:       "print one topic of the shared rules, filled in for the current repository",
		Long:        "print one topic of the shared rules, filled in for the current repository\n\n" + rulesNotes(),
		Annotations: toolsAnnotation("git"),
		RunE:        runE(runRules),
	}
	cmd.AddCommand(newRulesAddedCmd())
	return cmd
}

func newRulesAddedCmd() *cobra.Command {
	return &cobra.Command{
		Use:         "added N",
		Short:       "print the Nth added topic, filled in for the current repository",
		Long:        "print the Nth added topic, filled in for the current repository\n\n" + addedNotes,
		Annotations: toolsAnnotation("git"),
		RunE:        runE(runRulesAdded),
	}
}

var addedNotes = fmt.Sprintf("Each level can add topics of its own as added/NAME.md. Added topics load after the built-in topics, sorted by name. A topic replaces one with the same name at a lower level, and an empty file hides that name. Sessions run this command for N from 1 to %d. A slot past the last added topic prints nothing.", addedSlots)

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

func runRulesAdded(args []string, stdout, stderr io.Writer) int {
	n, err := 0, error(nil)
	if len(args) == 1 {
		n, err = strconv.Atoi(args[0])
	}
	if len(args) != 1 || err != nil || n < 1 || n > addedSlots {
		fmt.Fprintf(stderr, "usage: bot-sessions rules added N, where N is from 1 to %d\n", addedSlots)
		return 2
	}
	if !preflight("rules added", stderr) {
		return 1
	}
	root, err := repoRoot()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions rules added: %v\n", err)
		return 1
	}
	topics, err := addedTopics(root)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions rules added: %v\n", err)
		return 1
	}
	if n <= len(topics) {
		printRules(stdout, topics[n-1].text, root)
	}
	return 0
}

// printRules prints text rendered for the repository at root. Text that
// holds only white space turns the topic off and prints nothing.
func printRules(stdout io.Writer, text, root string) {
	if isOff(text) {
		return
	}
	fmt.Fprintln(stdout, normalizeRules(renderRules(text, rulesParamsFor(root, "main"))))
}
