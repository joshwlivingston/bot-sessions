package approval

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// goos is runtime.GOOS. Tests replace it to act as Windows.
var goos = runtime.GOOS

// Run makes Claude Code ask before a shell command runs a bot-sessions
// command that acts for the maintainer, and shows the full text that each
// such command sends. A session's own gh and git commands run on the
// session's token, which decides the writes that GitHub accepts. The
// permission prompt is the only approval, except for a command that the
// maintainer's auto files let run without it. When the current turn's chat
// lacks a title or body that bot-sessions issue or submit sends, the
// prompt starts with a warning, and a body counts only inside a fenced code
// block. For bot-sessions issue, the hook denies the command instead on
// every run while the chat lacks its title or body, because the agent never
// sees the warning. The hook denies a command whose title or body it can't read on every run,
// because the prompt can't show it. A skill's shell command can't ask, so
// the hook blocks it.
// Any input the hook can't read asks too, because a bot-sessions command must
// never pass unseen.
//
// Run reads a's hook input from stdin and returns the exit code.
func Run(a agent.Agent, commands Commands, stdin io.Reader, stdout, stderr io.Writer, resolve Resolver) int {
	in, err := a.ReadToolUse(stdin)
	if err != nil {
		return ask(a, in, fmt.Sprintf("bot-sessions approval couldn't read the hook input (%v), so it asks for every command.", err), stdout, stderr)
	}
	if !in.HasCommand {
		return ask(a, in, "bot-sessions approval found no command in the tool input, so it asks.\n\nTool input:\n"+in.ToolInput, stdout, stderr)
	}
	psExe := ""
	if in.Tool == "PowerShell" {
		psExe = toolPowerShell()
	}
	// The hook runs as the installed bot-sessions.
	self, _ := os.Executable()
	d := Evaluate(in.Command, psExe, in.Cwd, os.Getenv(session.ModeEnv), self, commands, resolve)
	if d.Denial != "" {
		return deny(a, in, d.Denial, stdout, stderr)
	}
	reason := d.Request
	if reason == "" {
		return 0
	}
	text, denied := d.CheckChat(in.TranscriptPath, a.ReadTurn)
	if denied {
		return deny(a, in, text, stdout, stderr)
	}
	// The agent's own permission settings still apply to the whole line. A
	// warning about the chat is for the maintainer, so it still asks.
	if d.Auto && text == "" {
		return 0
	}
	if text != "" {
		reason = text + "\n\n" + reason
	}
	return ask(a, in, reason, stdout, stderr)
}

// deny writes a deny as the hook's output. A skill's shell command is
// blocked, and reason goes to stderr.
func deny(a agent.Agent, in agent.ToolUse, reason string, stdout, stderr io.Writer) int {
	if in.FromSkill() {
		fmt.Fprintln(stderr, "bot-sessions approval blocked this command. "+reason)
	}
	return a.WriteDecision(stdout, in, agent.Decision{Kind: agent.Deny, Text: reason})
}

// ask writes an ask as the hook's output. A skill's shell command
// is blocked instead.
func ask(a agent.Agent, in agent.ToolUse, reason string, stdout, stderr io.Writer) int {
	if in.FromSkill() {
		fmt.Fprintln(stderr, "A skill's shell command can't ask for approval, so bot-sessions approval blocked it. Run the command in the Bash or PowerShell tool instead.\n\n"+reason)
	}
	return a.WriteDecision(stdout, in, agent.Decision{Kind: agent.Ask, Text: reason})
}

// toolPowerShell is the program that Claude Code's PowerShell tool runs:
// pwsh when it is on PATH, and Windows PowerShell otherwise.
func toolPowerShell() string {
	if findPwsh() {
		return "pwsh"
	}
	return "powershell"
}

// findPwsh is a variable so tests can choose the PowerShell edition.
var findPwsh = func() bool {
	_, err := exec.LookPath("pwsh")
	return err == nil
}

// psArgumentPassing returns the output of $PSNativeCommandArgumentPassing in
// pwsh, with the profile loaded, because a profile may change it. It is a
// variable so tests can skip starting PowerShell.
var psArgumentPassing = func() (string, error) {
	// A profile that hangs would stall every prompt.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pwsh", "-NonInteractive", "-Command", "$PSNativeCommandArgumentPassing")
	// A process that the profile starts may keep the output pipe open.
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	return string(out), err
}

// splitsQuotes reports whether psExe passes a program an argument that holds
// a " unescaped, so the program splits the argument there. Windows PowerShell
// and pwsh before 7.3 lack $PSNativeCommandArgumentPassing and split it. In
// pwsh 7.3 and later, Standard and Windows pass the argument whole, and
// Legacy splits it. Windows mode still splits it for a .cmd or .bat program,
// which the hook leaves unchecked, because bot-sessions installs as an .exe
// file.
func splitsQuotes(psExe string) bool {
	switch psExe {
	case "":
		return false
	case "pwsh":
		out, err := psArgumentPassing()
		if err != nil {
			return true
		}
		lines := strings.Split(strings.TrimSpace(out), "\n")
		mode := strings.TrimSpace(lines[len(lines)-1])
		return mode != "Standard" && mode != "Windows"
	}
	return true
}

// Targets keeps the resolved issues because a pull request can change
// which issues it closes between the prompt and the write.
type Targets struct {
	Issues  []int
	PRs     []int
	Steps   []Action
	Labels  []string
	Details string
	Files   map[string]string
	// Auto is set when the maintainer's auto files let the command run
	// without a prompt.
	Auto bool
}

type Resolver func(dir string, args []string) (Targets, error)

type Action struct {
	Dir  string
	Args []string
	// Program is the full path of the bot-sessions program that the command
	// names, or "" when it names bot-sessions bare, which the shell finds on
	// PATH.
	Program string
	Prompt  string
	Targets Targets
	Drafts  []chatcheck.Draft
}

type Decision struct {
	Request, Denial string
	Actions         []Action
	// Auto is set when every part of Request is an action that runs without
	// a prompt.
	Auto   bool
	drafts []chatcheck.Draft
	// unread is set once a part of Request comes from something other than
	// an action, such as text the hook can't parse.
	unread  bool
	creates bool
	// lookupChanged is set once a command, in the line or a script it runs,
	// may change which file a bare bot-sessions runs.
	lookupChanged bool
}

// Command is what a bot-sessions command declares to the hook. The zero
// Command asks before the command runs.
type Command struct {
	// NoApproval lets the command run without a prompt.
	NoApproval bool
	// HandOff marks a command that a ready session hands its tab to.
	HandOff bool
}

// Commands maps each top-level bot-sessions command's name to its
// declaration. The root command's name is "". A name that the map lacks has
// the zero Command, which asks. For a command line that the hook parses, it
// skips such a word when the installed bot-sessions runs it, because that
// program rejects the word before anything runs.
type Commands map[string]Command

// CheckChat checks that the current turn's chat in the transcript at path
// shows each title and body that d's commands send, as chatcheck.Check
// describes.
func (d Decision) CheckChat(path string, read func(string) (agent.Turn, error)) (text string, denied bool) {
	return chatcheck.Check(path, d.drafts, d.creates, read)
}

// Evaluate decides whether command needs the maintainer's approval. self is
// the installed bot-sessions, and commands are its declarations. A command
// that runs another bot-sessions file, such as a branch build, asks before
// every command that Protected names in a setup session.
func Evaluate(command, psExe, cwd, mode, self string, commands Commands, resolve Resolver) Decision {
	var d Decision
	parts := d.walkLine(command, psExe, cwd, mode, self, commands, resolve, 0)
	if denial := session.DenyIssueCreate(mode); d.creates && denial != "" {
		d.Denial = denial
	}
	if d.Denial == "" {
		d.Request = strings.Join(parts, "\n\n")
	}
	d.Auto = d.Request != "" && !d.unread && !slices.ContainsFunc(d.Actions, func(a Action) bool {
		// A branch build may run anything under a command's name.
		return !a.Targets.Auto || isOther(a.Program, self)
	})
	return d
}

// Protected reports whether bot-sessions name, with c's declaration, needs
// the maintainer's approval in mode. args are the arguments after the -C
// options, and skip is whether the command has --skip.
func (c Command) Protected(name string, args []string, mode string, skip bool) bool {
	if name == "" && previewsNext(args) {
		return false
	}
	return !c.NoApproval || name == "review-gate" && skip || name == "draft" && mode == session.SetupMode
}

// maxNesting limits how deep the hook follows scripts inside scripts, such as
// bash -c "eval '...'".
const maxNesting = 4

func (d *Decision) walkLine(command, psExe, cwd, mode, self string, commands Commands, resolve Resolver, depth int) (parts []string) {
	powershell := psExe != ""
	line, err := splitCommands(command, powershell)
	if err != nil {
		d.creates = d.creates || mayCreate(command)
		if mayAsk(command, commands) {
			d.unread = true
			return []string{fmt.Sprintf("bot-sessions approval couldn't parse this command (%v), and it may write to GitHub:\n\n%s", err, command)}
		}
		return nil
	}
	g := &lineWalk{ps: powershell, psExe: psExe, command: command, line: line, cwd: cwd, dirs: map[int][]string{}, written: map[string]writtenFile{}}
	for _, c := range line.cmds {
		c.splitsQuotes = g.splitsQuotes
		if g.changeDir(c) {
			continue
		}
		dir := g.dir(g.scopeOf(c))
		if changesLookup(c.words, powershell) {
			d.lookupChanged = true
		}
		// program is the path of the bot-sessions word before at's -C pairs.
		program := func(at botSessionsDir) string {
			return programPath(c.words[at.start-1], dir, !powershell)
		}
		add := func(at botSessionsDir, a Action) {
			if a.Prompt == "" {
				return
			}
			p := program(at)
			if p == "" && d.lookupChanged {
				d.Denial = denyChangedLookup
				return
			}
			a.Program = p
			a.Prompt = withProgram(a.Prompt, p, self)
			d.Actions = append(d.Actions, a)
			d.drafts = append(d.drafts, a.Drafts...)
			parts = append(parts, a.Prompt)
		}
		for _, call := range botSessionsCalls(c, dir, !powershell) {
			// first is the first word after the -C pairs.
			first := call.first - 1
			if first >= len(c.words) {
				// bot-sessions without arguments prints the help.
				continue
			}
			args := c.words[first:]
			name := CommandName(args)
			_, known := commands[name]
			p := program(call.botSessionsDir)
			other := isOther(p, self) || p == "" && d.lookupChanged
			// The hook asks before another bot-sessions file runs any command
			// that a setup session protects.
			protectMode := mode
			if other {
				protectMode = session.SetupMode
			}
			protected := commands[name].Protected(name, args, protectMode, name == "review-gate" && hasFlag(args[1:], "--skip"))
			// The prompt reads GH_REPO from the hook's environment, which a
			// line that sets it may change.
			setsRepo := name == "issue" && (g.ghRepoSet || slices.ContainsFunc(c.words[:call.start], func(w string) bool { return strings.HasPrefix(w, "GH_REPO=") }))
			if c.changesFrom(call.start) || call.unresolved != "" || setsRepo {
				if !c.changes(first) && name != "review-gate" && !protected {
					continue
				}
				if name == "issue" || c.changes(first) {
					d.creates = true
				}
				add(call.botSessionsDir, Action{Dir: call.dir, Args: args, Prompt: expandedPrompt(c, call, name, args, setsRepo), Drafts: expandedDrafts(c, call, first, name)})
				continue
			}
			switch {
			case name == "" && commandAfterFlags(args):
				// bot-sessions refuses a command after the root command's flags
				// before anything runs.
				continue
			case !known && (!other || !commandWord.MatchString(name)):
				// The installed bot-sessions rejects a word that it lacks
				// before anything runs, and another file, such as a branch
				// build, may have the command.
				continue
			case !protected:
				continue
			case name == "issue":
				d.creates = true
			}
			r := resolve
			if !known {
				r = nil
			}
			a, err := describe(call.dir, args, mode, commands, r)
			if err != nil {
				d.Denial = err.Error()
				continue
			}
			add(call.botSessionsDir, a)
		}
		// An assignment before gh lasts for that command only.
		if !runsGh(c.words) && setsGhRepo(c.words) {
			g.ghRepoSet = true
		}
		script, inner, ok, err := innerScript(c.words, psExe)
		if !ok && err == nil {
			script, ok, err = g.shellInput(c, dir)
		}
		switch {
		case err != nil:
			d.unread = true
			parts = append(parts, fmt.Sprintf("bot-sessions approval can't read the script that this command runs (%v):\n\n%s", err, c.text))
		case ok && depth >= maxNesting:
			d.unread = true
			parts = append(parts, "bot-sessions approval stops reading scripts nested this deep:\n\n"+c.text)
		case ok:
			parts = append(parts, d.walkLine(script, inner, dir, mode, self, commands, resolve, depth+1)...)
		}
		g.recordWrites(c, dir)
	}
	for _, text := range line.unparsed {
		d.creates = d.creates || mayCreate(text)
		if mayAsk(text, commands) {
			d.unread = true
			parts = append(parts, "bot-sessions approval doesn't read the commands that the shell expands in this text, and it may write to GitHub:\n\n"+text)
		}
	}
	return parts
}

// expandedPrompt describes a bot-sessions command whose words the shell
// expands, or whose -C folder cygpath couldn't convert, so the command may
// differ from what the prompt shows.
func expandedPrompt(c shellCommand, call botSessionsCall, name string, args []string, setsRepo bool) string {
	p := &promptLines{}
	action, rest := "bot-sessions "+name, args
	if name == "" {
		action = "bot-sessions N (the next workflow step)"
	} else {
		rest = args[1:]
	}
	p.add("Action", action)
	p.add("Warning", argWarnings(c, call.start, "act on something other than this prompt shows")...)
	if call.unresolved != "" {
		p.add("Warning", fmt.Sprintf("bot-sessions can't find the folder -C %s, because cygpath couldn't convert the path, so the repository may differ from this prompt", call.unresolved))
	}
	if setsRepo {
		p.add("Warning", "the line sets GH_REPO, so the repository may differ from this prompt")
	}
	p.add("Repository", upstreamRepo(call.dir))
	addArguments(p, rest)
	return p.String()
}

// expandedDrafts is the draft of an expanded command that may send a title
// and body, which the prompt can't show, so the chat check denies it.
func expandedDrafts(c shellCommand, call botSessionsCall, first int, name string) []chatcheck.Draft {
	if name != "issue" && name != "submit" && !c.changes(first) {
		return nil
	}
	return []chatcheck.Draft{{Action: "bot-sessions " + name, Repo: upstreamRepo(call.dir), Titles: []chatcheck.Text{{}}, Bodies: []chatcheck.Text{{}}}}
}

// runsGh reports whether words run gh, which reads a GH_REPO assignment
// before it for that command only.
func runsGh(words []string) bool {
	return slices.ContainsFunc(words, func(w string) bool { return isProgram(w, "gh") })
}

var bashPathAssignment = regexp.MustCompile(`^PATH\+?=`)
var psPathAssignment = regexp.MustCompile(`(?i)^\$(?:env:path|\{env:path\})(?:\+|\?\?)?=`)

// lookupCommands may make a bare name run another file: an alias, a hash
// entry, a function, or a script that the shell sources.
var lookupCommands = []string{"alias", "unalias", "hash", "set-alias", "new-alias", "remove-alias", "sal", "nal", "source", ".", "function"}

// assignment matches a NAME=value word, which a shell reads before the
// command's name.
var assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)

// changesLookup reports whether words may change which file a bare
// bot-sessions runs, for this command and the line's later ones.
func changesLookup(words []string, powershell bool) bool {
	name := 0
	for name < len(words) && (assignment.MatchString(words[name]) || words[name] == "&") {
		name++
	}
	if !powershell && slices.ContainsFunc(words[:name], bashPathAssignment.MatchString) {
		return true
	}
	if name == len(words) {
		return false
	}
	words = words[name:]
	for !powershell && len(words) > 0 && (words[0] == "builtin" || words[0] == "command") {
		words = words[1:]
		for len(words) > 0 && (words[0] == "-p" || words[0] == "--") {
			words = words[1:]
		}
	}
	if len(words) == 0 {
		return false
	}
	if isProgram(words[0], "bot-sessions") {
		// The parser reads bot-sessions() { ...; } as bot-sessions, {, and the
		// body's words.
		return len(words) > 1 && words[1] == "{"
	}
	command := strings.ToLower(words[0])
	if powershell {
		command = command[strings.LastIndex(command, `\`)+1:]
	}
	if slices.Contains(lookupCommands, command) {
		return true
	}
	if powershell {
		variable := strings.ToLower(words[0])
		if psPathAssignment.MatchString(variable) || (variable == "$env:path" || variable == "${env:path}") && len(words) > 1 && slices.Contains([]string{"=", "+=", "??="}, words[1]) {
			return true
		}
		switch command {
		case "set-item", "new-item", "clear-item", "remove-item", "rename-item", "copy-item", "move-item", "si", "ni", "cli", "ri", "rni", "cpi", "mi", "rm", "del", "erase", "rd", "rmdir", "ren", "copy", "cp", "move", "mv":
			return slices.ContainsFunc(words[1:], func(w string) bool {
				return strings.EqualFold(w, "Env:PATH") || strings.EqualFold(w, `Env:\PATH`) || strings.HasPrefix(strings.ToLower(w), "alias:") || strings.HasPrefix(strings.ToLower(w), "function:")
			})
		}
		return false
	}
	if isProgram(command, "env") {
		command = "env"
	}
	switch command {
	case "declare", "typeset", "local", "readonly":
		return slices.ContainsFunc(words[1:], bashPathAssignment.MatchString)
	case "export":
		return slices.ContainsFunc(words[1:], func(w string) bool {
			return w == "PATH" || bashPathAssignment.MatchString(w)
		})
	case "env":
		for i := 1; i < len(words); i++ {
			w := words[i]
			switch {
			case w == "-i" || w == "--ignore-environment" || w == "-" || strings.HasPrefix(w, "-S") || strings.HasPrefix(w, "--split-string"):
				return true
			case w == "-C" || w == "--chdir" || w == "-a" || w == "--argv0":
				i++
			case w == "-u" || w == "--unset":
				i++
				if i < len(words) && words[i] == "PATH" {
					return true
				}
			case w == "--unset=PATH" || bashPathAssignment.MatchString(w):
				return true
			case !strings.HasPrefix(w, "-") && !assignment.MatchString(w):
				return false
			}
		}
	case "unset", "read", "getopts":
		return slices.Contains(words[1:], "PATH")
	case "printf":
		return len(words) > 2 && words[1] == "-v" && words[2] == "PATH"
	}
	return false
}

// denyChangedLookup is the denial for a bare bot-sessions that runs after
// the line may change which file the name runs.
const denyChangedLookup = "bot-sessions approval can't tell which bot-sessions file this command runs, because the line may change PATH, an alias or a function before it runs. Run bot-sessions by its full path, or in a command line without that change."

// setsGhRepo reports whether words may set GH_REPO for the line's later
// commands. Any mention counts, because a shell has many ways to set it.
func setsGhRepo(words []string) bool {
	return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(strings.ToUpper(w), "GH_REPO") })
}

// lineWalk holds what the hook learns while it walks one command line.
type lineWalk struct {
	ps bool
	// psExe is the PowerShell program that runs the line, or "" for a POSIX
	// shell.
	psExe string
	// command is the line's source.
	command string
	// splits caches splitsQuotes once it is known.
	splits *bool
	line   shellLine
	cwd    string
	// ghRepoSet is set once a command in the line sets GH_REPO.
	ghRepoSet bool
	// dirs holds each scope's directory stack, which cd, pushd and popd
	// change.
	dirs map[int][]string
	// written maps each file that an earlier command in the line writes to
	// its text.
	written map[string]writtenFile
	// changed holds each path that an earlier command in the line changes
	// without a text that the hook can read, such as a copy's target. A path
	// covers the files under it, because a target may be a folder.
	changed []string
}

type writtenFile struct {
	text string
	// known is false when the hook can't tell the text.
	known bool
}

// splitsQuotes reports whether the line's PowerShell splits an argument at
// a ". It asks PowerShell at most once per line. A line that names
// $PSNativeCommandArgumentPassing may set it to Legacy before bot-sessions runs, so it
// splits.
func (g *lineWalk) splitsQuotes() bool {
	if g.splits == nil {
		s := g.psExe != "" && strings.Contains(strings.ToLower(g.command), "psnativecommandargumentpassing") || splitsQuotes(g.psExe)
		g.splits = &s
	}
	return *g.splits
}

// scopeOf is the scope whose directory c changes and uses. PowerShell
// keeps one location for the whole line, so a block's Set-Location lasts
// after the block.
func (g *lineWalk) scopeOf(c shellCommand) int {
	if g.ps {
		return 0
	}
	return c.scope
}

// shellInput finds the script that bash or sh reads without -c: its
// standard input, or a script file written earlier in the line. A script
// file from elsewhere stays unread.
func (g *lineWalk) shellInput(c shellCommand, dir string) (string, bool, error) {
	for i, w := range c.words {
		if !isShell(w) {
			continue
		}
		script, readsStdin := shellOperands(c.words[i+1:])
		switch {
		case script != "" && !readsStdin:
			return g.writtenScript(dir, script)
		case c.stdinFile != "":
			return g.writtenScript(dir, c.stdinFile)
		case c.hasStdin:
			return c.stdin, true, nil
		case c.piped:
			return "", false, errors.New("the shell reads its script from a pipe that bot-sessions can't follow")
		}
		return "", false, nil
	}
	return "", false, nil
}

// shellOperands reads a shell's arguments and returns its script file, and
// whether -s makes it read the script from standard input instead.
func shellOperands(args []string) (script string, readsStdin bool) {
	for j := 0; j < len(args); j++ {
		a := args[j]
		switch {
		case a == "--":
			if j+1 < len(args) {
				return args[j+1], readsStdin
			}
			return "", readsStdin
		case strings.HasPrefix(a, "--"):
		case strings.HasPrefix(a, "-") || strings.HasPrefix(a, "+"):
			readsStdin = readsStdin || strings.Contains(a[1:], "s")
			// -o and -O take an option name.
			if strings.ContainsAny(a[1:], "oO") {
				j++
			}
		default:
			return a, readsStdin
		}
	}
	return "", readsStdin
}

// writtenScript is the text of a script file that an earlier command in
// the line writes. Other script files stay unread.
func (g *lineWalk) writtenScript(dir, file string) (string, bool, error) {
	path, ok := resolvePath(dir, file, !g.ps)
	f, found := g.writtenAt(path)
	switch {
	case !ok || !found:
		return "", false, nil
	case !f.known:
		return "", false, fmt.Errorf("an earlier command in the line writes %s, and bot-sessions can't tell what it writes", path)
	}
	return f.text, true, nil
}

func isShell(w string) bool {
	for _, name := range []string{"bash", "sh", "zsh", "dash", "ksh"} {
		if isProgram(w, name) {
			return true
		}
	}
	return false
}

// dir is where a command in scope runs: the innermost directory set in the
// scope or a scope around it, or the hook's cwd.
func (g *lineWalk) dir(scope int) string {
	for s := scope; s >= 0; s = g.line.parents[s] {
		if st := g.dirs[s]; len(st) > 0 {
			return st[len(st)-1]
		}
	}
	return g.cwd
}

// changeDir follows cd, Set-Location, pushd and popd, so a relative
// --body-file resolves where the command runs. It ignores conditions, so in
// a || b only the order counts.
func (g *lineWalk) changeDir(c shellCommand) bool {
	if len(c.words) == 0 {
		return false
	}
	args := c.words[1:]
	if len(args) == 2 && strings.HasPrefix(args[0], "-") {
		args = args[1:]
	}
	scope := g.scopeOf(c)
	st := g.dirs[scope]
	switch strings.ToLower(c.words[0]) {
	case "cd", "set-location", "sl", "chdir":
		if len(args) != 1 {
			return false
		}
		d, _ := resolvePath(g.dir(scope), args[0], !g.ps)
		if len(st) == 0 {
			st = append(st, d)
		} else {
			st[len(st)-1] = d
		}
	case "pushd", "push-location":
		if len(args) != 1 {
			return false
		}
		d, _ := resolvePath(g.dir(scope), args[0], !g.ps)
		st = append(st, d)
	case "popd", "pop-location":
		if len(st) > 0 {
			st = st[:len(st)-1]
		}
	default:
		return false
	}
	g.dirs[scope] = st
	return true
}

// recordWrites notes the files that c writes with > or >>, tee, or
// PowerShell's Set-Content, Out-File, Add-Content and Tee-Object. It marks
// the files that cp, mv, install, ln, Copy-Item, Move-Item, sed -i and git
// checkout, restore and switch change.
func (g *lineWalk) recordWrites(c shellCommand, dir string) {
	if len(c.words) == 0 {
		return
	}
	for _, r := range c.redirects {
		w := writtenFile{}
		switch {
		case r.append:
		case len(c.words) == 1 && c.words[0] == "cat" && c.hasStdin:
			w = g.stdinText(c)
		case c.words[0] == "echo" && !g.ps && (len(c.words) == 1 || !strings.HasPrefix(c.words[1], "-")):
			w = g.literal(strings.Join(c.words[1:], " ") + "\n")
		}
		g.record(dir, r.target, w)
	}
	name := strings.ToLower(c.words[0])
	args := c.words[1:]
	switch name {
	case "tee":
		appendTo := slices.Contains(args, "-a") || slices.Contains(args, "--append")
		w := writtenFile{}
		if c.hasStdin && !appendTo {
			w = g.stdinText(c)
		}
		for _, p := range positionals(args, "-a", "--append", "-i", "-p") {
			g.record(dir, p, w)
		}
	case "cp", "install", "ln", "mv":
		if g.ps {
			g.psCopy(name, args, dir)
			break
		}
		values := "tS"
		if name == "install" {
			values += "mog"
		}
		pos, target := copyArgs(args, values)
		switch {
		case name == "mv":
			// The sources disappear, so they change too.
			for _, p := range pos {
				g.markChanged(dir, p)
			}
		case target == "" && len(pos) == 1:
			// ln with one target links it into the folder it runs in.
			target = "."
		case target == "" && len(pos) > 1:
			target = pos[len(pos)-1]
		}
		if target != "" {
			g.markChanged(dir, target)
		}
	case "copy", "cpi", "copy-item", "move", "mi", "move-item":
		g.psCopy(name, args, dir)
	case "sed":
		for _, p := range sedInPlace(args) {
			g.markChanged(dir, p)
		}
	case "set-content", "out-file", "add-content", "tee-object":
		named, pos := psParams(args, "-nonewline", "-force", "-append", "-noclobber", "-passthru", "-whatif", "-confirm")
		_, appending := named["-append"]
		appending = appending || name == "add-content"
		paths := pos[:min(1, len(pos))]
		for _, k := range []string{"-path", "-filepath", "-literalpath"} {
			if v, ok := named[k]; ok {
				paths = []string{v.value}
			}
		}
		// Out-File and Tee-Object lack -Value and take the text as
		// -InputObject.
		valueParam := "-value"
		if name == "out-file" || name == "tee-object" {
			valueParam = "-inputobject"
		}
		end := "\n"
		if _, ok := named["-nonewline"]; ok {
			end = ""
		}
		w := writtenFile{}
		if v, ok := named[valueParam]; ok {
			// The +1 skips the command name in c.words.
			w = writtenFile{v.value + end, !c.expands[v.word+1]}
		} else if c.hasStdin && !appending {
			w = g.stdinText(c)
		}
		for _, p := range paths {
			if appending {
				g.appendTo(dir, p, w)
			} else {
				g.record(dir, p, w)
			}
		}
	}
	g.gitChanges(c, dir)
}

// copyArgs reads the arguments of cp, mv, install or ln: the positionals,
// and the folder that -t or --target-directory names. Each short flag in
// values takes a value, and every other short flag is a switch.
func copyArgs(args []string, values string) (pos []string, target string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() string {
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		switch {
		case a == "--":
			return append(pos, args[i+1:]...), target
		case strings.HasPrefix(a, "--"):
			name, value, hasValue := strings.Cut(a, "=")
			takesValue := slices.Contains([]string{"--target-directory", "--suffix", "--mode", "--owner", "--group"}, name)
			if takesValue && !hasValue {
				value = next()
			}
			if name == "--target-directory" {
				target = value
			}
		case strings.HasPrefix(a, "-") && len(a) > 1:
			for j := 1; j < len(a); j++ {
				if !strings.ContainsRune(values, rune(a[j])) {
					continue
				}
				value := a[j+1:]
				if value == "" {
					value = next()
				}
				if a[j] == 't' {
					target = value
				}
				break
			}
		default:
			pos = append(pos, a)
		}
	}
	return pos, target
}

// sedInPlace returns the files that sed edits in place, or none when sed
// only reads them. Without -e or -f, the first positional is the script.
func sedInPlace(args []string) []string {
	var pos []string
	inPlace, hasScript := false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			pos = append(pos, args[i+1:]...)
			i = len(args)
		case strings.HasPrefix(a, "--"):
			name, _, hasValue := strings.Cut(a, "=")
			switch name {
			case "--in-place":
				inPlace = true
			case "--expression", "--file", "--line-length":
				hasScript = hasScript || name != "--line-length"
				if !hasValue {
					i++
				}
			}
		case strings.HasPrefix(a, "-") && len(a) > 1:
			for j := 1; j < len(a); j++ {
				c := a[j]
				if c == 'i' {
					// The rest of the group is the backup suffix.
					inPlace = true
					break
				}
				if c == 'e' || c == 'f' || c == 'l' {
					hasScript = hasScript || c != 'l'
					if j == len(a)-1 {
						i++
					}
					break
				}
			}
		default:
			pos = append(pos, a)
		}
	}
	if !inPlace {
		return nil
	}
	if !hasScript && len(pos) > 0 {
		pos = pos[1:]
	}
	return pos
}

// psCopy marks the files that PowerShell's Copy-Item or Move-Item, or one
// of their aliases, changes. A move's source disappears, so it changes too.
func (g *lineWalk) psCopy(name string, args []string, dir string) {
	named, pos := psParams(args, "-recurse", "-force", "-container", "-passthru", "-whatif", "-confirm")
	var source, dest string
	if len(pos) > 0 {
		source = pos[0]
	}
	if len(pos) > 1 {
		dest = pos[1]
	}
	for _, k := range []string{"-path", "-literalpath"} {
		if v, ok := named[k]; ok {
			source = v.value
		}
	}
	if v, ok := named["-destination"]; ok {
		dest = v.value
	}
	if dest == "" {
		// Without a destination, the item lands in the folder the command
		// runs in.
		dest = "."
	}
	g.markChanged(dir, dest)
	if move := slices.Contains([]string{"mv", "move", "mi", "move-item"}, name); move && source != "" {
		g.markChanged(dir, source)
	}
}

// markChanged notes that an earlier command in the line changes path, or
// the files under it, with a text that the hook can't read. A later write to
// one of those files sets its text again.
func (g *lineWalk) markChanged(dir, path string) {
	p, ok := resolvePath(dir, path, !g.ps)
	if !ok {
		return
	}
	g.changed = append(g.changed, p)
	for w := range g.written {
		if covers(p, w) {
			delete(g.written, w)
		}
	}
}

// writtenAt is the file at path as an earlier command in the line leaves
// it. A file under a changed path has an unknown text. found is false when
// the line leaves the file as it is on disk.
func (g *lineWalk) writtenAt(path string) (w writtenFile, found bool) {
	if w, ok := g.written[path]; ok {
		return w, true
	}
	for _, c := range g.changed {
		if covers(c, path) {
			return writtenFile{}, true
		}
	}
	return writtenFile{}, false
}

// covers reports whether path is root or a file under it.
func covers(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (g *lineWalk) record(dir, path string, w writtenFile) {
	if p, ok := resolvePath(dir, path, !g.ps); ok {
		g.written[p] = w
	}
}

// appendTo adds w to a file whose text an earlier command in the line
// wrote. The hook reads files on disk only when the line leaves them as they
// are, so an append to any other file leaves its text unknown.
func (g *lineWalk) appendTo(dir, path string, w writtenFile) {
	p, ok := resolvePath(dir, path, !g.ps)
	if !ok {
		return
	}
	old, ok := g.written[p]
	g.written[p] = writtenFile{old.text + w.text, ok && old.known && w.known}
}

// stdinText is c's standard input as a file's text. Only a quoted
// here-document is sure to be literal. Other input may hold variables that
// the parser left unexpanded.
func (g *lineWalk) stdinText(c shellCommand) writtenFile {
	switch {
	case c.stdinLiteral:
		return writtenFile{c.stdin, true}
	case c.stdinExpands:
		return writtenFile{c.stdin, false}
	}
	return g.literal(c.stdin)
}

// literal is text that came from command words. The parser leaves variables
// and substitutions unexpanded, so text with $ is unknown.
func (g *lineWalk) literal(text string) writtenFile {
	return writtenFile{text, !strings.Contains(text, "$") && (g.ps || !strings.Contains(text, "`"))}
}

// psParams reads PowerShell parameters, whose names ignore case and may be
// shortened. Each -Name takes the next word as its value unless it is one
// of switches. Shortened names are returned in full when they match one of
// knownParams.
func psParams(args []string, switches ...string) (map[string]psParam, []string) {
	named := map[string]psParam{}
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || len(a) == 1 {
			pos = append(pos, a)
			continue
		}
		name, value, hasValue := strings.Cut(strings.ToLower(a), ":")
		name = expandParam(name, append(slices.Clone(switches), knownParams...))
		switch {
		case hasValue:
			named[name] = psParam{a[len(a)-len(value):], i}
		case slices.Contains(switches, name):
			named[name] = psParam{"", i}
		case i+1 < len(args):
			named[name] = psParam{args[i+1], i + 1}
			i++
		default:
			named[name] = psParam{"", i}
		}
	}
	return named, pos
}

// psParam is a PowerShell parameter's value and the index in args of the
// word that holds it.
type psParam struct {
	value string
	word  int
}

var knownParams = []string{"-path", "-filepath", "-literalpath", "-value", "-encoding", "-inputobject", "-width", "-destination"}

// expandParam returns the one name in names that name shortens, or name.
func expandParam(name string, names []string) string {
	var match string
	for _, n := range names {
		if n == name {
			return n
		}
		if strings.HasPrefix(n, name) {
			if match != "" {
				return name
			}
			match = n
		}
	}
	if match != "" {
		return match
	}
	return name
}

// innerScript finds a script that c hands to another shell: bash -c,
// eval, pwsh -Command or -EncodedCommand, Invoke-Expression, or cmd /c. It
// returns the script and the PowerShell program that parses it, or "" for
// a POSIX shell. psExe is the PowerShell program that runs words, or "".
func innerScript(words []string, psExe string) (script, innerPs string, ok bool, err error) {
	powershell := psExe != ""
	for i, w := range words {
		args := words[i+1:]
		lower := strings.ToLower(w)
		switch {
		case isShell(w):
			for j, a := range args {
				if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a, "c") && j+1 < len(args) {
					return args[j+1], "", true, nil
				}
			}
			return "", "", false, nil
		case isProgram(w, "pwsh") || isProgram(w, "powershell"):
			exe := "pwsh"
			if isProgram(w, "powershell") {
				exe = "powershell"
			}
			for j, a := range args {
				la := strings.ToLower(a)
				switch {
				case la == "-e" || la == "-ec" || len(la) >= 4 && strings.HasPrefix("-encodedcommand", la):
					if j+1 >= len(args) {
						return "", exe, false, nil
					}
					s, err := decodeEncodedCommand(args[j+1])
					return s, exe, err == nil, err
				case la == "-c" || len(la) >= 3 && strings.HasPrefix("-command", la):
					return strings.Join(args[j+1:], " "), exe, true, nil
				case la == "-f" || len(la) >= 3 && strings.HasPrefix("-file", la):
					return "", exe, false, nil
				}
			}
			// Windows PowerShell runs its arguments as a command.
			if isProgram(w, "powershell") {
				if pos := positionals(args, "-NoProfile", "-NoLogo", "-NonInteractive", "-Sta", "-Mta"); len(pos) > 0 {
					return strings.Join(pos, " "), exe, true, nil
				}
			}
			return "", exe, false, nil
		case lower == "eval" && !powershell:
			return strings.Join(args, " "), "", len(args) > 0, nil
		case powershell && (lower == "iex" || lower == "invoke-expression"):
			if len(args) > 0 && strings.EqualFold(args[0], "-Command") {
				args = args[1:]
			}
			if len(args) == 0 {
				return "", psExe, false, fmt.Errorf("its script comes from the pipeline")
			}
			return strings.Join(args, " "), psExe, true, nil
		case isProgram(w, "cmd"):
			for j, a := range args {
				if strings.EqualFold(a, "/c") || strings.EqualFold(a, "/k") {
					return strings.Join(args[j+1:], " "), "", true, nil
				}
			}
			return "", "", false, nil
		}
	}
	return "", "", false, nil
}

// decodeEncodedCommand reads pwsh -EncodedCommand: base64 of UTF-16LE text.
func decodeEncodedCommand(s string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return "", err
	}
	if len(data)%2 != 0 {
		return "", errors.New("the encoded command has an odd number of bytes")
	}
	units := make([]uint16, len(data)/2)
	for i := range units {
		units[i] = uint16(data[2*i]) | uint16(data[2*i+1])<<8
	}
	return string(utf16.Decode(units)), nil
}

var (
	botIssue = regexp.MustCompile(`\bbot-sessions(\.exe)?\b[^\n]*\bissue\b`)
	botSkip  = regexp.MustCompile(`\bbot-sessions(\.exe)?\b[^\n]*\breview-gate\b[^\n]*--skip`)
	// botCall matches a call to bot-sessions and captures its command word,
	// which is empty when a shell operator or the text's end follows the
	// program.
	botCall = regexp.MustCompile(`\bbot-sessions(?:\.exe)?["']?(?:\s+-C\s+(?:"[^"]*"|'[^']*'|\S+))*(?:[ \t]+([^\s;&|<>()]*))?(?:[\s;&|<>()]|$)`)
)

// createCall matches bot-sessions issue. It needs the program word,
// so text that only mentions issue creation stays unmatched.
var createCall = regexp.MustCompile(`\bbot-sessions(\.exe)?["']?(\s+-C\s+("[^"]*"|'[^']*'|\S+))*\s+issue\b`)

// mayCreate guesses whether text that the hook can't parse files an issue.
func mayCreate(text string) bool {
	return createCall.MatchString(text)
}

// mayAsk guesses whether text that the hook can't parse files an issue, skips a
// failed review, or runs a bot-sessions command other than one that commands
// lets run without a prompt.
func mayAsk(text string, commands Commands) bool {
	if botIssue.MatchString(text) || botSkip.MatchString(text) {
		return true
	}
	for _, m := range botCall.FindAllStringSubmatch(text, -1) {
		name := m[1]
		if name == "" {
			// bot-sessions without arguments prints the help.
			continue
		}
		if strings.HasPrefix(name, "-") {
			name = ""
		}
		if c, ok := commands[name]; !ok || !c.NoApproval {
			return true
		}
	}
	return false
}

var gitBashDrive = regexp.MustCompile(`^/([a-zA-Z])(/.*)?$`)

// cygpath converts a Git Bash path such as /tmp/x to a Windows path. It is
// a variable so tests can supply a fixed mapping.
var cygpath = func(path string) (string, error) {
	out, err := exec.Command("cygpath", "-w", path).Output()
	return strings.TrimSpace(string(out)), err
}

// resolvePath joins a relative path to dir. On Windows, a Bash path such as
// /c/Users or /tmp is converted to a Windows path when posix is set. ok is
// false when a Bash path can't be converted.
func resolvePath(dir, path string, posix bool) (string, bool) {
	if goos == "windows" && posix && strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") {
		if m := gitBashDrive.FindStringSubmatch(path); m != nil {
			path = m[1] + ":" + m[2] + "/"
		} else if win, err := cygpath(path); err == nil && win != "" {
			path = win
		} else {
			return path, false
		}
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = home + path[1:]
		}
	}
	if filepath.IsAbs(path) || dir == "" {
		return filepath.Clean(path), true
	}
	return filepath.Join(dir, path), true
}

// programPath is the full path of the program word that a command runs from
// dir, or "" for a bare name, which the shell finds on PATH.
func programPath(word, dir string, posix bool) string {
	if !strings.ContainsAny(word, `/\`) {
		return ""
	}
	path, _ := resolvePath(dir, word, posix)
	return path
}

// isOther reports whether program, a path from programPath, names a file
// other than self, the installed bot-sessions. A path that can't be read
// counts as other, because the hook can't tell which program runs.
func isOther(program, self string) bool {
	if program == "" {
		return false
	}
	x, err := os.Stat(program)
	y, e := os.Stat(self)
	return err != nil || e != nil || !os.SameFile(x, y)
}

// withProgram adds program's path to prompt, after its first line, when
// program is other than self.
func withProgram(prompt, program, self string) string {
	if !isOther(program, self) {
		return prompt
	}
	head, rest, found := strings.Cut(prompt, "\n")
	head += "\nProgram: " + program
	if found {
		head += "\n" + rest
	}
	return head
}

func isProgram(word, name string) bool {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(word, `\`, "/")))
	return base == name || base == name+".exe"
}

// mayTakeValue reports whether the flag word may take the next word as its
// value. positionals uses it to skip flag values.
func mayTakeValue(word string, boolFlags []string) bool {
	return strings.HasPrefix(word, "-") && !strings.Contains(word, "=") && !slices.Contains(boolFlags, word) &&
		(strings.HasPrefix(word, "--") || len(word) == 2)
}

// positionals returns the arguments after the subcommand that aren't flags
// or flag values. A flag's value is assumed to follow it unless the flag is
// in boolFlags.
func positionals(args []string, boolFlags ...string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return append(out, args[i+1:]...)
		case strings.HasPrefix(a, "-"):
			if mayTakeValue(a, boolFlags) {
				i++
			}
		default:
			out = append(out, a)
		}
	}
	return out
}

// argWarnings returns a Warning line when the shell expands one of c's
// words from index first on, and one when PowerShell splits one of them at a
// ". effect says what the command may do instead.
func argWarnings(c shellCommand, first int, effect string) []string {
	var warnings []string
	if c.expandsFrom(first) {
		warnings = append(warnings, "the shell expands some of the arguments, and bot-sessions shows them unexpanded, so the command may "+effect)
	}
	if c.splitsFrom(first) {
		warnings = append(warnings, "PowerShell splits an argument that holds a double quote, so the command may "+effect)
	}
	return warnings
}

// botSessionsDir is the folder that bot-sessions runs in, after its -C
// options.
type botSessionsDir struct {
	dir string
	// start is the index of the first word after bot-sessions.
	start int
	// unresolved is a -C folder that cygpath couldn't convert.
	unresolved string
}

// skipDirs reads the -C DIR pairs in c from index j, as bot-sessions itself
// does, and returns the index after them.
func (d *botSessionsDir) skipDirs(c shellCommand, j int, posix bool) int {
	d.start = j
	for j+1 < len(c.words) && c.words[j] == "-C" && !c.changes(j) {
		var ok bool
		if d.dir, ok = resolvePath(d.dir, c.words[j+1], posix); !ok && d.unresolved == "" {
			d.unresolved = c.words[j+1]
		}
		j += 2
	}
	return j
}

// botSessionsCall is a bot-sessions command that botSessionsSubArgs finds.
type botSessionsCall struct {
	botSessionsDir
	// first is the first argument's index.
	first int
}

// commandWord matches a word that Cobra may read as a command's name.
var commandWord = regexp.MustCompile(`^[A-Za-z][\w-]*$`)

// botSessionsCalls finds each bot-sessions program word in c, run from dir.
// Each call's first is the index after the command word, the first word
// after the -C DIR pairs.
func botSessionsCalls(c shellCommand, dir string, posix bool) []botSessionsCall {
	var calls []botSessionsCall
	for i, w := range c.words {
		if !isProgram(w, "bot-sessions") {
			continue
		}
		call := botSessionsCall{botSessionsDir: botSessionsDir{dir: dir}}
		call.first = call.skipDirs(c, i+1, posix) + 1
		calls = append(calls, call)
	}
	return calls
}

// gitArgs finds git in words and returns the folder git runs in, which -C
// sets, the subcommand and the arguments after it.
func gitArgs(words []string, dir string, posix bool) (gitDir, sub string, args []string, ok bool) {
	for i, w := range words {
		if !isProgram(w, "git") {
			continue
		}
		args := words[i+1:]
		for len(args) > 0 && strings.HasPrefix(args[0], "-") {
			if (args[0] == "-C" || args[0] == "-c") && len(args) > 1 {
				if args[0] == "-C" {
					dir, _ = resolvePath(dir, args[1], posix)
				}
				args = args[1:]
			}
			args = args[1:]
		}
		if len(args) == 0 {
			return "", "", nil, false
		}
		return dir, args[0], args[1:], true
	}
	return "", "", nil, false
}

// gitPaths returns the paths, relative to git's folder, that git checkout,
// restore or switch may change. whole is set when the hook can't tell which
// files change, such as when git checkout may name a branch or a path.
func gitPaths(sub string, args []string) (paths []string, whole bool) {
	switch sub {
	case "switch":
		return nil, true
	case "checkout":
		// Before --, git checkout may name a commit or a path.
		i := slices.Index(args, "--")
		if i < 0 {
			return nil, true
		}
		return args[i+1:], false
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return append(paths, args[i+1:]...), false
		case strings.HasPrefix(a, "--pathspec-from-file"):
			return nil, true
		case a == "-s" || a == "--source":
			i++
		case strings.HasPrefix(a, "-"):
		default:
			paths = append(paths, a)
		}
	}
	return paths, false
}

// gitChanges marks the files that git checkout, restore or switch changes.
// A change that the hook can't narrow covers the worktree. --show-cdup names
// the worktree relative to git's folder, so the mark keeps the form of the
// line's paths, where --show-toplevel may give a long or resolved form.
func (g *lineWalk) gitChanges(c shellCommand, dir string) {
	gitDir, sub, args, ok := gitArgs(c.words, dir, !g.ps)
	if !ok || (sub != "checkout" && sub != "restore" && sub != "switch") {
		return
	}
	paths, whole := gitPaths(sub, args)
	// Git expands globs and pathspec magic, such as :/, which the hook can't
	// resolve to files.
	whole = whole || slices.ContainsFunc(paths, func(p string) bool {
		return strings.ContainsAny(p, "*?[") || strings.HasPrefix(p, ":")
	})
	if !whole {
		for _, p := range paths {
			g.markChanged(gitDir, p)
		}
		return
	}
	g.markChanged(gitDir, ".")
	if up, err := (git.Git{}).Output(gitDir, "rev-parse", "--show-cdup"); err == nil && up != "" {
		g.markChanged(gitDir, filepath.FromSlash(up))
	}
}
