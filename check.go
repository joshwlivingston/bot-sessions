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
)

func init() {
	commands = append(commands, command{
		name:    "check",
		summary: "check that AGENTS.md matches the shared rules",
		tools:   []string{"git"},
		run:     runCheck,
	})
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
	wantPath := strings.ReplaceAll(cfg.PlanFile, "{n}", "N")
	blockPlanFiles := map[string]bool{}
	for _, p := range planPaths(text) {
		inBlock := p.offset >= span.Start && p.offset < span.End
		if inBlock {
			blockPlanFiles[strings.TrimSuffix(p.path, "N.md")+"{n}.md"] = true
		}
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
	// A block rendered with one other planFile is compared with the rules
	// rendered with that planFile. The plan path problems already name its
	// plan paths, and the rules problem names any other edit.
	renderedWith := cfg.PlanFile
	if len(blockPlanFiles) == 1 {
		for f := range blockPlanFiles {
			renderedWith = f
		}
	}
	if want := rulesBody(renderedWith); span.Body != want {
		problems = append(problems, rulesProblem(text, span, want)+"; run bot-sessions sync")
	}
	return problems, nil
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

// rulesProblem names the first line of the block that differs from want.
func rulesProblem(text string, span rulesSpan, want string) string {
	got := splitLines(span.Body)
	wantLines := splitLines(want)
	i := 0
	for i < len(got) && i < len(wantLines) && got[i] == wantLines[i] {
		i++
	}
	// The body starts on the line after the begin marker.
	line := strings.Count(text[:span.Start], "\n") + 2 + i
	if i == len(got) && i == len(wantLines) {
		// Every line matches, so the body lacks its last line break and the
		// end marker shares the last rule's line.
		return fmt.Sprintf("%s: the end marker is not on its own line", rulesPrefix(line-1, span))
	}
	return fmt.Sprintf("%s: found %s, want %s", rulesPrefix(line, span), quoteLine(got, i), quoteLine(wantLines, i))
}

func rulesPrefix(line int, span rulesSpan) string {
	return fmt.Sprintf("%s:%d: the rules block (version %s) differs from the bot-sessions %s rules",
		agentsFile, line, span.Version, version)
}

// splitLines drops the empty element that follows a final line break.
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func quoteLine(lines []string, i int) string {
	if i >= len(lines) {
		return "the end of the block"
	}
	return fmt.Sprintf("%q", lines[i])
}
