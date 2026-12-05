package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
)

func init() {
	commands = append(commands, command{
		name:    "doctor",
		summary: "report the tools each command needs and how to fix them",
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
	if root, err := repoRoot(); err == nil {
		line, ok := githubCheckLine(root)
		fmt.Fprintln(stdout, "GitHub check: "+line)
		if !ok {
			code = 1
		}
	}
	return code
}

// githubCheckLine says whether root's .claude/settings.json holds the
// current GitHub check.
func githubCheckLine(root string) (string, bool) {
	w, err := claudeSettingsWrite(root)
	switch {
	case err != nil:
		return fmt.Sprintf("%v; fix the file, then run bot-sessions sync", err), false
	case w != nil:
		return claudeSettingsFile + " lacks it; run bot-sessions sync", false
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
		return doctorLine{problem: t.missing()}
	}
	version := "installed"
	if t.versionArgs != nil {
		if out, err := runTool(t.name, t.versionArgs...); err == nil {
			if first, _, _ := strings.Cut(strings.TrimSpace(out), "\n"); first != "" {
				version = strings.TrimSpace(first)
			}
		}
	}
	if t.status == nil {
		return doctorLine{status: version}
	}
	status, problem := t.status()
	if problem != "" {
		return doctorLine{status: version + "; ", problem: problem}
	}
	return doctorLine{status: version + ", " + status}
}
