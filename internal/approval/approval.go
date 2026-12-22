package approval

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/issueprompt"
	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
	"github.com/joshwlivingston/bot-sessions/internal/prdraft"
	"github.com/joshwlivingston/bot-sessions/internal/roborev"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/pflag"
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
// sees the warning. The hook also denies bot-sessions build, approve and N on
// every run while the turn's chat lacks the plan in plans/N.draft.md, unless
// the command runs without a prompt. The hook denies a command whose title or body it can't read on every run,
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
	// Drafts are the plans that the command approves, which the chat must
	// show. A command that runs without a prompt leaves it empty.
	Drafts []chatcheck.Draft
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
	// A denial from the walk takes priority over the issue-creation denial.
	if denial := session.DenyIssueCreate(mode); d.creates && denial != "" && d.Denial == "" {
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

// autoTargets resolves only whether the command that call runs, one that
// the hook describes without a resolver, runs without a prompt. The command
// asks when its words may expand.
func autoTargets(resolve Resolver, c shellCommand, call botSessionsCall) Targets {
	if resolve == nil || c.changesFrom(call.start) || call.first-1 >= len(c.words) {
		return Targets{}
	}
	t, err := resolve(call.dir, c.words[call.first-1:])
	if err != nil {
		return Targets{}
	}
	return Targets{Auto: t.Auto}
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
		add := func(at botSessionsDir, first int, prompt string, targets Targets, drafts ...chatcheck.Draft) {
			if prompt == "" {
				return
			}
			if targets.Details != "" {
				prompt += "\n" + targets.Details
			}
			p := program(at)
			if p == "" && d.lookupChanged {
				d.Denial = denyChangedLookup
				return
			}
			prompt = withProgram(prompt, p, self)
			drafts = append(drafts, targets.Drafts...)
			d.Actions = append(d.Actions, Action{Dir: at.dir, Args: c.words[first-1:], Program: p, Prompt: prompt, Targets: targets, Drafts: drafts})
			d.drafts = append(d.drafts, drafts...)
			parts = append(parts, prompt)
		}
		issueCall, isIssue := botSessionsIssueArgs(c, dir, !powershell)
		if isIssue {
			if text, draft := g.issuePrompt(c, issueCall); text != "" {
				var drafts []chatcheck.Draft
				if draft != nil {
					drafts = append(drafts, *draft)
				}
				add(issueCall.botSessionsDir, issueCall.first, text, autoTargets(resolve, c, botSessionsCall{issueCall.botSessionsDir, issueCall.sub + 1}), drafts...)
				d.creates = true
			}
		}
		if call, ok := botSessionsSubArgs(c, dir, !powershell, "review-gate"); ok {
			add(call.botSessionsDir, call.first, reviewGatePrompt(c, call), autoTargets(resolve, c, call))
		}
		if call, ok := botSessionsNextArgs(c, dir, !powershell); ok {
			if text := nextPrompt(c, call, mode, commands); text != "" {
				var targets Targets
				if resolve != nil && !c.changesFrom(call.start) {
					targets, err = resolve(call.dir, c.words[call.first:])
					if err != nil {
						d.Denial = fmt.Sprintf("bot-sessions approval couldn't resolve the targets for bot-sessions N. %v", err)
					}
				}
				// The root command's arguments start at call.first, where a
				// subcommand's start at its name, one word before.
				add(call.botSessionsDir, call.first+1, text, targets)
			}
		}
		for _, call := range botSessionsCalls(c, dir, !powershell) {
			// A missing command word, or a flag, names the root command.
			sub, word := "", call.first-1
			if word < len(c.words) && !strings.HasPrefix(c.words[word], "-") {
				sub = c.words[word]
			}
			declared, known := commands[sub]
			switch {
			case word < len(c.words) && c.changes(word):
				// issuePrompt already asks when it reads this word as issue.
				if isIssue && issueCall.sub == word {
					continue
				}
				p := &promptLines{}
				p.add("Action", "bot-sessions "+sub)
				p.add("Warning", argWarnings(c, call.start, "run a command other than this prompt shows")...)
				p.add("Repository", upstreamRepo(call.dir))
				addArguments(p, c.words[call.first:])
				add(call.botSessionsDir, call.first, p.String(), Targets{})
				continue
			case sub == "" || issuerange.IsArg(sub):
				// botSessionsNextArgs describes bot-sessions N, and
				// bot-sessions without arguments prints the help.
				continue
			case !known:
				// The installed bot-sessions rejects a word that it lacks
				// before anything runs, and another file, such as a branch
				// build, may have the command.
				p := program(call.botSessionsDir)
				if commandWord.MatchString(sub) && (isOther(p, self) || p == "" && d.lookupChanged) {
					add(call.botSessionsDir, call.first, sessionCommandPrompt(c, call, sub, mode, commands), Targets{})
				}
				continue
			case declared.NoApproval || sub == "issue":
				continue
			}
			var targets Targets
			var drafts []chatcheck.Draft
			var text string
			if resolve != nil && !c.changesFrom(call.start) {
				targets, err = resolve(call.dir, c.words[call.first-1:])
				if err != nil {
					d.Denial = fmt.Sprintf("bot-sessions approval couldn't resolve the targets for %s. %v", sub, err)
				}
			}
			switch sub {
			case "restart":
				text = restartPrompt(c, call, mode, commands)
			case "submit":
				text, drafts = g.submitPrompt(c, call, targets)
			default:
				text = sessionCommandPrompt(c, call, sub, mode, commands)
			}
			add(call.botSessionsDir, call.first, text, targets, drafts...)
		}
		if call, ok := draftCall(c, dir, !powershell); ok && (mode == session.SetupMode || isOther(program(call.botSessionsDir), self) || program(call.botSessionsDir) == "" && d.lookupChanged) {
			targets := autoTargets(resolve, c, call)
			text := g.draftPrompt(c, call, &targets)
			add(call.botSessionsDir, call.first, text, targets)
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

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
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

// promptLines builds a permission prompt's text, one labeled line at a
// time.
type promptLines struct {
	lines []string
}

func (p *promptLines) add(label string, values ...string) {
	for _, v := range values {
		p.lines = append(p.lines, label+": "+v)
	}
}

// addText adds label on its own line and text in full below it.
func (p *promptLines) addText(label, text string) {
	// The prompt shows a carriage return as a stray character.
	text = strings.ReplaceAll(text, "\r\n", "\n")
	p.lines = append(p.lines, label+":", strings.TrimRight(text, "\r\n"))
}

func (p *promptLines) String() string {
	return strings.Join(p.lines, "\n")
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

// botIssueCall is a bot-sessions issue command that botSessionsIssueArgs
// finds.
type botIssueCall struct {
	botSessionsDir
	// sub is the issue word's index, and first is the first argument's
	// index.
	sub, first int
	// repo is the repository that a GH_REPO assignment before the command names.
	repo string
}

// botSessionsIssueArgs finds bot-sessions issue in c, run from dir. It
// skips -C DIR pairs after bot-sessions, as bot-sessions itself does. A word
// that the shell expands may be issue too.
func botSessionsIssueArgs(c shellCommand, dir string, posix bool) (botIssueCall, bool) {
	repo := ""
	for i, w := range c.words {
		if v, found := strings.CutPrefix(w, "GH_REPO="); found {
			repo = v
		}
		if !isProgram(w, "bot-sessions") {
			continue
		}
		call := botIssueCall{botSessionsDir: botSessionsDir{dir: dir}, repo: repo}
		j := call.skipDirs(c, i+1, posix)
		if j >= len(c.words) || (c.words[j] != "issue" && !c.changes(j)) {
			continue
		}
		call.sub, call.first = j, j+1
		return call, true
	}
	return botIssueCall{}, false
}

// issuePrompt describes bot-sessions issue with issueprompt.Describe,
// from what the line walk learns about c.
func (g *lineWalk) issuePrompt(c shellCommand, call botIssueCall) (string, *chatcheck.Draft) {
	warnings := argWarnings(c, call.start, "file something other than this prompt shows")
	if call.unresolved != "" {
		warnings = append(warnings, fmt.Sprintf("bot-sessions can't find the folder -C %s, because cygpath couldn't convert the path, so the repository and body may differ from this prompt", call.unresolved))
	}
	return issueprompt.Describe(issueprompt.Call{
		Args:       c.words[call.first:],
		ArgExpands: c.expands[call.first:],
		Expanded:   c.changesFrom(call.start),
		DirExpands: slices.Contains(c.expands[call.start:call.sub], true),
		Warnings:   warnings,
		EnvRepo:    call.repo,
		GhRepoSet:  g.ghRepoSet,
		Dir:        call.dir,
		Body: func(file string) (string, bool) {
			return g.fileBody(c, file, call.dir)
		},
	})
}

// findJob is a variable so tests can supply a fixed job.
var findJob = (roborev.Roborev{}).FindJob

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

// botSessionsSubArgs finds bot-sessions sub in c, run from dir, after any -C
// DIR pairs. botSessionsIssueArgs already asks when the shell expands the
// subcommand word.
func botSessionsSubArgs(c shellCommand, dir string, posix bool, sub string) (botSessionsCall, bool) {
	for i, w := range c.words {
		if !isProgram(w, "bot-sessions") {
			continue
		}
		call := botSessionsCall{botSessionsDir: botSessionsDir{dir: dir}}
		j := call.skipDirs(c, i+1, posix)
		if j < len(c.words) && !c.changes(j) && c.words[j] == sub {
			call.first = j + 1
			return call, true
		}
	}
	return botSessionsCall{}, false
}

// reviewGatePrompt describes bot-sessions review-gate --skip: the failed job
// that the gate stops blocking on. It returns "" for a command without
// --skip, and for help, because those leave the gate as it is.
func reviewGatePrompt(c shellCommand, call botSessionsCall) string {
	args := c.words[call.first:]
	expanded := c.changesFrom(call.start)
	// Cobra parses the command's flags with pflag too.
	flags := pflag.NewFlagSet("review-gate", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Bool("branch", false, "")
	skip := flags.Int("skip", 0, "")
	help := flags.BoolP("help", "h", false, "")
	err := flags.Parse(args)
	if err == nil && !expanded && (*help || !flags.Changed("skip")) {
		return ""
	}
	p := &promptLines{}
	p.add("Action", "bot-sessions review-gate --skip")
	p.add("Repository", upstreamRepo(call.dir))
	p.add("Warning", argWarnings(c, call.start, "skip a job other than this prompt shows")...)
	if call.unresolved != "" {
		p.add("Warning", fmt.Sprintf("bot-sessions can't find the folder -C %s, because cygpath couldn't convert the path, so the job may differ from this prompt", call.unresolved))
	}
	switch {
	case err != nil && expanded:
		p.add("Problem", fmt.Sprintf("the arguments as written don't parse (%v)", err))
		return p.String()
	case err != nil:
		p.add("Problem", fmt.Sprintf("the arguments don't parse (%v), so the command skips nothing", err))
		return p.String()
	case !flags.Changed("skip"):
		p.add("Problem", "the arguments as written lack --skip, but the expanded command may skip a job")
		return p.String()
	}
	p.add("Job", fmt.Sprint(*skip))
	job, err := findJob(call.dir, *skip)
	if err != nil {
		p.add("Problem", fmt.Sprintf("bot-sessions can't look the job up (%v)", err))
		return p.String()
	}
	p.add("Ref", job.GitRef)
	if n, ok := strings.CutPrefix(filepath.Base(job.WorktreePath), "issue-"); ok && isDigits(n) {
		p.add("Issue", "#"+n)
	}
	p.add("Error", roborev.ErrorLine(job.Error))
	return p.String()
}

// isNextArg reports whether word, the first word after bot-sessions and its
// -C DIR pairs, runs bot-sessions N: a flag, an issue number, a range or a
// draft label.
func isNextArg(word string) bool {
	return strings.HasPrefix(word, "-") || issuerange.IsArg(word)
}

// botSessionsNextArgs finds bot-sessions N in c, run from dir: a call whose
// first word after any -C DIR pairs is a flag, an issue number, a range or a
// draft label, and whose first word after the flags is an issue number, a
// range, a draft label or missing. Cobra runs a subcommand that follows the
// root command's flags, such as bot-sessions --agent codex plan 14.
// botSessionsIssueArgs already asks when the shell expands the first word.
func botSessionsNextArgs(c shellCommand, dir string, posix bool) (botSessionsCall, bool) {
	for i, w := range c.words {
		if !isProgram(w, "bot-sessions") {
			continue
		}
		call := botSessionsCall{botSessionsDir: botSessionsDir{dir: dir}}
		j := call.skipDirs(c, i+1, posix)
		if j < len(c.words) && !c.changes(j) && isNextArg(c.words[j]) && runsRoot(c, j) {
			call.first = j
			return call, true
		}
	}
	return botSessionsCall{}, false
}

// rootValueFlags are the root command's flags that take a value in the next
// word.
var rootValueFlags = []string{"-C", "-m", "--mode", "--agent", "--agent-args", "--auto"}

// runsRoot reports whether Cobra runs the root command for the words of c
// from first on: whether the first word after the flags and their values is
// an issue number, a range, a draft label, or missing. A word that the shell
// expands counts as an issue number, and the prompt warns about it.
func runsRoot(c shellCommand, first int) bool {
	for k := first; k < len(c.words); k++ {
		w := c.words[k]
		switch {
		case c.changes(k):
			return true
		case w == "--":
			return k+1 >= len(c.words) || c.changes(k+1) || issuerange.IsArg(c.words[k+1])
		case slices.Contains(rootValueFlags, w):
			k++
		case !strings.HasPrefix(w, "-"):
			return issuerange.IsArg(w)
		}
	}
	return true
}

// nextPrompt describes bot-sessions N, which runs each issue's next
// workflow step: the repository and each argument, with issue numbers as
// #N. It returns "" for --help, --version and a dry run, which print text
// and act on nothing.
func nextPrompt(c shellCommand, call botSessionsCall, mode string, commands Commands) string {
	args, expanded := c.words[call.first:], c.changesFrom(call.start)
	flags := nextFlags()
	parsed := flags.Parse(args) == nil
	help, _ := flags.GetBool("help")
	version, _ := flags.GetBool("version")
	if !expanded && (parsed && (help || version) || previewsNext(args)) {
		return ""
	}
	p := &promptLines{}
	p.add("Action", "bot-sessions N (the next workflow step)")
	p.add("Warning", argWarnings(c, call.start, "act on something other than this prompt shows")...)
	if call.unresolved != "" {
		p.add("Warning", fmt.Sprintf("bot-sessions can't find the folder -C %s, because cygpath couldn't convert the path, so the repository may differ from this prompt", call.unresolved))
	}
	p.add("Repository", upstreamRepo(call.dir))
	addArguments(p, args)
	addHandOff(p, "", mode, commands)
	return p.String()
}

// nextFlags is the root command's flag set without -C. Cobra parses the root
// command's flags with pflag too.
func nextFlags() *pflag.FlagSet {
	flags := pflag.NewFlagSet("bot-sessions", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.BoolP("help", "h", false, "")
	flags.BoolP("version", "v", false, "")
	flags.StringP("mode", "m", "", "")
	flags.BoolP("all", "a", false, "")
	flags.BoolP("yes", "y", false, "")
	flags.BoolP("dry-run", "n", false, "")
	flags.Bool("issues-only", false, "")
	flags.Bool("prs-only", false, "")
	flags.String("agent", "", "")
	flags.String("agent-args", "", "")
	flags.String("auto", "", "")
	return flags
}

// previewsNext reports whether args, the arguments after bot-sessions and
// its -C options, run bot-sessions N as a dry run, which prints each step and
// runs none. A word that names a subcommand, or a flag that the root command
// lacks, means bot-sessions may run something else.
func previewsNext(args []string) bool {
	flags := nextFlags()
	if flags.Parse(args) != nil {
		return false
	}
	if dry, _ := flags.GetBool("dry-run"); !dry {
		return false
	}
	for _, a := range flags.Args() {
		if !issuerange.IsArg(a) {
			return false
		}
	}
	return true
}

// addHandOff says when a session that runs bot-sessions sub hands its tab
// to the command. sub is "" for bot-sessions N. bot-sessions end hands off
// only when it names the session. Outside a session, the command runs at
// once.
func addHandOff(p *promptLines, sub, mode string, commands Commands) {
	if mode == "" || !commands[sub].HandOff {
		return
	}
	if sub == "end" {
		p.add("Session", "when the command names this session, its step is done and no other command waits for its tab, the session closes after this turn and the command runs in its tab; otherwise the command runs at once")
		return
	}
	p.add("Session", "when this session's step is done and no other command waits for its tab, the session closes after this turn and the command runs in its tab; otherwise the command runs at once")
}

// draftCall finds bot-sessions draft in c, run from dir.
func draftCall(c shellCommand, dir string, posix bool) (botSessionsCall, bool) {
	return botSessionsSubArgs(c, dir, posix, "draft")
}

// draftPrompt describes bot-sessions draft in a setup session: the
// repository and the message, or the file and its text. A setup session
// proposes a draft session for each change, and the maintainer picks which
// ones open. It returns "" for --help, which opens nothing.
func (g *lineWalk) draftPrompt(c shellCommand, call botSessionsCall, targets *Targets) string {
	args := c.words[call.first:]
	expanded := c.changesFrom(call.start)
	// Cobra parses the command's flags with pflag too.
	flags := pflag.NewFlagSet("draft", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	file := flags.String("file", "", "")
	agentName := flags.String("agent", "", "")
	agentArgs := flags.String("agent-args", "", "")
	help := flags.BoolP("help", "h", false, "")
	err := flags.Parse(args)
	if err == nil && *help && !expanded {
		return ""
	}
	messages := flags.Args()
	p := &promptLines{}
	p.add("Action", "bot-sessions draft")
	p.add("Warning", argWarnings(c, call.start, "draft something other than this prompt shows")...)
	if call.unresolved != "" {
		p.add("Warning", fmt.Sprintf("bot-sessions can't find the folder -C %s, because cygpath couldn't convert the path, so the repository may differ from this prompt", call.unresolved))
	}
	p.add("Repository", upstreamRepo(call.dir))
	if *agentName != "" {
		p.add("Agent", *agentName)
	}
	if *agentArgs != "" {
		p.add("Agent flags", *agentArgs)
	}
	// runDraft refuses the same arguments.
	switch {
	case err != nil:
		p.add("Problem", fmt.Sprintf("the arguments don't parse (%v)", err))
	case *file != "" && len(messages) > 0:
		p.add("Problem", "the command gives a message and --file, and bot-sessions draft refuses both")
	case len(messages) > 1:
		p.add("Problem", fmt.Sprintf("the command gives %d messages, and bot-sessions draft takes one", len(messages)))
	case *file == "" && len(messages) == 0:
		p.add("Problem", "the command lacks a message and --file, and bot-sessions draft refuses it")
	case *file != "":
		p.add("File", *file)
		text, known := g.fileBody(c, *file, call.dir)
		targets.Files = map[string]string{}
		if path, ok := resolvePath(call.dir, *file, !g.ps); ok && known {
			targets.Files[path] = text
		}
		p.addText("Message", text)
	default:
		p.addText("Message", messages[0])
	}
	return p.String()
}

// sessionCommandPrompt describes bot-sessions sub, a command that asks,
// other than issue, restart and submit, which restartPrompt and submitPrompt
// describe: the repository and each
// argument, with issue numbers as #N. It returns ""
// for --help, which acts on nothing.
func sessionCommandPrompt(c shellCommand, call botSessionsCall, sub, mode string, commands Commands) string {
	p := &promptLines{}
	p.add("Action", "bot-sessions "+sub)
	args, dir := c.words[call.first:], call.dir
	expanded := c.changesFrom(call.start)
	p.add("Warning", argWarnings(c, call.start, "act on something other than this prompt shows")...)
	if call.unresolved != "" {
		p.add("Warning", fmt.Sprintf("bot-sessions can't find the folder -C %s, because cygpath couldn't convert the path, so the repository may differ from this prompt", call.unresolved))
	}
	// Cobra parses the help flag with pflag too.
	flags := pflag.NewFlagSet(sub, pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	help := flags.BoolP("help", "h", false, "")
	if flags.Parse(args) == nil && *help && !expanded {
		return ""
	}
	p.add("Repository", upstreamRepo(dir))
	addArguments(p, args)
	addHandOff(p, sub, mode, commands)
	return p.String()
}

// draftFile is the text of the draft at path, or else problem says why the hook
// can't read it. A draft that an earlier command in the line writes has the
// text that command writes. A written file with the draft's name, under
// another form of its path, leaves the text unknown.
func (g *lineWalk) draftFile(path string) (text, problem string) {
	if w, ok := g.writtenAt(path); ok {
		if w.known {
			return w.text, ""
		}
		return "", "an earlier command in the line writes it, and the prompt can't show what it writes"
	}
	for written := range g.written {
		if strings.EqualFold(filepath.Base(written), filepath.Base(path)) {
			return "", "an earlier command in the line writes " + written + ", which may be the draft"
		}
	}
	for _, changed := range g.changed {
		if strings.EqualFold(filepath.Base(changed), filepath.Base(path)) || covers(strings.ToLower(changed), strings.ToLower(path)) {
			return "", "an earlier command in the line changes " + changed + ", which may hold the draft"
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Sprintf("%s can't be read", path)
	}
	return string(data), ""
}

// upstreamRepo names the repository that bot-sessions acts on in dir: the
// upstream remote's when it exists, and origin's otherwise. bot-sessions
// sets GH_REPO itself.
func upstreamRepo(dir string) string {
	remote := "origin"
	if hasRemote(dir, "upstream") {
		remote = "upstream"
	}
	if r := (git.Git{}).RemoteRepo(dir, remote); r != "" {
		return r + " (from the " + remote + " remote)"
	}
	return "unknown; the " + remote + " remote in " + dir + " names no GitHub repository"
}

func hasRemote(dir, name string) bool {
	remotes, err := (git.Git{}).Remotes(dir)
	return err == nil && slices.Contains(remotes, name)
}

// addArguments shows each argument, with issue numbers as #N.
func addArguments(p *promptLines, args []string) {
	var arguments []string
	for _, a := range args {
		arguments = append(arguments, issueRef(a))
	}
	if len(arguments) == 0 {
		arguments = append(arguments, "none")
	}
	p.add("Arguments", strings.Join(arguments, ", "))
	for i, a := range args {
		list, ok := strings.CutPrefix(a, "--auto=")
		if a == "--auto" && i+1 < len(args) {
			list, ok = args[i+1], true
		}
		if !ok {
			continue
		}
		if strings.TrimSpace(list) == "" {
			list = "none; every command asks"
		}
		p.add("Auto", "for each issue, these commands run without a prompt: "+list)
	}
}

// submitPrompt describes bot-sessions submit: the repository, and for each
// issue the branch, the remote it is pushed to, and the pull request title
// and body from the issue's draft. drafts holds each title and body for the
// chat check. A draft that the hook can't find is unknown, so the hook denies the
// call. It returns "" for --help, which submits nothing.
func (g *lineWalk) submitPrompt(c shellCommand, call botSessionsCall, targets Targets) (string, []chatcheck.Draft) {
	args := c.words[call.first:]
	expanded := c.changesFrom(call.start)
	// Cobra parses the command's flags with pflag too.
	flags := pflag.NewFlagSet("submit", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	all := flags.BoolP("all", "a", false, "")
	flags.Bool("issues-only", false, "")
	flags.Bool("prs-only", false, "")
	help := flags.BoolP("help", "h", false, "")
	err := flags.Parse(args)
	if err == nil && *help && !expanded {
		return "", nil
	}
	dir := call.dir
	p := &promptLines{}
	p.add("Action", "bot-sessions submit")
	p.add("Warning", argWarnings(c, call.start, "submit something other than this prompt shows")...)
	if call.unresolved != "" {
		p.add("Warning", fmt.Sprintf("bot-sessions can't find the folder -C %s, because cygpath couldn't convert the path, so the repository may differ from this prompt", call.unresolved))
	}
	repo := upstreamRepo(dir)
	p.add("Repository", repo)
	addArguments(p, args)
	unknown := func(source string) (string, []chatcheck.Draft) {
		return p.String(), []chatcheck.Draft{{Action: "bot-sessions submit", Repo: repo, Titles: []chatcheck.Text{{Source: source}}}}
	}
	switch {
	case err != nil:
		p.add("Problem", fmt.Sprintf("the arguments don't parse (%v)", err))
		return p.String(), nil
	case expanded:
		return unknown("comes from arguments that the shell expands")
	}
	paths, err := (git.Git{}).WorktreePaths(dir)
	if err != nil {
		p.add("Problem", fmt.Sprintf("bot-sessions can't find the main worktree (%v)", err))
		return unknown("comes from a main worktree that bot-sessions can't find")
	}
	root := filepath.FromSlash(paths[0])
	// bot-sessions opens issue n's worktree in this folder. Git in a folder
	// that it doesn't list acts on the main checkout.
	worktree := func(n int) (string, bool) {
		wt := session.IssueDir(root, n)
		return wt, slices.ContainsFunc(paths, func(p string) bool {
			a, b := filepath.Clean(filepath.FromSlash(p)), filepath.Clean(wt)
			return a == b || goos == "windows" && strings.EqualFold(a, b)
		})
	}
	numbers := targets.Issues
	if numbers == nil {
		if *all {
			// --all names each recorded build or review session with a draft.
			// Each such session has a worktree, and an ended one has none.
			files, _ := filepath.Glob(filepath.Join(root, prdraft.Dir, "*.pr.md"))
			for _, f := range files {
				n, err := strconv.Atoi(strings.TrimSuffix(filepath.Base(f), ".pr.md"))
				if _, listed := worktree(n); err == nil && listed {
					numbers = append(numbers, n)
				}
			}
			slices.Sort(numbers)
		}
		for _, a := range flags.Args() {
			n, err := strconv.Atoi(a)
			if !isDigits(a) || err != nil {
				return unknown("comes from a range, whose issues bot-sessions can't list without GitHub")
			}
			numbers = append(numbers, n)
		}
	}
	pushRemote := "origin"
	if hasRemote(dir, "fork") {
		pushRemote = "fork"
	}
	if r := (git.Git{}).RemoteRepo(dir, pushRemote); r != "" {
		pushRemote += " (" + r + ")"
	}
	var drafts []chatcheck.Draft
	for _, n := range numbers {
		p.add("Issue", fmt.Sprintf("#%d", n))
		branch := "(git lists no worktree for #" + strconv.Itoa(n) + ", so submit stops for it)"
		if wt, listed := worktree(n); listed {
			if b, err := (git.Git{}).Output(wt, "symbolic-ref", "-q", "--short", "HEAD"); err == nil && b != "" {
				branch = b
			} else {
				branch = "(" + wt + " is detached, so submit stops for #" + strconv.Itoa(n) + ")"
			}
		}
		p.add("Push", branch+" to "+pushRemote)
		path := filepath.Join(root, filepath.FromSlash(prdraft.Path(n)))
		text, problem := g.draftFile(path)
		if problem != "" {
			p.add("Draft", "("+problem+")")
			// A number without a draft can name a pull request, whose issues'
			// drafts the hook can't find.
			drafts = append(drafts, chatcheck.Draft{Action: "bot-sessions submit", Repo: repo, Titles: []chatcheck.Text{{Source: "comes from " + path + ", which bot-sessions can't read: " + problem}}})
			continue
		}
		if targets.Files != nil {
			targets.Files[path] = text
		}
		title, body, err := prdraft.Parse([]byte(text))
		if err != nil {
			p.add("Draft", fmt.Sprintf("(%s: %v; submit stops for #%d before it pushes)", path, err, n))
			continue
		}
		p.add("Title", title)
		p.addText("Body", body)
		drafts = append(drafts, chatcheck.Draft{Action: "bot-sessions submit", Repo: repo, Titles: []chatcheck.Text{{Text: title, Known: true}}, Bodies: []chatcheck.Text{{Text: body, Known: true}}})
	}
	return p.String(), drafts
}

// issueRef shows an issue number as #N, and a range FIRST:LAST by its ends.
// The hook can't tell which numbers inside a range name issues without asking
// GitHub. A malformed range shows as written, because the command rejects it.
func issueRef(arg string) string {
	if isDigits(arg) {
		return "#" + arg
	}
	if r, isRange, err := issuerange.Parse(arg); isRange && err == nil {
		return fmt.Sprintf("issues #%d to #%d", r.First, r.Last)
	}
	return arg
}

// restartPrompt describes bot-sessions restart: the folder, each number,
// the new mode, what --fresh discards and the reason. A restart ends a
// session, so it asks even though it writes nothing to GitHub. It returns ""
// for help, which restarts nothing.
func restartPrompt(c shellCommand, call botSessionsCall, currentMode string, commands Commands) string {
	args := c.words[call.first:]
	expanded := c.changesFrom(call.start)
	// Cobra parses the command's flags with pflag too.
	flags := pflag.NewFlagSet("restart", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	mode := flags.StringP("mode", "m", "", "")
	fresh := flags.Bool("fresh", false, "")
	flags.BoolP("all", "a", false, "")
	flags.Bool("issues-only", false, "")
	flags.Bool("prs-only", false, "")
	flags.String("agent", "", "")
	flags.String("agent-args", "", "")
	reason := flags.String("reason", "", "")
	help := flags.BoolP("help", "h", false, "")
	err := flags.Parse(args)
	if err == nil && *help && !expanded {
		return ""
	}
	p := &promptLines{}
	p.add("Action", "bot-sessions restart")
	p.add("Warning", argWarnings(c, call.start, "restart something other than this prompt shows")...)
	if call.unresolved != "" {
		p.add("Warning", fmt.Sprintf("bot-sessions can't find the folder -C %s, because cygpath couldn't convert the path", call.unresolved))
	}
	p.add("Repository", upstreamRepo(call.dir))
	p.add("Folder", call.dir)
	if err != nil {
		p.add("Problem", fmt.Sprintf("the arguments don't parse (%v)", err))
		return p.String()
	}
	addHandOff(p, "restart", currentMode, commands)
	var numbers []string
	for _, a := range flags.Args() {
		numbers = append(numbers, issueRef(a))
	}
	p.add("Numbers", strings.Join(numbers, ", "))
	if *mode == "" {
		p.add("Mode", "each session's current mode")
	} else {
		p.add("Mode", *mode)
	}
	st, _ := session.Lookup(*mode)
	switch {
	case *fresh && st != nil && st.StartsOver():
		p.add("Fresh", "yes: each worktree is recreated from the default branch, and its branch checkout, uncommitted files and plan files are discarded")
	case *fresh:
		p.add("Problem", "--fresh needs --mode plan, so the command restarts nothing")
	}
	if *reason != "" {
		p.addText("Reason", *reason)
	}
	return p.String()
}

// fileBody is the text that bot-sessions issue reads from file, or a line that says why the
// prompt can't show it. known reports whether the hook read the text.
func (g *lineWalk) fileBody(c shellCommand, file, dir string) (text string, known bool) {
	if file == "-" {
		if c.hasStdin {
			return c.stdin, true
		}
		return "(read from standard input, which the prompt can't show)", false
	}
	path, ok := resolvePath(dir, file, !g.ps)
	if !ok {
		return fmt.Sprintf("(bot-sessions can't find %s, because cygpath couldn't convert the path)", file), false
	}
	if w, ok := g.writtenAt(path); ok {
		if w.known {
			return w.text, true
		}
		return fmt.Sprintf("(an earlier command in the line writes %s, and the prompt can't show what it writes)", path), false
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Sprintf("(%s is missing)", path), false
	}
	if err != nil {
		return fmt.Sprintf("(%s can't be read: %v)", path, err), false
	}
	return string(data), true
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

// Matches compares the arguments the shell actually delivered and the
// current repository, selection and drafts with the approved invocation.
// Quote each argv element literally so shell metacharacters stay data. self
// is the installed bot-sessions, and the session's broker checks that the
// running program is a.Program.
func Matches(a Action, self string, commands Commands, dir string, args []string, mode string, resolve Resolver) bool {
	if len(args) == 0 || !slices.Equal(args, a.Args) {
		return false
	}
	if args[0] == "issue" {
		if session.DenyIssueCreate(mode) != "" || len(a.Drafts) != 1 || len(a.Drafts[0].Bodies) != 1 {
			return false
		}
		// runIssue checks the bytes on stdin immediately before filing.
		stdin := a.Drafts[0].Bodies[0]
		prompt, draft := issueprompt.Describe(issueprompt.Call{
			Args: args[1:], ArgExpands: make([]bool, len(args)-1), Dir: dir,
			Body: func(file string) (string, bool) {
				return (&lineWalk{}).fileBody(shellCommand{stdin: stdin.Text, hasStdin: stdin.Known}, file, dir)
			},
		})
		return withProgram(prompt, a.Program, self) == a.Prompt && reflect.DeepEqual(draft, &a.Drafts[0])
	}
	quote := func(word string) string { return "'" + strings.ReplaceAll(word, "'", "'\\''") + "'" }
	words := []string{"bot-sessions"}
	if a.Program != "" {
		words[0] = quote(a.Program)
	}
	for _, arg := range args {
		words = append(words, quote(arg))
	}
	d := Evaluate(strings.Join(words, " "), "", dir, mode, self, commands, resolve)
	if d.Denial != "" || len(d.Actions) != 1 {
		return false
	}
	got := d.Actions[0]
	return got.Program == a.Program && got.Prompt == a.Prompt && reflect.DeepEqual(got.Targets, a.Targets) && reflect.DeepEqual(got.Drafts, a.Drafts)
}
