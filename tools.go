package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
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
	// minVersion is the oldest version bot-sessions works with. Without it,
	// any version passes.
	minVersion string
	// update maps an operating system to the command or page that updates
	// the tool, in the same form as fix.
	update map[string]string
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
		// rev-parse --path-format=absolute came in 2.31.0.
		minVersion: "2.31.0",
		update: map[string]string{
			"windows": "winget upgrade --id Git.Git -e --source winget",
			"darwin":  "brew upgrade git",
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
		// gh auth token came in 2.17.0.
		minVersion: "2.17.0",
		update: map[string]string{
			"windows": "winget upgrade --id GitHub.cli --source winget",
			"darwin":  "brew upgrade gh",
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
		// From 0.44.0, the hook that roborev init installs runs roborev
		// post-commit.
		minVersion: "0.44.0",
		update:     map[string]string{"linux": "roborev update"},
		status:     roborevStatus,
	},
	{
		name:        "claude",
		versionArgs: []string{"--version"},
		fix: map[string]string{
			"windows": `powershell -ExecutionPolicy ByPass -c "irm https://claude.ai/install.ps1 | iex"`,
			"darwin":  claudeInstall,
			"linux":   claudeInstall,
		},
		// The PreSkillShellCommand hook event came in 2.1.332.
		minVersion: "2.1.332",
		update:     map[string]string{"linux": "claude update"},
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

// fixFor returns this system's entry in a fix or update map, ending a
// message that the caller starts.
func fixFor(m map[string]string, verb string) string {
	fix, ok := m[goos]
	if !ok {
		fix = m["linux"]
	}
	if strings.HasPrefix(fix, "https://") {
		return "; see " + fix
	}
	return "; " + verb + " it with: " + fix
}

func (t tool) missing() string {
	return t.name + " is not installed" + fixFor(t.fix, "install")
}

var versionPattern = regexp.MustCompile(`\d+(\.\d+)+`)

// parseVersion reads the first dotted number in a tool's version output.
func parseVersion(out string) ([]int, bool) {
	match := versionPattern.FindString(out)
	if match == "" {
		return nil, false
	}
	var parts []int
	for _, p := range strings.Split(match, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, false
		}
		parts = append(parts, n)
	}
	return parts, true
}

// versionAtLeast compares one part at a time. A missing part counts as 0.
func versionAtLeast(have, want []int) bool {
	for i := range max(len(have), len(want)) {
		var h, w int
		if i < len(have) {
			h = have[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if h != w {
			return h > w
		}
	}
	return true
}

// versionCheck runs the tool's version command. It returns the output's
// first line, and a problem when the version is unreadable or older than
// minVersion.
func (t tool) versionCheck() (string, string) {
	out, err := runTool(t.name, t.versionArgs...)
	first, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	first = strings.TrimSpace(first)
	command := t.name + " " + strings.Join(t.versionArgs, " ")
	if err != nil && first == "" {
		return "", fmt.Sprintf("%s failed: %v", command, err)
	}
	have, ok := parseVersion(first)
	if !ok {
		return first, fmt.Sprintf("%s printed %q, which lacks a version number", command, strings.TrimSpace(out))
	}
	want, _ := parseVersion(t.minVersion)
	if !versionAtLeast(have, want) {
		return first, fmt.Sprintf("%s %s is older than %s, the oldest version bot-sessions works with%s",
			t.name, versionPattern.FindString(first), t.minVersion, fixFor(t.update, "update"))
	}
	return first, ""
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
		} else if t.minVersion != "" {
			_, problem = t.versionCheck()
		}
		// An old tool can lack the commands that status runs.
		if problem == "" && t.status != nil {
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
