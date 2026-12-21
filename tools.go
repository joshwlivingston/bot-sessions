package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/codex"
	"github.com/joshwlivingston/bot-sessions/internal/runner"

	// main.go's version variable holds the build's own version.
	vers "github.com/joshwlivingston/bot-sessions/internal/version"
)

// tool is a program bot-sessions runs but doesn't ship.
type tool struct {
	name string
	// versionArgs are the arguments that the tool's adapter passes to its
	// version command, as messages show them. Without them, doctor runs
	// nothing.
	versionArgs []string
	// fix maps an operating system to the command that installs the tool.
	// A URL is a page to read instead. Other systems use the linux entry.
	fix map[string]string
	// minVersion is the oldest version bot-sessions works with. Without it,
	// any version passes.
	minVersion string
	// update maps an operating system to the command or page that updates
	// the tool, in fix's form.
	update map[string]string
	// system limits the tool to one operating system, or to every other
	// operating system when it starts with !.
	system string
	// status checks an installed tool's setup. It returns a short status for
	// doctor, or a problem.
	status func(e *env) (string, problem)
}

// problem is a check that failed. fix is a command to run or a page to read,
// without other words, so doctor can print it on its own line.
type problem struct {
	msg string
	fix string
	// verb names what fix does in String, such as install or update. The
	// verb run prints the fix after "run:".
	verb string
}

func (p problem) isZero() bool { return p.msg == "" }

// String returns the problem and its fix as one sentence.
func (p problem) String() string {
	switch {
	case p.fix == "":
		return p.msg
	case strings.HasPrefix(p.fix, "https://"):
		return p.msg + "; see " + p.fix
	case p.verb == "run":
		return p.msg + "; run: " + p.fix
	}
	return p.msg + "; " + p.verb + " it with: " + p.fix
}

const (
	roborevInstall = `curl -fsSL https://roborev.io/install.sh | bash`
	claudeInstall  = `curl -fsSL https://claude.ai/install.sh | bash`
)

const codexInstall = "https://developers.openai.com/codex/cli/"

var codexTool = tool{name: codex.Program, versionArgs: []string{"--version"}, minVersion: "0.173.0", fix: map[string]string{"linux": codexInstall}, update: map[string]string{"linux": codexInstall}}

func (e *env) requireProviders(names ...string) error {
	var problems []error
	for i, name := range names {
		if slices.Contains(names[:i], name) {
			continue
		}
		a, err := agentIn(agentList(e.claude), name)
		if err != nil {
			return err
		}
		if err := a.ValidateArgs(e.extra); err != nil {
			return err
		}
		t := codexTool
		if name == claude.Program {
			t = e.toolsNamed(claude.Program)[0]
		}
		if _, err := e.lookPath(name); err != nil {
			problems = append(problems, errors.New(t.missing(e).String()))
			continue
		}
		if _, p := t.versionCheck(e); !p.isZero() {
			problems = append(problems, errors.New(p.String()))
		}
	}
	return errors.Join(problems...)
}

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
		status: (*env).ghStatus,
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
		status:     (*env).roborevStatus,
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

// defaultToolVersion runs the named tool's version command through its
// adapter.
func defaultToolVersion(e *env, name string) (vers.Info, error) {
	switch name {
	case "git":
		return e.git.Version()
	case "gh":
		return e.gh.Version()
	case "roborev":
		return e.roborev.Version()
	case codex.Program:
		return codex.Version()
	case claude.Program:
		return e.claude.Version()
	case "tmux":
		out, err := runner.Tmux(context.Background(), "-V").Output()
		return vers.Parse(string(out)), err
	}
	return vers.Info{}, fmt.Errorf("bot-sessions runs no version command for %s", name)
}

// defaultGhAuth runs gh auth token, which fails when gh is signed out.
func defaultGhAuth(e *env) error {
	_, err := e.gh.Output(e.dir, nil, "auth", "token")
	return err
}

func (t tool) onThisSystem(e *env) bool {
	if not, ok := strings.CutPrefix(t.system, "!"); ok {
		return e.goos != not
	}
	return t.system == "" || e.goos == t.system
}

// fixFor returns this system's entry in a fix or update map.
func (e *env) fixFor(m map[string]string) string {
	if fix, ok := m[e.goos]; ok {
		return fix
	}
	return m["linux"]
}

func (t tool) missing(e *env) problem {
	return problem{msg: t.name + " is not installed", fix: e.fixFor(t.fix), verb: "install"}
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

// versionCheck runs the tool's version command. It returns the version
// output, and a problem when the version is unreadable or older than
// minVersion.
func (t tool) versionCheck(e *env) (vers.Info, problem) {
	info, err := e.toolVersion(e, t.name)
	command := t.name + " " + strings.Join(t.versionArgs, " ")
	if err != nil && info.Line == "" {
		return vers.Info{}, problem{msg: fmt.Sprintf("%s failed: %v", command, err), fix: e.fixFor(t.update), verb: "update"}
	}
	if info.Number == "" {
		return info, problem{
			msg:  fmt.Sprintf("%s printed %q, which lacks a version number", command, info.Output),
			fix:  e.fixFor(t.update),
			verb: "update",
		}
	}
	if !versionAtLeast(info.Parts, vers.Parse(t.minVersion).Parts) {
		return info, problem{
			msg: fmt.Sprintf("%s %s is older than %s, the oldest version bot-sessions works with",
				t.name, info.Number, t.minVersion),
			fix:  e.fixFor(t.update),
			verb: "update",
		}
	}
	return info, problem{}
}

// toolsFor returns the tools that the named command uses on this system.
func (e *env) toolsFor(name string) []tool {
	return e.toolsNamed(commandTools(findCommand(name))...)
}

// toolsNamed returns the tools with these names that run on this system.
func (e *env) toolsNamed(names ...string) []tool {
	var found []tool
	for _, t := range tools {
		for _, n := range names {
			if t.name == n && t.onThisSystem(e) {
				found = append(found, t)
			}
		}
	}
	return found
}

// preflight prints one line per problem with the tools that the named
// command uses. It returns false when there is any problem.
func (e *env) preflight(name string, stderr io.Writer) bool {
	return e.checkTools(name, e.toolsFor(name), stderr)
}

// checkTools prints one line per problem with each tool, after the named
// command. It returns false when there is any problem.
func (e *env) checkTools(name string, found []tool, stderr io.Writer) bool {
	ok := true
	for _, t := range found {
		var p problem
		if _, err := e.lookPath(t.name); err != nil {
			p = t.missing(e)
		} else if t.minVersion != "" {
			_, p = t.versionCheck(e)
		}
		// An old tool can lack the commands that status runs.
		if p.isZero() && t.status != nil {
			_, p = t.status(e)
		}
		if !p.isZero() {
			fmt.Fprintf(stderr, "bot-sessions %s: %s\n", name, p)
			ok = false
		}
	}
	return ok
}

// ghStatus uses gh auth token because it works offline. The token is
// never printed.
func (e *env) ghStatus() (string, problem) {
	if err := e.ghAuth(e); err != nil {
		return "", problem{msg: "gh is signed out", fix: "gh auth login", verb: "run"}
	}
	return "signed in", problem{}
}

// roborevStatus looks for roborev's post-commit hook. Outside a Git
// repository there is nothing to review, and the command reports that
// itself.
func (e *env) roborevStatus() (string, problem) {
	// The git line already names the fix.
	if _, err := e.lookPath("git"); err != nil {
		return "repository not checked because git is not installed", problem{}
	}
	// Outside a work tree, as in a bare repository or a .git folder, there
	// is nothing to review.
	root, err := e.git.Root(e.dir)
	if err != nil {
		return "outside a Git repository", problem{}
	}
	root = filepath.FromSlash(root)
	// --git-path follows core.hooksPath and finds the shared hooks from a
	// worktree. Its path is relative to e.dir.
	hooks, err := e.git.Output(e.dir, "rev-parse", "--git-path", "hooks")
	if err != nil {
		return "outside a Git repository", problem{}
	}
	hook, err := os.ReadFile(filepath.Join(e.path(hooks), "post-commit"))
	if err != nil || !strings.Contains(string(hook), "roborev") {
		return "", problem{msg: "roborev does not review " + root, fix: "roborev init", verb: "run"}
	}
	return "reviews " + root, problem{}
}
