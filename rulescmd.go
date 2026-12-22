package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

func newRulesCmd(e *env) *cobra.Command {
	cmd := &cobra.Command{
		Use:         "rules TOPIC",
		Short:       "print one topic of the shared rules, filled in for the current repository",
		Long:        "print one topic of the shared rules, filled in for the current repository\n\n" + rulesNotes(),
		Annotations: withoutApproval(toolsAnnotation("git")),
		RunE:        runE(e.runRules),
	}
	cmd.AddCommand(newRulesAddedCmd(e), newRulesExportCmd(e), newRulesListCmd(e))
	return cmd
}

func newRulesListCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:         "list",
		Short:       "list each rules topic and where its text comes from",
		Long:        "list each rules topic and where its text comes from\n\nKIND is built-in or added. FROM is the level whose file wins, or default for the built-in text. STATE is \"loaded\", \"off\" for an empty file, or \"not loaded\" for an added topic past the 10th.",
		Annotations: toolsAnnotation("git"),
		RunE:        runE(e.runRulesList),
	}
}

func (e *env) runRulesList(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: bot-sessions rules list")
		return 2
	}
	if !e.preflight("rules list", stderr) {
		return 1
	}
	root, err := e.git.Root(e.dir)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions rules list: %v\n", err)
		return 1
	}
	var table strings.Builder
	tw := tabwriter.NewWriter(&table, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "TOPIC\tKIND\tFROM\tSTATE\tFILE")
	for _, topic := range ruleTopics {
		text, src, err := e.resolveTopic(root, topic)
		if err != nil {
			fmt.Fprintf(stderr, "bot-sessions rules list: %v\n", err)
			return 1
		}
		fmt.Fprintf(tw, "%s\tbuilt-in\t%s\t%s\t%s\n", topic, src.level, topicState(text, true), src.path)
	}
	added, err := e.addedTopicFiles(root)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions rules list: %v\n", err)
		return 1
	}
	slot := 0
	for _, a := range added {
		if !isOff(a.text) {
			slot++
		}
		fmt.Fprintf(tw, "%s\tadded\t%s\t%s\t%s\n", a.name, a.level, topicState(a.text, slot <= addedSlots), a.path)
	}
	tw.Flush()
	// A built-in topic lacks a file, and tabwriter pads its empty cell.
	for line := range strings.Lines(table.String()) {
		fmt.Fprintln(stdout, strings.TrimRight(line, " \n"))
	}
	return 0
}

// topicState is a topic's STATE in rules list.
func topicState(text string, inSlot bool) string {
	switch {
	case isOff(text):
		return "off"
	case !inSlot:
		return "not loaded"
	}
	return "loaded"
}

const rulesExportUsage = "usage: bot-sessions rules export TOPIC --level repo|user|machine"

func newRulesExportCmd(e *env) *cobra.Command {
	var level string
	cmd := &cobra.Command{
		Use:   "export TOPIC --level repo|user|machine",
		Short: "write a built-in topic to a level's override folder, to edit it there",
		Long:  "write a built-in topic to a level's override folder, to edit it there\n\nThe file is override/TOPIC.md in the level's folder. Its first line holds the built-in topic's sha256 hash, and bot-sessions rules leaves that line out of what it prints. An existing file stays as it is.",
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runRulesExport(level, args, stdout, stderr)
		}),
	}
	cmd.Flags().StringVar(&level, "level", "", "the level to write to: repo, user or machine")
	return cmd
}

func (e *env) runRulesExport(level string, args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || level == "" {
		fmt.Fprintln(stderr, rulesExportUsage)
		return 2
	}
	text, ok := ruleTopic(args[0])
	if !ok {
		fmt.Fprintf(stderr, "bot-sessions rules export: topic %q is unknown\n%s\n", args[0], rulesExportUsage)
		return 2
	}
	if !slices.Contains(levelNames, level) {
		fmt.Fprintf(stderr, "bot-sessions rules export: level %q is unknown\n%s\n", level, rulesExportUsage)
		return 2
	}
	root := ""
	if level == "repo" {
		var err error
		if root, err = e.git.Root(e.dir); err != nil {
			fmt.Fprintf(stderr, "bot-sessions rules export: %v\n", err)
			return 1
		}
	}
	var dir string
	for _, l := range e.ruleLevels(root) {
		if l.name == level {
			dir = l.dir
		}
	}
	if dir == "" {
		fmt.Fprintf(stderr, "bot-sessions rules export: the %s level's folder is unknown\n", level)
		return 1
	}
	path := filepath.Join(dir, "override", args[0]+".md")
	if err := writeNewFile(path, exportHeader(args[0])+"\n"+normalizeRules(text)+"\n"); err != nil {
		if errors.Is(err, fs.ErrExist) {
			fmt.Fprintf(stderr, "bot-sessions rules export: %s already exists\n", path)
		} else {
			fmt.Fprintf(stderr, "bot-sessions rules export: %v\n", err)
		}
		return 1
	}
	fmt.Fprintf(stdout, "wrote %s\n", path)
	return 0
}

// writeNewFile writes data to path and creates its folders. It fails with
// fs.ErrExist when path exists, and leaves that file as it is. A failed
// write removes the file it created, because an empty or partial file would
// turn the topic off or cut it short, and block the next export.
func writeNewFile(path, data string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

func newRulesAddedCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:         "added N",
		Short:       "print the Nth added topic, filled in for the current repository",
		Long:        "print the Nth added topic, filled in for the current repository\n\n" + addedNotes,
		Annotations: toolsAnnotation("git"),
		RunE:        runE(e.runRulesAdded),
	}
}

var addedNotes = fmt.Sprintf("Each level can add topics of its own as added/NAME.md. Added topics load after the built-in topics, sorted by name. A topic replaces one with the same name at a lower level, and an empty file hides that name. Sessions run this command for N from 1 to %d. A slot past the last added topic prints nothing, and topics past the %[1]dth stay unloaded.", addedSlots)

func rulesNotes() string {
	return "Sessions that bot-sessions opens, and every session in a repository that ran bot-sessions opt-in, run this command once per topic when they start. The topics, in order:\n\n  " + strings.Join(ruleTopics, "\n  ") + `

A file at one of three levels replaces a topic. The first level that holds override/TOPIC.md wins:

  repo     .bot-sessions/rules in the repository
  user     bot-sessions/rules in the account's config folder, such as %AppData% on Windows and ~/.config on Linux
  machine  %ProgramData%\bot-sessions\rules on Windows, /etc/bot-sessions/rules elsewhere

An empty file turns the topic off. Placeholders such as {upstreamRepo} are filled in for override and added topics. Adding or removing a topic leaves .claude/settings.json as it is.`
}

func (e *env) runRules(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintf(stderr, "usage: bot-sessions rules TOPIC\n%s\n", rulesNotes())
		return 2
	}
	if _, ok := ruleTopic(args[0]); !ok {
		fmt.Fprintf(stderr, "bot-sessions rules: topic %q is unknown\n%s\n", args[0], rulesNotes())
		return 2
	}
	if !e.preflight("rules", stderr) {
		return 1
	}
	root, err := e.git.Root(e.dir)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions rules: %v\n", err)
		return 1
	}
	text, err := e.sessionTopic(root, args[0])
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions rules: %v\n", err)
		return 1
	}
	printRules(stdout, text, e.rulesParamsFor(root, "main"))
	return 0
}

func (e *env) runRulesAdded(args []string, stdout, stderr io.Writer) int {
	n, err := 0, error(nil)
	if len(args) == 1 {
		n, err = strconv.Atoi(args[0])
	}
	if len(args) != 1 || err != nil || n < 1 || n > addedSlots {
		fmt.Fprintf(stderr, "usage: bot-sessions rules added N, where N is from 1 to %d\n", addedSlots)
		return 2
	}
	if !e.preflight("rules added", stderr) {
		return 1
	}
	root, err := e.git.Root(e.dir)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions rules added: %v\n", err)
		return 1
	}
	topics, err := e.addedTopics(root)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions rules added: %v\n", err)
		return 1
	}
	if n <= len(topics) {
		printRules(stdout, topics[n-1].text, e.rulesParamsFor(root, "main"))
	}
	return 0
}

// printRules prints text rendered for the repository at root. Text that
// holds only white space turns the topic off and prints nothing.
func printRules(stdout io.Writer, text string, params rulesParams) {
	if isOff(text) {
		return
	}
	fmt.Fprintln(stdout, normalizeRules(renderRules(text, params)))
}

const precedence = "Where shared rules conflict with this repository's AGENTS.md, follow AGENTS.md."

func (e *env) sessionTopic(root, topic string) (string, error) {
	text, source, err := e.resolveTopic(root, topic)
	if err == nil && topic == "shared-rules" && source.level != builtInLevel {
		text = strings.TrimSpace(text) + "\n\n" + precedence
	}
	return text, err
}

// The wrapper moves to the main checkout to let Windows remove a worktree.
// Rules still belong to the agent's working tree.
func (e *env) sessionRules(worktree string) (map[string]string, error) {
	root, err := e.git.Root(worktree)
	if err != nil {
		return nil, err
	}
	added, err := e.addedTopics(root)
	if err != nil {
		return nil, err
	}
	params := e.rulesParamsFor(root, "main")
	out := map[string]string{}
	for i, call := range rulesCalls() {
		var text string
		if i < len(ruleTopics) {
			text, err = e.sessionTopic(root, ruleTopics[i])
			if err != nil {
				return nil, err
			}
		} else if slot := i - len(ruleTopics); slot < len(added) {
			text = added[slot].text
		}
		var b strings.Builder
		printRules(&b, text, params)
		if b.Len() > 0 {
			out[call] = b.String()
		}
	}
	return out, nil
}
