package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	releasetag "github.com/joshwlivingston/bot-sessions/internal/release"
	"github.com/spf13/cobra"
)

func newDoctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "check the tools and repository setup that bot-sessions needs, and how to fix them",
		RunE:  runE(runDoctor),
	}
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
	if root, agents, ok := adoptedRepo(); ok {
		if c, ok := rulesCheck(agents); ok {
			report(c)
		}
		report(workflowCheck(root))
		report(hookCheck(root))
		report(githubCheck(root, agents))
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

// adoptedRepo returns the repository's root and its AGENTS.md text. It
// reports false outside a repository that init adopted, which is one whose
// AGENTS.md has a rules block. A malformed block counts as adopted.
func adoptedRepo() (root, agents string, ok bool) {
	if _, err := lookPath("git"); err != nil {
		return "", "", false
	}
	root, err := repoRoot()
	if err != nil {
		return "", "", false
	}
	data, err := os.ReadFile(filepath.Join(root, agentsFile))
	if err != nil {
		return "", "", false
	}
	if _, err := findRulesBlock(string(data)); err == errNoRulesBlock {
		return "", "", false
	}
	return root, string(data), true
}

// updateCommand installs the latest bot-sessions, as the README shows.
var updateCommand = map[string]string{
	"linux":   "curl -fsSL https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.sh | sh",
	"windows": "irm https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.ps1 | iex",
}

// rulesCheck compares the rules block's version with this binary's. It
// reports false for a malformed block, which githubCheck reports.
func rulesCheck(agents string) (doctorCheck, bool) {
	span, err := findRulesBlock(agents)
	if err != nil {
		return doctorCheck{}, false
	}
	const name = "rules"
	block, binary := span.Version, version
	if block == binary {
		return doctorCheck{mark: markOK, name: name, text: agentsFile + " has the rules from " + block}, true
	}
	text := fmt.Sprintf("%s has rules from %s, and bot-sessions is %s", agentsFile, block, binary)
	b, okB := releasetag.Parse(block)
	v, okV := releasetag.Parse(binary)
	switch {
	case !okB || !okV:
		return doctorCheck{mark: markWarn, name: name, text: text + "; doctor can't tell which is newer", fixes: []string{"bot-sessions sync"}}, true
	case b.Before(v):
		return failed(name, text, problem{fix: "bot-sessions sync"}), true
	default:
		return failed(name, text+"; update bot-sessions", problem{fix: fixFor(updateCommand)}), true
	}
}

// workflowCheck warns when the CI workflow is missing. Any file at that path
// counts, because add-ci leaves an existing file as it is.
func workflowCheck(root string) doctorCheck {
	const name = "CI workflow"
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(workflowFile))); err != nil {
		return doctorCheck{mark: markWarn, name: name, text: workflowFile + " is missing", fixes: []string{"bot-sessions add-ci"}}
	}
	return doctorCheck{mark: markOK, name: name, text: workflowFile + " exists"}
}

// hookCheck warns when the pre-commit hook lacks the bot-sessions block or
// Git skips the hook. A missing hook lacks the block too.
func hookCheck(root string) doctorCheck {
	const name = "pre-commit hook"
	warn := func(text, fix string) doctorCheck {
		c := doctorCheck{mark: markWarn, name: name, text: text}
		if fix != "" {
			c.fixes = []string{fix}
		}
		return c
	}
	dir, err := hooksDir(root)
	if err != nil {
		return warn(err.Error(), "")
	}
	path := filepath.Join(dir, "pre-commit")
	shown := displayPath(root, path)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return warn(shown+" lacks bot-sessions check", "bot-sessions add-hook")
	}
	if err != nil {
		return warn(err.Error(), "")
	}
	_, why, fix, err := skippedHook(root, path)
	switch {
	case err != nil:
		return warn(err.Error(), "")
	case why != "":
		return warn(why, fix)
	}
	text := string(data)
	if strings.Contains(text, hookBegin) {
		return doctorCheck{mark: markOK, name: name, text: shown + " runs bot-sessions check"}
	}
	shebang, _, _ := strings.Cut(text, "\n")
	if !isShellShebang(strings.TrimSuffix(shebang, "\r")) {
		return warn(shown+" lacks bot-sessions check and is not a sh script; add this line to it by hand", hookCommand())
	}
	return warn(shown+" lacks bot-sessions check", "bot-sessions add-hook")
}

// githubCheck says whether the repository's .claude/settings.json holds the
// current GitHub check.
func githubCheck(root, agents string) doctorCheck {
	const name = "GitHub check"
	sync := func(msg string) doctorCheck {
		return failed(name, "", problem{msg: msg, fix: "bot-sessions sync"})
	}
	if _, err := findRulesBlock(agents); err != nil {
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
	return doctorCheck{mark: markOK, name: name, text: where + " is current"}
}

// toolUsed says whether any command uses the tool.
func toolUsed(name string) bool {
	return slices.ContainsFunc(newRootCmd(io.Discard, io.Discard).Commands(), func(c *cobra.Command) bool {
		return slices.Contains(commandTools(c), name)
	})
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
