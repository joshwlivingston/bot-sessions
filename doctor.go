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

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/spf13/cobra"
)

func newDoctorCmd(e *env) *cobra.Command {
	const summary = "check the tools that bot-sessions needs, and how to fix them"
	return &cobra.Command{
		Use:   "doctor",
		Short: summary,
		Long:  summary + "\n\n" + tokenHelp,
		RunE:  runE(e.runDoctor),
	}
}

// tokenHelp describes the recommended GitHub tokens for bot-sessions and
// its sessions.
const tokenHelp = `Recommended GitHub tokens:

A session runs gh and git with the token in GH_TOKEN, from the environment that starts bot-sessions, or with the gh login when GH_TOKEN is unset. Give the session a read-only token in GH_TOKEN, and GitHub refuses each write that the session tries. Run gh auth setup-git, and the session's git uses the same token. Remotes use HTTPS, because git over SSH signs in with an SSH key instead of a token.

bot-sessions runs its own gh commands, and its git commands that reach github.com over HTTPS, with the token in ` + gh.TokenEnv + `. When ` + gh.TokenEnv + ` is unset, bot-sessions uses the session's credentials, and a read-only GH_TOKEN makes its writes fail. Give the token in ` + gh.TokenEnv + ` read and write access to contents, issues, pull requests and workflows on the upstream repository and on the repository that bot-sessions pushes branches to. A session's own commands keep the session's token.

An agent that runs as the same OS user as bot-sessions can read ` + gh.TokenEnv + `. The machine's security configuration, such as a separate OS user for the agent, keeps the token from such an agent.`

func (e *env) runDoctor(args []string, stdout, stderr io.Writer) int {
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
		if t.onThisSystem(e) && toolUsed(t.name) {
			report(e.toolCheck(t))
		}
	}
	report(e.tokenCheck())
	if c, ok := e.optInCheck(); ok {
		report(c)
	}
	if c, ok := e.binariesCheck(); ok {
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

// tokenCheck reports whether gh.TokenEnv is set. bot-sessions passes the
// token to git only for github.com over HTTPS, so it warns when the variable
// is set and the upstream, origin or fork remote reaches github.com over SSH,
// which signs in with an SSH key.
func (e *env) tokenCheck() doctorCheck {
	const name = "token"
	if os.Getenv(gh.TokenEnv) == "" {
		return doctorCheck{mark: markOK, name: name, text: gh.TokenEnv + " is unset, and bot-sessions uses the session's credentials"}
	}
	c := doctorCheck{mark: markOK, name: name, text: gh.TokenEnv + " is set, and bot-sessions uses it for gh, and for git with github.com over HTTPS"}
	if _, err := e.lookPath("git"); err != nil {
		return c
	}
	var ssh []string
	for _, remote := range []string{"upstream", "origin", "fork"} {
		_, _, isSSH, err := e.git.ReadRemote(e.dir, remote)
		if err != nil || !isSSH {
			continue
		}
		// An SSH config alias, such as github-work, can name github.com.
		host, nwo, err := e.remoteGitHubRepo(e.dir, remote)
		if err != nil || host != "github.com" {
			continue
		}
		ssh = append(ssh, remote)
		c.fixes = append(c.fixes, "git remote set-url "+remote+" https://github.com/"+nwo+".git")
	}
	if len(ssh) > 0 {
		c.mark = markWarn
		remotes := ssh[0] + " remote"
		if len(ssh) > 1 {
			remotes = strings.Join(ssh[:len(ssh)-1], ", ") + " and " + ssh[len(ssh)-1] + " remotes"
		}
		c.text = gh.TokenEnv + " is set, but git signs in to the " + remotes + " with an SSH key instead of the token"
	}
	return c
}

// optInCheck warns when the repository's .claude/settings.json lacks the
// current opt-in hooks. It reports false outside a Git repository, and
// when git is missing, because the git line already names the fix.
func (e *env) optInCheck() (doctorCheck, bool) {
	const name = "opt-in"
	if _, err := e.lookPath("git"); err != nil {
		return doctorCheck{}, false
	}
	root, err := e.git.Root(e.dir)
	if err != nil {
		return doctorCheck{}, false
	}
	root = filepath.FromSlash(root)
	where := claude.SettingsFile + " in " + root
	warn := func(text string) (doctorCheck, bool) {
		return doctorCheck{mark: markWarn, name: name, text: text, fixes: []string{"bot-sessions opt-in"}}, true
	}
	old, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(claude.SettingsFile)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return doctorCheck{mark: markWarn, name: name, text: fmt.Sprintf("%v", err)}, true
	}
	switch _, changed, err := claude.MergeProjectSettings(old, optInHooks(), isManagedHandler); {
	case err != nil:
		return doctorCheck{mark: markWarn, name: name, text: fmt.Sprintf("%v; fix the file in %s", err, root)}, true
	case !hasManagedHooks(root):
		return warn("bot-sessions hooks not found in " + where)
	case changed:
		return warn(where + " has outdated or partial hooks")
	}
	return doctorCheck{mark: markOK, name: name, text: where + " is current"}, true
}

// binariesCheck warns when PATH holds several bot-sessions binaries. A
// binary after the first never runs, so each fix removes one of those.
func (e *env) binariesCheck() (doctorCheck, bool) {
	paths := e.pathBinaries("bot-sessions")
	if len(paths) < 2 {
		return doctorCheck{}, false
	}
	c := doctorCheck{
		mark: markWarn,
		name: "bot-sessions",
		text: fmt.Sprintf("%d binaries on PATH, and %s runs", len(paths), paths[0]),
	}
	for _, p := range paths[1:] {
		c.fixes = append(c.fixes, e.removeCommand(p))
	}
	return c, true
}

// removeCommand returns the shell command that deletes path: PowerShell on
// Windows and sh elsewhere. The path is single-quoted, so neither shell
// expands anything in it.
func (e *env) removeCommand(path string) string {
	if e.goos == "windows" {
		return "Remove-Item '" + strings.ReplaceAll(path, "'", "''") + "'"
	}
	return "rm '" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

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

func toolUsed(name string) bool {
	return slices.ContainsFunc(allCommands(newRootCmd(&env{}, io.Discard, io.Discard)), func(c *cobra.Command) bool {
		return slices.Contains(commandTools(c), name)
	})
}

func (e *env) toolCheck(t tool) doctorCheck {
	if _, err := e.lookPath(t.name); err != nil {
		return failed(t.name, "", t.missing(e))
	}
	version := "installed"
	if t.minVersion != "" {
		info, p := t.versionCheck(e)
		if !p.isZero() {
			if info.Number != "" {
				return failed(t.name, info.Line+"; ", p)
			}
			return failed(t.name, "", p)
		}
		version = info.Line
	} else if t.versionArgs != nil {
		if info, err := e.toolVersion(e, t.name); err == nil && info.Line != "" {
			version = info.Line
		}
	}
	if t.status == nil {
		return doctorCheck{mark: markOK, name: t.name, text: version}
	}
	status, p := t.status(e)
	if !p.isZero() {
		return failed(t.name, version+"; ", p)
	}
	return doctorCheck{mark: markOK, name: t.name, text: version + ", " + status}
}
