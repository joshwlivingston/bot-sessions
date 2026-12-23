package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/spf13/cobra"
)

// choice is the agent, model and effort that a session or a review runs
// with. An empty model or effort leaves the agent's own setting in place.
type choice struct {
	Agent  string `json:"agent"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// commitReview names the review that roborev runs on each commit. roborev's
// own settings hold its default, and the defaults files leave it out.
const commitReview = "commit-review"

// defaultNames lists each step and each reviewer that has a default, in the
// order that bot-sessions defaults prints them.
var defaultNames = []string{"draft", "plan", "build", "review", "setup", "release", commitReview, "diff-review", "pr-review"}

// repoDefaultsFile is the repository's defaults file in the main worktree
// root.
func repoDefaultsFile(root string) string {
	return filepath.Join(root, ".bot-sessions", "defaults.json")
}

// defaultUserDefaultsFile is the account's defaults file, next to its auto
// file.
func defaultUserDefaultsFile() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "bot-sessions", "defaults.json"), nil
}

// defaultsFiles returns the defaults files for the repository whose main
// worktree is root, from the one that wins to the one that loses. An empty
// root, outside a repository, and an account whose config folder is
// unknown each lack a file.
func (e *env) defaultsFiles(root string) []string {
	var files []string
	if root != "" {
		files = append(files, repoDefaultsFile(root))
	}
	if path, err := e.userDefaultsFile(); err == nil {
		files = append(files, path)
	}
	return files
}

// stepDefault returns the default for the step or reviewer name: the
// repository's entry, then the account's entry, then the default agent
// without a model or effort. An entry wins whole. A file with an error
// returns the error.
func (e *env) stepDefault(root, name string) (choice, error) {
	for _, path := range e.defaultsFiles(root) {
		entries, err := readDefaults(path)
		if err != nil {
			return choice{}, err
		}
		if c, ok := entries[name]; ok {
			return c, nil
		}
	}
	return choice{Agent: defaultAgent}, nil
}

// readDefaults reads and checks the defaults file at path. A missing file
// holds no entries.
func readDefaults(path string) (map[string]choice, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]choice{}, nil
	}
	if err != nil {
		return nil, err
	}
	return parseDefaults(path, data)
}

// parseDefaults reads a defaults file's text. The error names the file and
// each unknown step, reviewer, agent or effort.
func parseDefaults(path string, data []byte) (map[string]choice, error) {
	entries := map[string]choice{}
	if len(bytes.TrimSpace([]byte(withoutBOM(data)))) == 0 {
		return entries, nil
	}
	if err := json.Unmarshal([]byte(withoutBOM(data)), &entries); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var problems []string
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		c := entries[name]
		if c.Agent == "" {
			c.Agent = defaultAgent
			entries[name] = c
		}
		if err := checkChoice(name, c); err != nil {
			problems = append(problems, err.Error())
		}
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("%s:\n  %s", path, strings.Join(problems, "\n  "))
	}
	return entries, nil
}

// checkChoice fails when a defaults file can't hold c for name.
func checkChoice(name string, c choice) error {
	if name == commitReview {
		return fmt.Errorf("roborev holds %s's default; run bot-sessions defaults set %s", commitReview, commitReview)
	}
	if !slices.Contains(defaultNames, name) {
		return fmt.Errorf("unknown step or reviewer %q; use one of %s", name, strings.Join(defaultNames, ", "))
	}
	return checkAgentEffort(name, c)
}

// checkAgentEffort fails when c names an unknown agent, or an effort that
// its agent leaves out.
func checkAgentEffort(name string, c choice) error {
	a, err := agentIn(agentList(claude.Claude{}), c.Agent)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if c.Effort != "" && !slices.Contains(a.Efforts(), c.Effort) {
		return fmt.Errorf("%s: unknown effort %q for %s; use one of %s", name, c.Effort, c.Agent, strings.Join(a.Efforts(), ", "))
	}
	return nil
}

// writeDefault sets name's entry in the defaults file at path, keeps the
// other entries, and creates the file and its folder when they are missing.
// It checks only the new entry, so a write can replace an entry with an
// error.
func writeDefault(path, name string, c choice) error {
	if c.Agent == "" {
		c.Agent = defaultAgent
	}
	if err := checkChoice(name, c); err != nil {
		return err
	}
	entries := map[string]choice{}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if text := strings.TrimSpace(withoutBOM(data)); text != "" {
		if err := json.Unmarshal([]byte(text), &entries); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	entries[name] = c
	data, err = json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// defaultsHelp is bot-sessions defaults' long help.
const defaultsHelp = `Each step and each reviewer runs with a default agent, model and effort.

The steps are draft, plan, build, review, setup and release. The reviewers are commit-review, the review that roborev runs on each commit; diff-review, which checks a branch's diff against its issues; and pr-review, which checks a pull request's title and body.

Two files hold the defaults. Each one is a JSON object keyed by step or reviewer, such as {"build": {"agent": "codex", "model": "gpt-5", "effort": "high"}}:

  repository  .bot-sessions/defaults.json in the main worktree
  account     bot-sessions/defaults.json in the account's config folder, such as %AppData% on Windows and ~/.config on Linux

A session or a branch review uses the first of these that applies:

  1. the command's --agent and --agent-args, or review-branch's --reviewer-agent and --reviewer-args
  2. the issue's last agent, model and effort, when auto mode runs the command without a prompt
  3. the repository's entry
  4. the account's entry
  5. Claude Code without a model or effort flag

An entry applies whole. A repository entry without a model leaves the account's model unused.

roborev's own settings hold commit-review's default: review_agent, review_model and review_reasoning. bot-sessions defaults set commit-review runs roborev config set on the repository's .roborev.toml, or with --account on roborev's global config.

Without a subcommand, defaults prints one line for each step and reviewer.`

func newDefaultsCmd(e *env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "defaults",
		Short: "print the agent, model and effort that each step and reviewer uses, or set one",
		Long:  defaultsHelp,
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			if len(args) > 0 {
				fmt.Fprintf(stderr, "bot-sessions defaults: unexpected argument %q\n", args[0])
				return 2
			}
			if err := e.printDefaults(stdout); err != nil {
				if !errors.Is(err, errReported) {
					fmt.Fprintf(stderr, "bot-sessions defaults: %v\n", err)
				}
				return 1
			}
			return 0
		}),
	}
	var c choice
	var account, yes bool
	set := &cobra.Command{
		Use:   "set NAME",
		Short: "write the default of one step or reviewer to the repository's defaults file, or to the account's with --account",
		Long:  "set writes the agent, model and effort of the step or reviewer NAME: draft, plan, build, review, setup, release, commit-review, diff-review or pr-review. bot-sessions defaults -h describes the files.\n\nFor commit-review, set shows the roborev config set commands that it runs and the file that roborev changes, and asks before it runs them. --yes skips the question, and a run without a terminal needs it.",
		Args:  cobra.ExactArgs(1),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			if err := e.setDefault(args[0], c, account, yes, stdout); err != nil {
				fmt.Fprintf(stderr, "bot-sessions defaults set: %v\n", err)
				return 1
			}
			return 0
		}),
	}
	f := set.Flags()
	f.StringVar(&c.Agent, "agent", defaultAgent, "choose claude or codex")
	f.StringVar(&c.Model, "model", "", "the agent's model, such as opus or gpt-5; without it, the agent's own setting applies")
	f.StringVar(&c.Effort, "effort", "", "the agent's effort, such as high; without it, the agent's own setting applies")
	f.BoolVar(&account, "account", false, "write the account's file instead of the repository's")
	f.BoolVarP(&yes, "yes", "y", false, "for commit-review, run the roborev commands without asking")
	cmd.AddCommand(set)
	return cmd
}

// defaultsRoot returns the main worktree, or "" outside a repository.
func (e *env) defaultsRoot() string {
	root, err := e.startRoot()
	if err != nil {
		return ""
	}
	return root
}

// printDefaults prints one line for each step and reviewer. A failed
// reviewer lookup prints its error on the reviewer's line, and the other
// lines still print.
func (e *env) printDefaults(stdout io.Writer) error {
	root := e.defaultsRoot()
	dir := root
	if dir == "" {
		dir = e.dir
	}
	var lookupErr error
	for _, name := range defaultNames {
		if name != commitReview {
			c, err := e.stepDefault(root, name)
			if err != nil {
				return err
			}
			fmt.Fprintf(stdout, "%-14s%s\n", name, describeChoice(c))
			continue
		}
		r := e.reviewer()
		c, err := r.CommitDefault(dir)
		switch {
		case err != nil:
			lookupErr = errReported
			fmt.Fprintf(stdout, "%-14sunknown: %v\n", name, err)
		case c.Agent == "":
			c.Agent = r.Name() + "'s default agent"
			fallthrough
		default:
			fmt.Fprintf(stdout, "%-14s%s\n", name, describeChoice(c))
		}
	}
	return lookupErr
}

// describeChoice names c's agent, and its model and effort when they are
// set.
func describeChoice(c choice) string {
	s := c.Agent
	if c.Model != "" {
		s += ", model " + c.Model
	}
	if c.Effort != "" {
		s += ", effort " + c.Effort
	}
	return s
}

// setDefault writes c as name's default: to the repository's file, or with
// account to the account's file. commit-review goes to the reviewer's own
// settings after the maintainer agrees, or with yes.
func (e *env) setDefault(name string, c choice, account, yes bool, stdout io.Writer) error {
	if !slices.Contains(defaultNames, name) {
		return fmt.Errorf("unknown step or reviewer %q; use one of %s", name, strings.Join(defaultNames, ", "))
	}
	if err := checkAgentEffort(name, c); err != nil {
		return err
	}
	root := e.defaultsRoot()
	if name == commitReview {
		return e.setCommitDefault(root, c, account, yes, stdout)
	}
	var path string
	if account {
		p, err := e.userDefaultsFile()
		if err != nil {
			return fmt.Errorf("the account's config folder is unknown: %w", err)
		}
		path = p
	} else {
		if root == "" {
			return errors.New("the folder is outside a Git repository; run it in the repository, or use --account")
		}
		path = repoDefaultsFile(root)
	}
	if err := writeDefault(path, name, c); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s: %s in %s\n", name, describeChoice(c), path)
	return nil
}

func (e *env) setCommitDefault(root string, c choice, account, yes bool, stdout io.Writer) error {
	if root == "" && !account {
		return errors.New("the folder is outside a Git repository; run it in the repository, or use --account")
	}
	dir := root
	if dir == "" {
		dir = e.dir
	}
	r := e.reviewer()
	commands, file := r.CommitDefaultChange(dir, account, c)
	fmt.Fprintf(stdout, "%s holds %s's default. This runs:\n  %s\nand changes %s.\n", r.Name(), commitReview, strings.Join(commands, "\n  "), file)
	if !yes {
		if !e.stdinIsTerminal() {
			return errors.New("the question needs a terminal; run it again with --yes")
		}
		if !newConfirm(e.stdin, stdout)("Continue?") {
			fmt.Fprintln(stdout, "changed nothing")
			return nil
		}
	}
	if err := r.SetCommitDefault(dir, account, c); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s: %s in %s\n", commitReview, describeChoice(c), file)
	return nil
}
