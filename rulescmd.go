package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
)

func init() {
	commands = append(commands, command{
		name:    "rules",
		summary: "print one part of the shared rules, filled in for the current repository",
		tools:   []string{"git"},
		usage:   "bot-sessions rules N",
		notes:   "N is the part's number, from 1 to " + strconv.Itoa(len(ruleParts())) + ". The SessionStart hooks in .claude/settings.json run this command.",
		run:     runRules,
	})
}

func runRules(args []string, stdout, stderr io.Writer) int {
	parts := ruleParts()
	if len(args) != 1 {
		printCommandUsage(lookupCommand("rules"), stderr)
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
	cfg, err := loadConfig(root)
	if errors.Is(err, fs.ErrNotExist) {
		cfg = defaultConfig
	} else if err != nil {
		fmt.Fprintf(stderr, "bot-sessions rules: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, normalizeRules(renderRules(parts[n-1], rulesParamsFor(root, cfg, "main"))))
	return 0
}
