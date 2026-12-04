package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// tool is a program bot-sessions runs but doesn't ship.
type tool struct {
	name string
	// versionArgs print the version. Without them, doctor runs nothing.
	versionArgs []string
	// fix maps an operating system to the command that installs the tool.
	// A URL is a page to read instead. Other systems use the linux entry.
	fix map[string]string
	// system limits the tool to one operating system, or to every other
	// operating system when it starts with !.
	system string
	// status checks an installed tool's setup. It returns a short status for
	// doctor, or a problem.
	status func() (string, string)
}

const (
	roborevInstall = `curl -fsSL https://roborev.io/install.sh | bash`
	claudeInstall  = `curl -fsSL https://claude.ai/install.sh | bash`
)

var tools = []tool{
	{
		name:        "git",
		versionArgs: []string{"--version"},
		fix: map[string]string{
			"windows": "winget install --id Git.Git -e --source winget",
			"darwin":  "brew install git",
			"linux":   "https://git-scm.com/install/linux",
		},
	},
	{
		name:        "gh",
		versionArgs: []string{"--version"},
		fix: map[string]string{
			"windows": "winget install --id GitHub.cli --source winget",
			"darwin":  "brew install gh",
			"linux":   "https://github.com/cli/cli/blob/trunk/docs/install_linux.md",
		},
		status: ghStatus,
	},
	{
		name:        "roborev",
		versionArgs: []string{"version"},
		fix: map[string]string{
			"windows": `powershell -ExecutionPolicy ByPass -c "irm https://roborev.io/install.ps1 | iex"`,
			"darwin":  roborevInstall,
			"linux":   roborevInstall,
		},
		status: roborevStatus,
	},
	{
		name:        "claude",
		versionArgs: []string{"--version"},
		fix: map[string]string{
			"windows": `powershell -ExecutionPolicy ByPass -c "irm https://claude.ai/install.ps1 | iex"`,
			"darwin":  claudeInstall,
			"linux":   claudeInstall,
		},
	},
	{
		// wt --version opens a window, so doctor doesn't run it.
		name:   "wt",
		fix:    map[string]string{"windows": "winget install --id Microsoft.WindowsTerminal -e"},
		system: "windows",
	},
	{
		name:        "tmux",
		versionArgs: []string{"-V"},
		fix: map[string]string{
			"darwin": "brew install tmux",
			"linux":  "https://github.com/tmux/tmux/wiki/Installing",
		},
		system: "!windows",
	},
}

// These are variables so tests can fake the tools.
var (
	lookPath = exec.LookPath
	runTool  = func(name string, args ...string) (string, error) {
		out, err := exec.Command(name, args...).Output()
		return string(out), err
	}
)

func (t tool) onThisSystem() bool {
	if not, ok := strings.CutPrefix(t.system, "!"); ok {
		return goos != not
	}
	return t.system == "" || goos == t.system
}

func (t tool) missing() string {
	fix, ok := t.fix[goos]
	if !ok {
		fix = t.fix["linux"]
	}
	if strings.HasPrefix(fix, "https://") {
		return t.name + " is not installed; see " + fix
	}
	return t.name + " is not installed; install it with: " + fix
}

// toolsFor returns the tools that the named command uses on this system.
func toolsFor(name string) []tool {
	var names []string
	for _, c := range commands {
		if c.name == name {
			names = c.tools
		}
	}
	var found []tool
	for _, t := range tools {
		for _, n := range names {
			if t.name == n && t.onThisSystem() {
				found = append(found, t)
			}
		}
	}
	return found
}

// preflight prints one line per problem with the tools that the named
// command uses. It returns false when there is any problem.
func preflight(name string, stderr io.Writer) bool {
	ok := true
	for _, t := range toolsFor(name) {
		problem := ""
		if _, err := lookPath(t.name); err != nil {
			problem = t.missing()
		} else if t.status != nil {
			_, problem = t.status()
		}
		if problem != "" {
			fmt.Fprintf(stderr, "bot-sessions %s: %s\n", name, problem)
			ok = false
		}
	}
	return ok
}

// ghStatus uses gh auth token because it needs no network. The token is
// never printed.
func ghStatus() (string, string) {
	if _, err := runTool("gh", "auth", "token"); err != nil {
		return "", "gh is signed out; run: gh auth login"
	}
	return "signed in", ""
}

// roborevStatus looks for roborev's post-commit hook. Outside a Git
// repository there is nothing to review, and the command reports that
// itself.
func roborevStatus() (string, string) {
	// The git line already gives the fix.
	if _, err := lookPath("git"); err != nil {
		return "repository not checked because git is not installed", ""
	}
	// --git-path follows core.hooksPath and finds the shared hooks from a
	// worktree. Its path is relative to the working directory.
	out, err := exec.Command("git", "rev-parse", "--git-path", "hooks").Output()
	if err != nil {
		return "outside a Git repository", ""
	}
	hook, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(out)), "post-commit"))
	if err != nil || !strings.Contains(string(hook), "roborev") {
		return "", "roborev does not review this repository; run: roborev init"
	}
	return "reviews this repository", ""
}
