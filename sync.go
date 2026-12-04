package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func init() {
	commands = append(commands, command{
		name:    "sync",
		summary: "update the shared rules in AGENTS.md",
		tools:   []string{"git"},
		run:     runSync,
	})
}

func runSync(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions sync: unexpected argument %q\n", args[0])
		return 2
	}
	if !preflight("sync", stderr) {
		return 1
	}
	root, err := repoRoot()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions sync: %v\n", err)
		return 1
	}
	msg, err := syncRules(root)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions sync: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, msg)
	return 0
}

// syncRules replaces the rules block in root's AGENTS.md with the embedded
// rules and returns a line describing the result. Versions are not compared,
// so an older binary downgrades the rules and the line names both versions.
func syncRules(root string) (string, error) {
	path := filepath.Join(root, agentsFile)
	old, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%s not found; run bot-sessions init first", agentsFile)
	}
	if err != nil {
		return "", err
	}
	text := string(old)
	span, err := findRulesBlock(text)
	if err == errNoRulesBlock {
		return "", fmt.Errorf("%s has no bot-sessions rules block; run bot-sessions init first", agentsFile)
	}
	if err != nil {
		return "", fmt.Errorf("%s: %v", agentsFile, err)
	}
	cfg, err := loadConfig(root)
	if errors.Is(err, fs.ErrNotExist) {
		cfg = defaultConfig
	} else if err != nil {
		return "", err
	}
	block := rulesBlock(version, cfg.PlanFile)
	if strings.Contains(text, "\r\n") {
		block = strings.ReplaceAll(block, "\n", "\r\n")
	}
	updated := text[:span.Start] + block + text[span.End:]
	if updated == text {
		return fmt.Sprintf("shared rules already at %s; nothing changed", version), nil
	}
	w := fileWrite{name: agentsFile, data: []byte(updated)}
	if err := w.apply(root); err != nil {
		return "", err
	}
	return fmt.Sprintf("updated shared rules in %s from %s to %s", agentsFile, span.Version, version), nil
}
