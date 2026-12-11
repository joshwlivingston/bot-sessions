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
		summary: "check the tools and repository setup that bot-sessions needs, and how to fix them",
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
	report := func(c doctorCheck) {
		fmt.Fprintf(stdout, "%-4s %s: %s\n", c.mark, c.name, c.text)
		for _, fix := range c.fixes {
			fmt.Fprintln(stdout, "     -> "+fix)
		}
		if c.mark == markFail {
			code = 1
		}
	}
	for _, t := range tools {
		if t.onThisSystem() && toolUsed(t.name) {
			report(toolCheck(t))
		}
	}
	if c, ok := binariesCheck(); ok {
		report(c)
	}
	if c, ok := githubCheck(); ok {
		report(c)
	}
	return code
}

const (
	markOK   = "ok"
	markWarn = "warn"
	markFail = "fail"
)

// doctorCheck is one line of doctor's report. fixes holds the commands to run or
// pages to read, each printed on its own line under the check.
type doctorCheck struct {
	mark, name, text string
	fixes            []string
}

func failed(name, text string, p problem) doctorCheck {
	c := doctorCheck{mark: markFail, name: name, text: text + p.msg}
	if p.fix != "" {
		c.fixes = []string{p.fix}
	}
	return c
}

// binariesCheck warns when PATH holds several bot-sessions binaries. A
// binary after the first never runs, so each fix removes one of those.
func binariesCheck() (doctorCheck, bool) {
	paths := pathBinaries("bot-sessions")
	if len(paths) < 2 {
		return doctorCheck{}, false
	}
	c := doctorCheck{
		mark: markWarn,
		name: "bot-sessions",
		text: fmt.Sprintf("%d binaries on PATH, and %s runs", len(paths), paths[0]),
	}
	for _, p := range paths[1:] {
		c.fixes = append(c.fixes, removeCommand(p))
	}
	return c, true
}

// removeCommand returns the shell command that deletes path: PowerShell on
// Windows and sh elsewhere. The path is single-quoted, so neither shell
// expands anything in it.
func removeCommand(path string) string {
	if goos == "windows" {
		return "Remove-Item '" + strings.ReplaceAll(path, "'", "''") + "'"
	}
	return "rm '" + strings.ReplaceAll(path, "'", `'\''`) + "'"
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

// githubCheck says whether the repository's .claude/settings.json holds the
// current GitHub check. It reports false outside a repository that sync can
// update, which is one whose AGENTS.md has a rules block.
func githubCheck() (doctorCheck, bool) {
	if _, err := lookPath("git"); err != nil {
		return doctorCheck{}, false
	}
	root, err := repoRoot()
	if err != nil {
		return doctorCheck{}, false
	}
	agents, err := os.ReadFile(filepath.Join(root, agentsFile))
	if err != nil {
		return doctorCheck{}, false
	}
	const name = "GitHub check"
	sync := func(msg string) (doctorCheck, bool) {
		return failed(name, "", problem{msg: msg, fix: "bot-sessions sync"}), true
	}
	if _, err := findRulesBlock(string(agents)); err == errNoRulesBlock {
		return doctorCheck{}, false
	} else if err != nil {
		return sync(fmt.Sprintf("%s: %v; fix the rules block in %s", agentsFile, err, filepath.FromSlash(root)))
	}
	where := claudeSettingsFile + " in " + filepath.FromSlash(root)
	w, err := claudeSettingsWrite(root)
	switch {
	case err != nil:
		return sync(fmt.Sprintf("%v; fix the file in %s", err, filepath.FromSlash(root)))
	case w != nil && w.create:
		return sync(where + " is missing")
	case w != nil:
		return sync(where + " has an outdated or partial check")
	}
	return doctorCheck{mark: markOK, name: name, text: where + " is current"}, true
}

// toolUsed says whether any command uses the tool.
func toolUsed(name string) bool {
	return slices.ContainsFunc(commands, func(c command) bool { return slices.Contains(c.tools, name) })
}

func toolCheck(t tool) doctorCheck {
	if _, err := lookPath(t.name); err != nil {
		return failed(t.name, "", t.missing())
	}
	version := "installed"
	if t.minVersion != "" {
		first, p := t.versionCheck()
		if !p.isZero() {
			if _, ok := parseVersion(first); ok {
				return failed(t.name, first+"; ", p)
			}
			return failed(t.name, "", p)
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
		return doctorCheck{mark: markOK, name: t.name, text: version}
	}
	status, p := t.status()
	if !p.isZero() {
		return failed(t.name, version+"; ", p)
	}
	return doctorCheck{mark: markOK, name: t.name, text: version + ", " + status}
}
