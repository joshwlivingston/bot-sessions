package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

func init() {
	commands = append(commands, command{
		name:    "doctor",
		summary: "report the tools each command needs and how to fix them",
		usage:   "bot-sessions doctor",
		run:     runDoctor,
	})
}

func runDoctor(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions doctor: unexpected argument %q\n", args[0])
		return 2
	}
	code := 0
	for _, t := range tools {
		usedBy := toolUsers(t.name)
		if !t.onThisSystem() || len(usedBy) == 0 {
			continue
		}
		line := toolLine(t)
		if line.problem != "" {
			code = 1
		}
		fmt.Fprintf(stdout, "%s (used by %s): %s%s\n", t.name, strings.Join(usedBy, ", "), line.status, line.problem)
	}
	if paths := pathBinaries("bot-sessions"); len(paths) > 1 {
		fmt.Fprintf(stdout, "bot-sessions: %d binaries on PATH, and the first one runs. Remove the others, or move the folder of the one you want to the front of PATH:\n", len(paths))
		for i, p := range paths {
			if i == 0 {
				p += " (runs)"
			}
			fmt.Fprintln(stdout, "  "+p)
		}
	}
	if line, ok := githubCheckLine(); line != "" {
		fmt.Fprintln(stdout, "GitHub check: "+line)
		if !ok {
			code = 1
		}
	}
	return code
}

// pathBinaries is a variable so tests can fake what PATH holds.
var pathBinaries = binariesOnPath

// binariesOnPath returns each distinct executable named name on PATH, in PATH
// order. The first one is the one a command runs. A folder listed twice, or a
// link to a file already found, counts once.
func binariesOnPath(name string) []string {
	var paths []string
	var found []os.FileInfo
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		path, err := exec.LookPath(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || slices.ContainsFunc(found, func(f os.FileInfo) bool { return os.SameFile(f, info) }) {
			continue
		}
		found = append(found, info)
		paths = append(paths, path)
	}
	return paths
}

// githubCheckLine says whether the repository's .claude/settings.json holds
// the current GitHub check. It is empty outside a repository that sync can
// update, which is one whose AGENTS.md has a rules block.
func githubCheckLine() (string, bool) {
	if _, err := lookPath("git"); err != nil {
		return "", true
	}
	root, err := repoRoot()
	if err != nil {
		return "", true
	}
	agents, err := os.ReadFile(filepath.Join(root, agentsFile))
	if err != nil {
		return "", true
	}
	if _, err := findRulesBlock(string(agents)); err == errNoRulesBlock {
		return "", true
	} else if err != nil {
		return fmt.Sprintf("%s: %v; fix the rules block, then run bot-sessions sync", agentsFile, err), false
	}
	w, err := claudeSettingsWrite(root)
	switch {
	case err != nil:
		return fmt.Sprintf("%v; fix the file, then run bot-sessions sync", err), false
	case w != nil && w.create:
		return claudeSettingsFile + " is missing; run bot-sessions sync", false
	case w != nil:
		return claudeSettingsFile + " has an outdated or partial check; run bot-sessions sync", false
	}
	return "in " + claudeSettingsFile, true
}

// toolUsers returns the sorted names of the commands that use the tool.
func toolUsers(name string) []string {
	var users []string
	for _, c := range commands {
		if slices.Contains(c.tools, name) {
			users = append(users, c.name)
		}
	}
	slices.Sort(users)
	return users
}

type doctorLine struct {
	status, problem string
}

func toolLine(t tool) doctorLine {
	if _, err := lookPath(t.name); err != nil {
		return doctorLine{problem: t.missing().String()}
	}
	version := "installed"
	if t.minVersion != "" {
		first, p := t.versionCheck()
		if !p.isZero() {
			if _, ok := parseVersion(first); ok {
				return doctorLine{status: first + "; ", problem: p.String()}
			}
			return doctorLine{problem: p.String()}
		}
		version = first
	} else if t.versionArgs != nil {
		if out, err := runTool(t.name, t.versionArgs...); err == nil {
			if first, _, _ := strings.Cut(strings.TrimSpace(out), "\n"); first != "" {
				version = strings.TrimSpace(first)
			}
		}
	}
	if t.status == nil {
		return doctorLine{status: version}
	}
	status, p := t.status()
	if !p.isZero() {
		return doctorLine{status: version + "; ", problem: p.String()}
	}
	return doctorLine{status: version + ", " + status}
}
