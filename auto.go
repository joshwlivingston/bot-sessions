package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

// autoHelp describes auto mode in the help of each command with --auto.
const autoHelp = `Auto mode: an auto file lists the bot-sessions commands that run without the approval prompt, one command name per line, such as merge. A file at one of three levels sets them. The first level that holds a file wins whole, and the levels never merge:

  issue  plans/N.auto in the main worktree, which --auto writes for issue N
  repo   .bot-sessions/auto in the repository
  user   bot-sessions/auto in the account's config folder, such as %AppData% on Windows and ~/.config on Linux

An empty file makes every command ask. Without any file, every command asks. A name that approval never asks about makes every command ask until the file is fixed. bot-sessions restart also runs without a prompt when the file lists the mode of each session that it opens, such as plan for restart N --mode plan. bot-sessions replan runs without a prompt only when the file lists replan. A command line with --auto always asks.`

// autoLevel is one place that an auto file can be: issue, repo or user.
type autoLevel struct {
	name string
	path string
}

// defaultUserAutoFile is the user level's auto file, next to its rules
// folder.
func defaultUserAutoFile() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "bot-sessions", "auto"), nil
}

// autoFile is issue n's auto file, relative to the main worktree.
func autoFile(n int) string {
	return planDir + "/" + strconv.Itoa(n) + ".auto"
}

// autoLevels returns the auto files for issue n in the repository whose
// main worktree is root, from the one that wins to the one that loses. n == 0
// leaves out the issue level. A user whose config folder is unknown lacks a
// user level.
func (e *env) autoLevels(root string, n int) []autoLevel {
	var levels []autoLevel
	if n > 0 {
		levels = append(levels, autoLevel{"issue", filepath.Join(root, filepath.FromSlash(autoFile(n)))})
	}
	levels = append(levels, autoLevel{"repo", filepath.Join(root, ".bot-sessions", "auto")})
	if path, err := e.userAutoFile(); err == nil {
		levels = append(levels, autoLevel{"user", path})
	}
	return levels
}

// autoCommands returns the commands that run without a prompt for issue n,
// from the first auto file that exists, with that file's level. Levels never
// merge. Without any file, level is empty and every command asks.
func (e *env) autoCommands(root string, n int) (names []string, level autoLevel, err error) {
	for _, l := range e.autoLevels(root, n) {
		data, err := os.ReadFile(l.path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, l, err
		}
		names, err := parseAuto(l.path, data)
		return names, l, err
	}
	return nil, autoLevel{}, nil
}

// runsAuto reports whether bot-sessions name runs without a prompt for each
// issue in issues, or, without issues, for the repository. A file with an
// error makes every command ask, and runsAuto returns the first such error
// so the prompt can name it.
func (e *env) runsAuto(root, name string, issues []int) (bool, error) {
	if len(issues) == 0 {
		issues = []int{0}
	}
	auto := true
	for _, n := range issues {
		names, _, err := e.autoCommands(root, n)
		if err != nil {
			return false, err
		}
		auto = auto && slices.Contains(names, name)
	}
	return auto, nil
}

// restartRunsAuto reports whether bot-sessions restart runs without a prompt
// for each issue in issues. An issue's auto file lets restart run when it
// lists restart, or lists the step that restart opens: mode when it is set,
// or else the mode of each recorded session of the issue. An issue without
// such a session asks. Errors are returned as runsAuto returns them.
func (e *env) restartRunsAuto(root string, issues []int, mode string) (bool, error) {
	if len(issues) == 0 {
		return false, nil
	}
	var records []session.Session
	if mode == "" {
		var err error
		if records, err = e.loadSessions(); err != nil {
			return false, err
		}
	}
	for _, n := range issues {
		names, _, err := e.autoCommands(root, n)
		if err != nil {
			return false, err
		}
		if slices.Contains(names, "restart") {
			continue
		}
		if mode != "" {
			if !slices.Contains(names, mode) {
				return false, nil
			}
			continue
		}
		found := false
		for _, r := range records {
			// restart restarts these sessions.
			if r.Issue != n || !r.HasIssue() || !r.Known() {
				continue
			}
			found = true
			if !slices.Contains(names, r.Mode) {
				return false, nil
			}
		}
		if !found {
			return false, nil
		}
	}
	return true, nil
}

// autoNames are the commands that an auto file may name: each command that
// approval asks about. gh, issue, review-gate and draft are declared to run
// without a prompt, but approval.Command.Protected and the hook's walkLine
// still ask before them in some cases.
func autoNames() []string {
	names := []string{"gh", "issue", "review-gate", "draft"}
	for name, c := range approvalCommands() {
		// Approval never asks about show, which only marks drafts as shown.
		if name != "" && name != approval.ShowCommand && !c.NoApproval && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// parseAuto reads an auto file: one command name per line. Blank lines are
// skipped.
func parseAuto(path string, data []byte) ([]string, error) {
	names := []string{}
	for i, line := range strings.Split(withoutBOM(data), "\n") {
		name := strings.TrimSpace(line)
		if name == "" {
			continue
		}
		if err := checkAutoName(name); err != nil {
			return nil, fmt.Errorf("%s line %d: %w", path, i+1, err)
		}
		names = append(names, name)
	}
	return names, nil
}

func checkAutoName(name string) error {
	valid := autoNames()
	if !slices.Contains(valid, name) {
		return fmt.Errorf("%q isn't a command that approval asks about; use one of %s", name, strings.Join(valid, ", "))
	}
	return nil
}

// issueAutoHelp is --auto's help on a command that opens an issue's
// sessions.
const issueAutoHelp = "write plans/N.auto for each issue"

// addAutoFlag adds --auto with help before the list's description. Add it
// after addAgentFlags, whose PreRunE it wraps.
func addAutoFlag(cmd *cobra.Command, e *env, help string) {
	addNamedAutoFlag(cmd, e, "auto", help)
}

// addNamedAutoFlag is addAutoFlag with the flag called name.
func addNamedAutoFlag(cmd *cobra.Command, e *env, name, help string) {
	f := cmd.Flags()
	list := f.String(name, "", help+`: the comma-separated commands that run without a prompt for the issue, such as "submit,review,merge,end"; "" makes every command ask`)
	agentPreRun := cmd.PreRunE
	cmd.PreRunE = func(c *cobra.Command, args []string) error {
		if err := agentPreRun(c, args); err != nil {
			return err
		}
		e.autoSet = f.Changed(name)
		e.autoList = nil
		if !e.autoSet {
			return nil
		}
		for _, command := range strings.Split(*list, ",") {
			command = strings.TrimSpace(command)
			if command == "" {
				continue
			}
			if err := checkAutoName(command); err != nil {
				return fmt.Errorf("--%s: %w", name, err)
			}
			e.autoList = append(e.autoList, command)
		}
		return nil
	}
}

// writeAutoFiles writes plans/N.auto for each issue when the command has
// --auto. The file stays until a later --auto replaces it.
func (e *env) writeAutoFiles(issues []int) error {
	if !e.autoSet || len(issues) == 0 {
		return nil
	}
	root, err := e.startRoot()
	if err != nil {
		return err
	}
	return writeAutoList(root, e.autoList, issues)
}

// writeAutoList writes list to plans/N.auto in the main worktree root for
// each issue in issues.
func writeAutoList(root string, list []string, issues []int) error {
	text := ""
	for _, name := range list {
		text += name + "\n"
	}
	for _, n := range issues {
		path := filepath.Join(root, filepath.FromSlash(autoFile(n)))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			return err
		}
	}
	return nil
}
