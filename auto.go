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
)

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
// error makes every command ask.
func (e *env) runsAuto(root, name string, issues []int) bool {
	if len(issues) == 0 {
		issues = []int{0}
	}
	for _, n := range issues {
		names, _, err := e.autoCommands(root, n)
		if err != nil || !slices.Contains(names, name) {
			return false
		}
	}
	return true
}

// autoNames are the commands that an auto file may name: each command that
// approval asks about. issue, review-gate and draft are declared to run
// without a prompt, but approval.Command.Protected and the hook's walkLine
// still ask before them in some cases.
func autoNames() []string {
	names := []string{"issue", "review-gate", "draft"}
	for name, c := range approvalCommands() {
		if name != "" && !c.NoApproval && !slices.Contains(names, name) {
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
	valid := autoNames()
	for i, line := range strings.Split(withoutBOM(data), "\n") {
		name := strings.TrimSpace(line)
		if name == "" {
			continue
		}
		if !slices.Contains(valid, name) {
			return nil, fmt.Errorf("%s line %d: %q isn't a command that approval asks about; use one of %s", path, i+1, name, strings.Join(valid, ", "))
		}
		names = append(names, name)
	}
	return names, nil
}
