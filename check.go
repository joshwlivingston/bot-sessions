package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
)

func newCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:         "check",
		Short:       "check the plan paths and the rules block in AGENTS.md",
		Annotations: toolsAnnotation("git"),
		RunE:        runE(runCheck),
	}
}

func runCheck(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions check: unexpected argument %q\n", args[0])
		return 2
	}
	if !preflight("check", stderr) {
		return 1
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
	fmt.Fprintln(stdout, "AGENTS.md passes bot-sessions check")
	return 0
}

// check returns one line per problem in AGENTS.md: a plan file path that
// differs from planFile, or a conflict left in the rules block. Local edits
// to the rules pass. An error means the repository lacks what check reads.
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
	wantPath := strings.ReplaceAll(cfg.PlanFile, "{n}", "N")
	for _, p := range planPaths(text) {
		inBlock := p.offset >= span.Start && p.offset < span.End
		if p.path == wantPath {
			continue
		}
		problem := fmt.Sprintf("%s:%d: the plan file path %q differs from planFile %q in %s",
			agentsFile, p.line, p.path, cfg.PlanFile, configFile)
		if inBlock {
			problem += "; run bot-sessions sync"
		}
		problems = append(problems, problem)
	}
	problems = append(problems, conflictProblems(text, span)...)
	return problems, nil
}

func conflictProblems(text string, span rulesSpan) []string {
	var problems []string
	for _, line := range conflictLines(text, span) {
		problems = append(problems, fmt.Sprintf(
			"%s:%d: the rules block has an unresolved conflict; resolve it and remove the conflict markers",
			agentsFile, line))
	}
	return problems
}

type planPath struct {
	path   string
	line   int
	offset int
}

var codeSpanRE = regexp.MustCompile("`([^`\n]+)`")

// planPaths lists the code spans in AGENTS.md that name a plan file: a path
// that ends in N.md, where N follows nothing or a character other than a
// letter or digit. DESIGN.md is no plan file.
func planPaths(text string) []planPath {
	var paths []planPath
	for _, m := range codeSpanRE.FindAllStringSubmatchIndex(text, -1) {
		p := text[m[2]:m[3]]
		rest, ok := strings.CutSuffix(p, "N.md")
		if !ok || (rest != "" && isAlnum(rest[len(rest)-1])) {
			continue
		}
		paths = append(paths, planPath{
			path:   p,
			line:   strings.Count(text[:m[0]], "\n") + 1,
			offset: m[0],
		})
	}
	return paths
}

func isAlnum(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}
