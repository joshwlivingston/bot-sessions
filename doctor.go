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

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/codex"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/spf13/cobra"
)

func newDoctorCmd(e *env) *cobra.Command {
	const summary = "check the tools that bot-sessions needs, and how to fix them"
	var name string
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: summary,
		Long:  summary + "\n\n" + tokenHelp,
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runDoctor(name, args, stdout, stderr)
		}),
		Annotations: withoutApproval(nil),
	}
	cmd.Flags().StringVar(&name, "agent", "", "check only this agent: claude or codex (default claude, or codex when claude is missing and codex is on PATH)")
	return cmd
}

// tokenHelp describes the recommended GitHub tokens for bot-sessions and
// its sessions.
const tokenHelp = `Recommended GitHub tokens:

A session runs gh and git with the token in GH_TOKEN, from the environment that starts bot-sessions, or with the gh login when GH_TOKEN is unset. Give the session a read-only token in GH_TOKEN, and GitHub refuses each write that the session tries. Run gh auth setup-git, and the session's git uses the same token. Remotes use HTTPS, because git over SSH signs in with an SSH key instead of a token.

bot-sessions runs its own gh commands, and its git commands that reach github.com over HTTPS, with the token in ` + gh.TokenEnv + `. When ` + gh.TokenEnv + ` is unset, bot-sessions uses the session's credentials, and a read-only GH_TOKEN makes its writes fail. Give the token in ` + gh.TokenEnv + ` read and write access to contents, issues, pull requests and workflows on the upstream repository and on the repository that bot-sessions pushes branches to. A session's own commands keep the session's token. bot-sessions doctor checks each token's access with requests that GitHub rejects without changing anything.

An agent that runs as the same OS user as bot-sessions can read ` + gh.TokenEnv + `. The machine's security configuration, such as a separate OS user for the agent, keeps the token from such an agent.`

func (e *env) runDoctor(name string, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions doctor: unexpected argument %q\n", args[0])
		return 2
	}
	a := e.doctorAgent()
	if name != "" {
		var err error
		if a, err = agentIn(agentList(e.claude), name); err != nil {
			fmt.Fprintf(stderr, "bot-sessions doctor: unknown agent %q; choose %s\n", name, strings.Join(agentNames(), " or "))
			return 2
		}
	}
	e.printRepository(stdout)
	code := 0
	report := func(c doctorCheck) {
		fmt.Fprintf(stdout, "%-4s %s: %s\n", c.mark, c.name, c.text)
		for _, fix := range c.fixes {
			fmt.Fprintln(stdout, "     -> "+strings.ReplaceAll(fix, "\n", "\n        "))
		}
		if c.mark == markFail {
			code = 1
		}
	}
	for _, t := range tools {
		if t.name == defaultAgent {
			c := e.toolCheck(agentTool(a))
			report(c)
			if a.Name() == codex.Program && c.mark == markOK {
				if c, ok := e.codexHooksCheck(); ok {
					report(c)
					if c, ok := e.codexSandboxCheck(); ok {
						report(c)
					}
				}
				if c, ok := e.codexDaemon(e); ok {
					report(c)
				}
			}
		} else if t.onThisSystem(e) && toolUsed(t.name) {
			report(e.toolCheck(t))
		}
	}
	report(e.tokenCheck())
	repos := e.doctorRepos()
	if len(repos) > 0 {
		report(e.sessionTokenCheck(repos))
		if os.Getenv(gh.TokenEnv) != "" {
			report(e.botTokenCheck(repos))
		}
	}
	if c, ok := e.optInCheck(a); ok {
		report(c)
	}
	for _, c := range e.autoChecks() {
		report(c)
	}
	for _, c := range e.defaultsChecks() {
		report(c)
	}
	for _, c := range e.copyChecks() {
		report(c)
	}
	if c, ok := e.binariesCheck(); ok {
		report(c)
	}
	return code
}

// printRepository names the Git repository that doctor checks, and the
// working folder when it sits below the repository's root, because a folder
// inside another repository reads as adopted otherwise. It prints nothing
// outside a Git repository or without git.
func (e *env) printRepository(w io.Writer) {
	if _, err := e.lookPath("git"); err != nil {
		return
	}
	root, err := e.git.Root(e.dir)
	if err != nil {
		return
	}
	root = filepath.FromSlash(root)
	fmt.Fprintf(w, "repository: %s\n", root)
	if e.belowRoot() {
		fmt.Fprintf(w, "folder: %s\n", e.dir)
	}
}

// belowRoot reports whether the working folder sits below its repository's
// root. git answers instead of a path comparison, because git resolves
// symlinks and short names in the root that the working folder may keep.
func (e *env) belowRoot() bool {
	prefix, err := e.git.Output(e.dir, "rev-parse", "--show-prefix")
	return err == nil && prefix != ""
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

// githubRepo is a repository on a GitHub host, as OWNER/NAME.
type githubRepo struct{ host, nwo string }

// name is the repository's name in doctor's output: OWNER/NAME on
// github.com, and HOST/OWNER/NAME on another host.
func (r githubRepo) name() string {
	if r.host == "github.com" {
		return r.nwo
	}
	return r.host + "/" + r.nwo
}

// doctorRepos returns the upstream repository and the push repository, or
// one repository when both remotes name it. It returns nil outside a Git
// repository, when git or gh is missing, and when the upstream remote lacks
// a GitHub repository.
func (e *env) doctorRepos() []githubRepo {
	for _, tool := range []string{"git", "gh"} {
		if _, err := e.lookPath(tool); err != nil {
			return nil
		}
	}
	root, err := e.git.Root(e.dir)
	if err != nil {
		return nil
	}
	var repos []githubRepo
	for i, remote := range []string{e.upstreamRemote(root), e.pushRemote(root)} {
		host, repo, err := e.ghRepo(e, root, remote)
		if err != nil {
			if i == 0 {
				return nil
			}
			continue
		}
		r := githubRepo{host, strings.TrimPrefix(repo, host+"/")}
		if !slices.Contains(repos, r) {
			repos = append(repos, r)
		}
	}
	return repos
}

// sessionTokenSource names where gh finds the session's token for host, in
// gh's own order. gh reads GH_TOKEN for github.com and its GHE.com hosts,
// and GH_ENTERPRISE_TOKEN for a GitHub Enterprise Server.
func sessionTokenSource(host string) string {
	vars := []string{"GH_TOKEN", "GITHUB_TOKEN"}
	if host != "github.com" && host != "github.localhost" && !strings.HasSuffix(host, ".ghe.com") {
		vars = []string{"GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"}
	}
	for _, v := range vars {
		if os.Getenv(v) != "" {
			return v
		}
	}
	return "the gh login"
}

// sessionTokenCheck warns when the session's token can write to one of
// repos, and names each write access area, such as issues, that it has on
// each repository. The recommended session token is read-only.
func (e *env) sessionTokenCheck(repos []githubRepo) doctorCheck {
	const name = "session token"
	// Each source keeps its groups, and the repositories it can't write to,
	// in the order of repos. A group, such as "write access to issues", holds
	// the repositories with the same write access areas, so the line names
	// each area list once.
	var sources []string
	groups, readOnly := map[string][]string{}, map[string][]string{}
	groupRepos := map[string]map[string][]string{}
	var unread string
	for _, r := range repos {
		source := sessionTokenSource(r.host)
		if !slices.Contains(sources, source) {
			sources = append(sources, source)
		}
		access := readAccess(e, true, r.host, r.nwo, writeAccesses)
		switch {
		case len(access.has) > 0:
			var areas []string
			for _, a := range access.has {
				areas = append(areas, a.area)
			}
			group := "write access to " + joinList(areas, "and")
			if groupRepos[source] == nil {
				groupRepos[source] = map[string][]string{}
			}
			if _, ok := groupRepos[source][group]; !ok {
				groups[source] = append(groups[source], group)
			}
			groupRepos[source][group] = append(groupRepos[source][group], r.name())
		case access.unread != "":
			if unread == "" {
				unread = "can't read the access of " + source + ": " + access.unread
			}
		default:
			readOnly[source] = append(readOnly[source], r.name())
		}
	}
	var parts []string
	for _, source := range sources {
		var phrases []string
		for _, group := range groups[source] {
			phrases = append(phrases, group+" on "+joinList(groupRepos[source][group], "and"))
		}
		if len(phrases) > 0 {
			parts = append(parts, source+" has "+strings.Join(phrases, ", and "))
		}
	}
	if len(parts) > 0 {
		return doctorCheck{mark: markWarn, name: name, text: strings.Join(parts, "; "), fixes: []string{"bot-sessions doctor -h"}}
	}
	if unread != "" {
		return doctorCheck{mark: markWarn, name: name, text: unread}
	}
	for _, source := range sources {
		parts = append(parts, source+" can't write to "+joinList(readOnly[source], "or"))
	}
	return doctorCheck{mark: markOK, name: name, text: strings.Join(parts, "; ")}
}

// botTokenCheck fails when gh.TokenEnv lacks an access that bot-sessions
// needs on one of repos.
func (e *env) botTokenCheck(repos []githubRepo) doctorCheck {
	const name = "bot token"
	accesses := append(slices.Clone(readAccesses), writeAccesses...)
	var missing, names []string
	var unread string
	for _, r := range repos {
		names = append(names, r.name())
		access := readAccess(e, false, r.host, r.nwo, accesses)
		if unread == "" && access.unread != "" {
			unread = access.unread
		}
		if lacks := lackedAccess(access.lacks); lacks != "" {
			missing = append(missing, lacks+" on "+r.name())
		}
	}
	switch {
	case len(missing) > 0:
		return doctorCheck{mark: markFail, name: name, text: gh.TokenEnv + " lacks " + strings.Join(missing, "; "), fixes: []string{"bot-sessions doctor -h"}}
	case unread != "":
		return doctorCheck{mark: markWarn, name: name, text: "can't read the access of " + gh.TokenEnv + ": " + unread}
	}
	return doctorCheck{mark: markOK, name: name, text: gh.TokenEnv + " has read and write access to contents, issues and pull requests, and write access to workflows, on " + joinList(names, "and")}
}

// lackedAccess describes lacks as the ok line does, with each area under
// the levels it lacks: read and write access to issues, and write access to
// workflows. A list of two or more groups ends in a comma.
func lackedAccess(lacks []access) string {
	var areas []string
	levels := map[string][]string{}
	for _, a := range lacks {
		if !slices.Contains(areas, a.area) {
			areas = append(areas, a.area)
		}
		levels[a.area] = append(levels[a.area], a.level)
	}
	var phrases []string
	groups := map[string][]string{}
	for _, area := range areas {
		phrase := joinList(levels[area], "and") + " access to"
		if !slices.Contains(phrases, phrase) {
			phrases = append(phrases, phrase)
		}
		groups[phrase] = append(groups[phrase], area)
	}
	var parts []string
	for _, phrase := range phrases {
		parts = append(parts, phrase+" "+joinList(groups[phrase], "and"))
	}
	text := strings.Join(parts, ", and ")
	if len(parts) > 1 {
		text += ","
	}
	return text
}

// joinList joins items as a sentence does: a, b and c.
func joinList(items []string, conj string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " " + conj + " " + items[len(items)-1]
}

// doctorAgent is the agent that doctor checks without --agent: the default
// agent, or the first other agent on PATH when the default agent is
// missing.
func (e *env) doctorAgent() agent.Agent {
	list := agentList(e.claude)
	if _, err := e.lookPath(list[0].Name()); err != nil {
		for _, a := range list[1:] {
			if _, err := e.lookPath(a.Name()); err == nil {
				return a
			}
		}
	}
	return list[0]
}

// codexHooksCheck fails when Codex can't load or trust a hook that a
// session needs, and warns when Codex skips the repository's bot-sessions
// hooks. It reports false outside a Git repository, and when git is
// missing, because the session's rules come from the repository.
func (e *env) codexHooksCheck() (doctorCheck, bool) {
	const name = "codex hooks"
	if _, err := e.lookPath("git"); err != nil {
		return doctorCheck{}, false
	}
	root, err := e.git.Root(e.dir)
	if err != nil {
		return doctorCheck{}, false
	}
	problems, untrusted, err := e.codexHooks(e, filepath.FromSlash(root))
	switch {
	case err != nil:
		return doctorCheck{mark: markFail, name: name, text: "can't check the hooks: " + err.Error()}, true
	case len(problems) > 0:
		return doctorCheck{mark: markFail, name: name, text: "Codex can't start a bot-sessions session with its hooks", fixes: problems}, true
	case len(untrusted) > 0:
		return doctorCheck{mark: markWarn, name: name, text: "Codex skips the repository's bot-sessions hooks", fixes: untrusted}, true
	}
	return doctorCheck{mark: markOK, name: name, text: "each session hook loads and has trust"}, true
}

// defaultCodexHooks runs codex.CheckHooks with the session's rules from the
// repository at root.
func defaultCodexHooks(e *env, root string) (problems, untrusted []string, err error) {
	self, err := e.selfPath()
	if err != nil {
		return nil, nil, err
	}
	rules, err := e.sessionRules(root)
	if err != nil {
		return nil, nil, err
	}
	problems, untrusted = codex.CheckHooks(root, self, rules, rulesCalls(), managedCalls)
	return problems, untrusted, nil
}

// codexSandboxCheck fails when Codex's settings keep a session in the
// repository from saving its drafts, with the cause and fix that the
// session's error shows. It reports false outside a Git repository, as
// codexHooksCheck does.
func (e *env) codexSandboxCheck() (doctorCheck, bool) {
	const name = "codex sandbox"
	root, err := e.git.Root(e.dir)
	if err != nil {
		return doctorCheck{}, false
	}
	folders, err := e.codexSandbox(e, filepath.FromSlash(root))
	var access *agent.AccessError
	switch {
	case errors.As(err, &access):
		return doctorCheck{mark: markFail, name: name, text: access.Cause, fixes: access.Details()}, true
	case err != nil:
		return doctorCheck{mark: markFail, name: name, text: "can't check the sandbox: " + err.Error()}, true
	}
	return doctorCheck{mark: markOK, name: name, text: "sessions can save their drafts in " + joinList(folders, "and")}, true
}

// defaultCodexSandbox runs codex.CheckSandbox for the repository at root
// with the draft folders of a draft session and, when it exists, of a plan,
// build or review session, and returns the folders that it tested. doctor
// creates no plan folder.
func defaultCodexSandbox(e *env, root string) ([]string, error) {
	worktree, err := e.mainWorktree(root)
	if err != nil {
		return nil, err
	}
	folders := draftFolders(worktree, "draft")
	if plans := draftFolders(worktree, "plan"); len(plans) > 0 {
		if info, err := os.Stat(plans[0]); err == nil && info.IsDir() {
			folders = append(folders, plans...)
		}
	}
	return codex.CheckSandbox(root, worktree, folders)
}

// codexDaemonCheck warns when Codex's background server runs a bot-sessions
// program other than the one on PATH. The server keeps the programs it
// started with until it restarts. It reports false when it can't tell.
func codexDaemonCheck(e *env) (doctorCheck, bool) {
	onPath := e.pathBinaries("bot-sessions")
	if len(onPath) == 0 {
		return doctorCheck{}, false
	}
	daemon, running, err := codex.Daemon()
	if err != nil || !running {
		return doctorCheck{}, false
	}
	procs, err := runner.Processes()
	if err != nil {
		return doctorCheck{}, false
	}
	stale := staleDaemonPrograms(procs, daemon, onPath[0])
	if len(stale) == 0 {
		return doctorCheck{}, false
	}
	return doctorCheck{
		mark:  markWarn,
		name:  "codex daemon",
		text:  fmt.Sprintf("Codex's background server runs %s, and PATH has %s", joinList(stale, "and"), onPath[0]),
		fixes: []string{codex.RestartDaemon},
	}, true
}

// staleDaemonPrograms returns each bot-sessions program that a descendant
// of the daemon program runs, when it is a different file from onPath or
// its file is gone. Linux marks a replaced or removed program with
// " (deleted)". On macOS and Windows, a program replaced at the same path
// counts as onPath. A parent counts only when it started no later than its
// child, because a PID can be reused.
func staleDaemonPrograms(procs []runner.Process, daemon, onPath string) []string {
	byPID := map[int]runner.Process{}
	for _, p := range procs {
		byPID[p.PID] = p
	}
	server, current := runner.Process{Name: daemon}, runner.Process{Name: onPath}
	underDaemon := func(p runner.Process) bool {
		for range 128 {
			parent, ok := byPID[p.Parent]
			if !ok || parent.PID == p.PID || parent.Start > p.Start {
				return false
			}
			if parent.SameProgram(server) {
				return true
			}
			p = parent
		}
		return false
	}
	var stale []string
	for _, p := range procs {
		live := runner.Process{Name: strings.TrimSuffix(p.Name, " (deleted)")}
		if live.Program() == "bot-sessions" && (live.Name != p.Name || !p.SameProgram(current)) && !slices.Contains(stale, p.Name) && underDaemon(p) {
			stale = append(stale, p.Name)
		}
	}
	slices.Sort(stale)
	return stale
}

// hookFile is the file in a repository where a's opt-in hooks live.
func hookFile(a agent.Agent) string {
	if a.Name() == codex.Program {
		return codex.HooksFile
	}
	return claude.SettingsFile
}

// optInCheck warns when the repository lacks a's current opt-in hooks. It
// reports false outside a Git repository, and when git is missing, because
// the git line already names the fix.
func (e *env) optInCheck(a agent.Agent) (doctorCheck, bool) {
	const name = "opt-in"
	if _, err := e.lookPath("git"); err != nil {
		return doctorCheck{}, false
	}
	root, err := e.git.Root(e.dir)
	if err != nil {
		return doctorCheck{}, false
	}
	root = filepath.FromSlash(root)
	where := hookFile(a)
	fix := "bot-sessions opt-in"
	if a.Name() != defaultAgent {
		fix += " --agent " + a.Name()
	}
	warn := func(text string) (doctorCheck, bool) {
		return doctorCheck{mark: markWarn, name: name, text: text, fixes: []string{fix}}, true
	}
	files, err := a.OptIn(root, rulesCalls(), managedCalls)
	switch {
	case errors.As(err, new(*fs.PathError)):
		return doctorCheck{mark: markWarn, name: name, text: fmt.Sprintf("%v", err)}, true
	case err != nil:
		return doctorCheck{mark: markWarn, name: name, text: fmt.Sprintf("%v; fix the file", err)}, true
	case !a.OptedIn(root, managedCalls):
		return warn("bot-sessions hooks not found in " + where)
	}
	var changed []string
	for _, f := range files {
		if f.Changed {
			changed = append(changed, f.Path)
		}
	}
	switch len(changed) {
	case 0:
	case 1:
		return warn(changed[0] + " is out of date")
	default:
		return warn(joinList(changed, "and") + " are out of date")
	}
	return doctorCheck{mark: markOK, name: name, text: where + " is current"}, true
}

// defaultsChecks fails once for each defaults file with an error, naming
// the file and each unknown step, reviewer, agent or effort, and passes once
// when every file that exists is valid.
func (e *env) defaultsChecks() []doctorCheck {
	root := ""
	if _, err := e.lookPath("git"); err == nil {
		root = e.defaultsRoot()
	}
	return fileChecks("defaults", e.defaultsFiles(root), func(path string, data []byte) error {
		_, err := parseDefaults(path, data)
		return err
	}, "no defaults file exists", "names only known steps, reviewers, agents and efforts", "name only known steps, reviewers, agents and efforts")
}

// fileChecks fails once for each file in paths that parse rejects, and
// passes once when every file that exists parses. none is the passing text
// when no file exists. The passing text otherwise names the files, followed
// by one for a single file or many for several, such as "lists only ..."
// and "list only ...".
func fileChecks(name string, paths []string, parse func(path string, data []byte) error, none, one, many string) []doctorCheck {
	var failures []doctorCheck
	var found []string
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			err = parse(path, data)
		}
		if err != nil {
			failures = append(failures, doctorCheck{mark: markFail, name: name, text: err.Error()})
			continue
		}
		found = append(found, path)
	}
	switch {
	case len(failures) > 0:
		return failures
	case len(found) == 0:
		return []doctorCheck{{mark: markOK, name: name, text: none}}
	case len(found) == 1:
		return []doctorCheck{{mark: markOK, name: name, text: found[0] + " " + one}}
	}
	return []doctorCheck{{mark: markOK, name: name, text: joinList(found, "and") + " " + many}}
}

// autoChecks fails once for each auto file with an error, and passes once
// when every auto file parses or none exists. A file with an error makes
// every command ask without saying why. It checks the user level, and inside
// a Git repository the repo level and each issue level in the main worktree.
func (e *env) autoChecks() []doctorCheck {
	const name = "auto"
	var paths []string
	if path, err := e.userAutoFile(); err == nil {
		paths = append(paths, path)
	}
	if _, err := e.lookPath("git"); err == nil {
		if root, err := e.startRoot(); err == nil {
			paths = append(paths, filepath.Join(root, ".bot-sessions", "auto"))
			plans := filepath.Join(root, filepath.FromSlash(planDir))
			entries, _ := os.ReadDir(plans)
			for _, entry := range entries {
				if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".auto") {
					paths = append(paths, filepath.Join(plans, entry.Name()))
				}
			}
		}
	}
	return fileChecks(name, paths, func(path string, data []byte) error {
		_, err := parseAuto(path, data)
		return err
	}, "no auto file exists", "lists only commands that approval asks about", "list only commands that approval asks about")
}

// binariesCheck warns when PATH holds several bot-sessions binaries and names
// the one that runs.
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
	return c, true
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
