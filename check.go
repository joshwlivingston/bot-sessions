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
		name:    "check",
		summary: "check that AGENTS.md matches the shared rules",
		run:     runCheck,
	})
}

func runCheck(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions check: unexpected argument %q\n", args[0])
		return 2
	}
	problems, err := check()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions check: %v\n", err)
		return 1
	}
	for _, p := range problems {
		fmt.Fprintln(stderr, p)
	}
	if len(problems) > 0 {
		return 1
	}
	fmt.Fprintf(stdout, "AGENTS.md matches the bot-sessions %s rules\n", version)
	return 0
}

// check returns one line per way AGENTS.md differs from the shared rules. An
// error means the repository lacks what check compares.
func check() ([]string, error) {
	root, err := repoRoot()
	if err != nil {
		return nil, err
	}
	cfg, err := loadConfig(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s is missing; run bot-sessions init", configFile)
	}
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(root, agentsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s is missing; run bot-sessions init", agentsFile)
	}
	if err != nil {
		return nil, err
	}
	text := string(data)
	span, err := findRulesBlock(text)
	if err == errNoRulesBlock {
		return nil, fmt.Errorf("%s has no bot-sessions rules block; run bot-sessions init", agentsFile)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %v", agentsFile, err)
	}

	var problems []string
	if want := rulesBody(cfg.PlanFile); span.Body != want {
		problems = append(problems, rulesProblem(text, span, want))
	}
	return problems, nil
}

// rulesProblem names the first line of the block that differs from want.
func rulesProblem(text string, span rulesSpan, want string) string {
	got := strings.Split(span.Body, "\n")
	wantLines := strings.Split(want, "\n")
	i := 0
	for i < len(got) && i < len(wantLines) && got[i] == wantLines[i] {
		i++
	}
	// The body starts on the line after the begin marker.
	line := strings.Count(text[:span.Start], "\n") + 2 + i
	return fmt.Sprintf("%s:%d: the rules block (version %s) differs from the bot-sessions %s rules: found %s, want %s",
		agentsFile, line, span.Version, version, quoteLine(got, i), quoteLine(wantLines, i))
}

func quoteLine(lines []string, i int) string {
	// A body that ends in a newline splits into a last empty element.
	if i >= len(lines) || (i == len(lines)-1 && lines[i] == "") {
		return "the end of the block"
	}
	return fmt.Sprintf("%q", lines[i])
}
