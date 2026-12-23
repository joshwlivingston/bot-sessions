package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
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
