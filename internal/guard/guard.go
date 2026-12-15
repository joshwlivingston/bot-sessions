package guard

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/issueflags"
	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
	"github.com/joshwlivingston/bot-sessions/internal/roborev"
	"github.com/spf13/pflag"
)

// goos is runtime.GOOS. Tests replace it to act as Windows.
var goos = runtime.GOOS

// ModeEnv names the environment variable that holds the session's mode:
// plan, build, review or draft. The session wrapper sets it on Claude Code, and
// hooks inherit Claude Code's environment, which the agent's shell can't
// change.
const ModeEnv = "BOT_SESSIONS_MODE"

// denyCreate is guard's message when a session other than a draft session
// tries to file an issue.
const denyCreate = `Only a session that bot-sessions draft opens can file an issue. Run bot-sessions draft "<the finding>", or bot-sessions draft --file <path>, and keep working.`

// Run makes Claude Code ask before a shell command writes to GitHub,
// and shows the full text that each write sends. The permission prompt is
// the only approval. Guard denies a write whose title or body the current
// turn's chat lacks, and a body counts only inside a fenced code block.
// A skill's shell command can't ask, so guard blocks it.
// Any input guard can't read asks too, because a GitHub write must never
// pass unseen.
//
// Run reads the hook input from stdin and returns the exit code.
func Run(stdin io.Reader, stdout, stderr io.Writer) int {
	in, err := claude.ReadToolUse(stdin)
	if err != nil {
		return guardAsk(in, fmt.Sprintf("bot-sessions guard couldn't read the hook input (%v), so it asks for every command.", err), stdout, stderr)
	}
	if !in.HasCommand {
		return guardAsk(in, "bot-sessions guard found no command in the tool input, so it asks.\n\nTool input:\n"+in.ToolInput, stdout, stderr)
	}
	psExe := ""
	if in.Tool == "PowerShell" {
		psExe = toolPowerShell()
	}
	reason, drafts, creates := guardReason(in.Command, psExe, in.Cwd)
	if creates && os.Getenv(ModeEnv) != "draft" {
		return guardDeny(in, denyCreate, stdout, stderr)
	}
	if reason == "" {
		return 0
	}
	if len(drafts) > 0 {
		chat, err := claude.TurnTexts(in.TranscriptPath)
		if in.TranscriptPath == "" || err != nil {
			return guardAsk(in, noChatWarning+"\n\n"+reason, stdout, stderr)
		}
		if missing, unread := unshown(drafts, chat); missing != "" {
			msg := denyUnshown
			if unread {
				msg += " " + denyUnread
			}
			return guardDeny(in, msg+"\n\n"+missing, stdout, stderr)
		}
	}
	return guardAsk(in, reason, stdout, stderr)
}

// noChatWarning starts the prompt when guard can't read the transcript.
const noChatWarning = "Warning: guard can't read the session's chat, so it didn't check that the draft was shown"

// denyUnshown is guard's message when the chat in the current turn lacks a
// write's title or body. The permission prompt can cut off a long body, so
// the chat is where the maintainer reads it.
const denyUnshown = "bot-sessions guard blocked this write, because the chat in this turn doesn't show its exact title and body. Show the draft as the rules describe: the repository, the title on its own line, and the body in a fenced code block. Then run the command again in the same turn."

// denyUnread follows denyUnshown when guard can't read a title or body, so
// no chat can show it.
const denyUnread = "bot-sessions guard can't read a title or body that the shell expands, that comes from standard input, or that comes from a file it can't read. Pass each one as quoted text, or write the body to a file first: in Bash with a quoted here-document, or in PowerShell with an @'...'@ here-string piped to Set-Content."

// draft is the text that one GitHub write sends, which the chat must show
// before the write runs.
type draft struct {
	action, repo string
	titles       []draftText
	bodies       []draftText
}

type draftText struct {
	text string
	// known is false when guard can't read the text, such as a variable,
	// unknown standard input or a missing file.
	known bool
	// source names where an unknown text comes from when the shell isn't the
	// cause, such as gh pr create --fill.
	source string
}

// unshown describes each draft whose title or body chat's messages lack, or
// returns "" when they show them all. A title counts anywhere in a message. A
// body counts only inside one fenced code block, because chat renders prose
// as markdown, which hides link targets and HTML comments. unread reports
// whether guard couldn't read one of them.
func unshown(drafts []draft, chat []string) (missing string, unread bool) {
	var blocks []string
	for i, message := range chat {
		chat[i] = strings.ReplaceAll(message, "\r\n", "\n")
		blocks = append(blocks, codeBlocks(chat[i])...)
	}
	check := func(label string, texts []draftText, places []string) string {
		for _, t := range texts {
			if !t.known && t.source != "" {
				return label + ", which " + t.source
			}
			if !t.known {
				unread = true
				return label + ", which guard can't read"
			}
		}
		for _, t := range texts {
			text := strings.TrimSpace(strings.ReplaceAll(t.text, "\r\n", "\n"))
			if !slices.ContainsFunc(places, func(p string) bool { return strings.Contains(p, text) }) {
				return label
			}
		}
		return ""
	}
	if len(blocks) == 0 {
		// An empty body needs no block to show it.
		blocks = []string{""}
	}
	var parts []string
	for _, d := range drafts {
		var lacks []string
		for _, m := range []string{check("title", d.titles, chat), check("body", d.bodies, blocks)} {
			if m != "" {
				lacks = append(lacks, m)
			}
		}
		if len(lacks) > 0 {
			parts = append(parts, "Action: "+d.action+"\nRepository: "+d.repo+"\nMissing: "+strings.Join(lacks, "; "))
		}
	}
	return strings.Join(parts, "\n\n"), unread
}

// codeBlocks returns the content of each fenced code block in markdown, by
// the CommonMark fence rules. A fence may sit indented under a list item, so
// any indent of spaces opens one, and each content line loses up to as many
// leading spaces as its opening fence had. A fence left open runs to the end
// of markdown. An HTML comment that starts a line runs through the line that
// holds -->, and chat hides it, so a fence inside it counts as none.
func codeBlocks(markdown string) []string {
	var blocks []string
	var content []string
	var fence string // the opening fence's characters, or "" outside a block
	indent := 0
	comment := false
	for _, line := range strings.Split(markdown, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		if comment {
			comment = !strings.Contains(line, "-->")
			continue
		}
		if fence == "" {
			if strings.HasPrefix(trimmed, "<!--") {
				comment = !strings.Contains(trimmed[len("<!--"):], "-->")
				continue
			}
			if f := openingFence(trimmed); f != "" {
				fence, indent, content = f, len(line)-len(trimmed), nil
			}
			continue
		}
		if strings.HasPrefix(trimmed, fence) && strings.Trim(strings.TrimLeft(trimmed, fence[:1]), " \t") == "" {
			blocks = append(blocks, strings.Join(content, "\n"))
			fence = ""
			continue
		}
		lead := len(line) - len(trimmed)
		content = append(content, line[min(lead, indent):])
	}
	if fence != "" {
		blocks = append(blocks, strings.Join(content, "\n"))
	}
	return blocks
}

// openingFence returns the run of three or more backticks or tildes that
// opens a code block at the start of line, or "" when line opens none. A
// backtick fence's info string can't hold a backtick.
func openingFence(line string) string {
	if line == "" || (line[0] != '`' && line[0] != '~') {
		return ""
	}
	n := len(line) - len(strings.TrimLeft(line, line[:1]))
	if n < 3 || (line[0] == '`' && strings.Contains(line[n:], "`")) {
		return ""
	}
	return line[:n]
}

// guardDeny writes a deny as the hook's output. A skill's shell command is
// blocked, and reason goes to stderr.
func guardDeny(in claude.ToolUse, reason string, stdout, stderr io.Writer) int {
	if in.FromSkill() {
		fmt.Fprintln(stderr, "bot-sessions guard blocked this command. "+reason)
		return claude.BlockStatus
	}
	claude.WriteDecision(stdout, "deny", reason)
	return 0
}

// guardAsk writes an ask as the hook's output. A skill's shell command
// is blocked instead.
func guardAsk(in claude.ToolUse, reason string, stdout, stderr io.Writer) int {
	if in.FromSkill() {
		fmt.Fprintln(stderr, "A skill's shell command can't ask for approval, so bot-sessions guard blocked it. Run the command in the Bash or PowerShell tool instead.\n\n"+reason)
		return claude.BlockStatus
	}
	claude.WriteDecision(stdout, "ask", reason)
	return 0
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
// exe, with the profile loaded, because a profile may change it. It is a
// variable so tests can skip starting PowerShell.
var psArgumentPassing = func(exe string) (string, error) {
	// A profile that hangs would stall every prompt.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-NonInteractive", "-Command", "$PSNativeCommandArgumentPassing")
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
// which guard leaves unchecked, because gh and bot-sessions install as .exe
// files.
func splitsQuotes(psExe string) bool {
	switch psExe {
	case "":
		return false
	case "pwsh":
		out, err := psArgumentPassing(psExe)
		if err != nil {
			return true
		}
		lines := strings.Split(strings.TrimSpace(out), "\n")
		mode := strings.TrimSpace(lines[len(lines)-1])
		return mode != "Standard" && mode != "Windows"
	}
	return true
}

// guardReason describes each GitHub write in command, or returns "" when
// command makes none. psExe is the PowerShell program that runs command, or
// "" for a POSIX shell. drafts holds the text that each write sends, and
// creates reports whether command files an issue.
func guardReason(command, psExe, cwd string) (reason string, drafts []draft, creates bool) {
	parts, drafts, creates := guardLine(command, psExe, cwd, 0)
	return strings.Join(parts, "\n\n"), drafts, creates
}

// maxNesting limits how deep guard follows scripts inside scripts, such as
// bash -c "eval '...'".
const maxNesting = 4

// guardLine describes each GitHub write in command, one prompt text per
// write. creates reports whether a gh issue create or a bot-sessions issue
// create in command, or in a script it runs, files an issue.
func guardLine(command, psExe, cwd string, depth int) (parts []string, drafts []draft, creates bool) {
	powershell := psExe != ""
	line, err := splitCommands(command, powershell)
	if err != nil {
		if mayWrite(command) {
			return []string{fmt.Sprintf("bot-sessions guard couldn't parse this command (%v), and it may write to GitHub:\n\n%s", err, command)}, nil, mayCreate(command)
		}
		return nil, nil, mayCreate(command)
	}
	g := &lineGuard{ps: powershell, psExe: psExe, command: command, line: line, cwd: cwd, dirs: map[int][]string{}, written: map[string]writtenFile{}}
	for _, c := range line.cmds {
		c.splitsQuotes = g.splitsQuotes
		if g.changeDir(c) {
			continue
		}
		dir := g.dir(g.scopeOf(c))
		args, repo, isGh := ghArgs(c.words)
		argsAt := len(c.words) - len(args)
		changed := func() bool { return c.changesFrom(argsAt + 1) }
		if isGh && !isReadOnly(args, changed) {
			text, d := g.ghPrompt(c, args, repo, dir)
			parts = append(parts, text)
			if d != nil {
				drafts = append(drafts, *d)
			}
			creates = creates || createsIssue(args)
		}
		if call, ok := botSessionsIssueArgs(c, dir, !powershell); ok {
			if text, d := g.issuePrompt(c, call); text != "" {
				parts = append(parts, text)
				if d != nil {
					drafts = append(drafts, *d)
				}
				creates = true
			}
		}
		if call, ok := botSessionsSubArgs(c, dir, !powershell, "review-gate"); ok {
			if text := reviewGatePrompt(c, call); text != "" {
				parts = append(parts, text)
			}
		}
		for _, sub := range sessionCommands {
			if call, ok := botSessionsSubArgs(c, dir, !powershell, sub); ok {
				if text := sessionCommandPrompt(c, call, sub); text != "" {
					parts = append(parts, text)
				}
			}
		}
		if call, ok := botSessionsSubArgs(c, dir, !powershell, "restart"); ok {
			if text := restartPrompt(c, call); text != "" {
				parts = append(parts, text)
			}
		}
		// An assignment before gh lasts for that command only.
		if !isGh && setsGhRepo(c.words) {
			g.ghRepoSet = true
		}
		if gitDir, args, ok := gitPushArgs(c.words, dir, !powershell); ok {
			parts = append(parts, g.pushPrompt(c, gitDir, args))
		}
		script, inner, ok, err := innerScript(c.words, psExe)
		if !ok && err == nil {
			script, ok, err = g.shellInput(c, dir)
		}
		switch {
		case err != nil:
			parts = append(parts, fmt.Sprintf("bot-sessions guard can't read the script that this command runs (%v):\n\n%s", err, c.text))
		case ok && depth >= maxNesting:
			parts = append(parts, "bot-sessions guard stops reading scripts nested this deep:\n\n"+c.text)
		case ok:
			inParts, inDrafts, inCreates := guardLine(script, inner, dir, depth+1)
			parts = append(parts, inParts...)
			drafts = append(drafts, inDrafts...)
			creates = creates || inCreates
		}
		g.recordWrites(c, dir)
	}
	for _, text := range line.unparsed {
		creates = creates || mayCreate(text)
		if mayWrite(text) {
			parts = append(parts, "bot-sessions guard doesn't read the commands that the shell expands in this text, and it may write to GitHub:\n\n"+text)
		}
	}
	return parts, drafts, creates
}

// setsGhRepo reports whether words may set GH_REPO for the line's later
// commands. Any mention counts, because a shell has many ways to set it.
func setsGhRepo(words []string) bool {
	return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(strings.ToUpper(w), "GH_REPO") })
}

// lineGuard holds what guard learns while it walks one command line.
type lineGuard struct {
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
}

type writtenFile struct {
	text string
	// known is false when guard can't tell the text.
	known bool
}

// splitsQuotes reports whether the line's PowerShell splits an argument at
// a ". It asks PowerShell at most once per line. A line that names
// $PSNativeCommandArgumentPassing may set it to Legacy before gh runs, so it
// splits.
func (g *lineGuard) splitsQuotes() bool {
	if g.splits == nil {
		s := g.psExe != "" && strings.Contains(strings.ToLower(g.command), "psnativecommandargumentpassing") || splitsQuotes(g.psExe)
		g.splits = &s
	}
	return *g.splits
}

// scopeOf is the scope whose directory c changes and uses. PowerShell
// keeps one location for the whole line, so a block's Set-Location lasts
// after the block.
func (g *lineGuard) scopeOf(c shellCommand) int {
	if g.ps {
		return 0
	}
	return c.scope
}

// shellInput finds the script that bash or sh reads without -c: its
// standard input, or a script file written earlier in the line. A script
// file from elsewhere stays unread.
func (g *lineGuard) shellInput(c shellCommand, dir string) (string, bool, error) {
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
			return "", false, errors.New("the shell reads its script from a pipe that guard can't follow")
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
func (g *lineGuard) writtenScript(dir, file string) (string, bool, error) {
	path, ok := resolvePath(dir, file, !g.ps)
	f, found := g.written[path]
	switch {
	case !ok || !found:
		return "", false, nil
	case !f.known:
		return "", false, fmt.Errorf("an earlier command in the line writes %s, and guard can't tell what it writes", path)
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
func (g *lineGuard) dir(scope int) string {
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
func (g *lineGuard) changeDir(c shellCommand) bool {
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
// PowerShell's Set-Content, Out-File, Add-Content and Tee-Object.
func (g *lineGuard) recordWrites(c shellCommand, dir string) {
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
}

func (g *lineGuard) record(dir, path string, w writtenFile) {
	if p, ok := resolvePath(dir, path, !g.ps); ok {
		g.written[p] = w
	}
}

// appendTo adds w to a file whose text an earlier command in the line
// wrote. Guard reads files on disk only when the line leaves them as they
// are, so an append to any other file leaves its text unknown.
func (g *lineGuard) appendTo(dir, path string, w writtenFile) {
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
func (g *lineGuard) stdinText(c shellCommand) writtenFile {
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
func (g *lineGuard) literal(text string) writtenFile {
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

var knownParams = []string{"-path", "-filepath", "-literalpath", "-value", "-encoding", "-inputobject", "-width"}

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
	ghWord    = regexp.MustCompile(`(^|[\s;&|("'/\\$])gh(\.exe)?[\s"']`)
	writeWord = regexp.MustCompile(`\b(create|edit|comment|close|api|merge|delete|push|reopen|transfer|review)\b`)
	gitPush   = regexp.MustCompile(`\bgit\b[^\n]*\bpush\b`)
	botIssue  = regexp.MustCompile(`\bbot-sessions(\.exe)?\b[^\n]*\bissue\b`)
	botSkip   = regexp.MustCompile(`\bbot-sessions(\.exe)?\b[^\n]*\breview-gate\b[^\n]*--skip`)
	// A dash continues a word, so review-gate leaves review unmatched.
	botSession = regexp.MustCompile(`\bbot-sessions(\.exe)?\b[^\n]*\s(` + strings.Join(sessionCommands, "|") + `)([^\w-]|$)`)
)

// createCall matches the commands that file an issue: gh issue create and
// its alias gh issue new, bot-sessions issue create, and the GraphQL
// mutation. Each needs its program word, so text that only mentions issue
// creation, such as a comment's body, stays unmatched.
var (
	createCall     = regexp.MustCompile(`\b(gh|bot-sessions)(\.exe)?["']?(\s+-C\s+("[^"]*"|'[^']*'|\S+))*\s+issue\s+(create|new)\b|` + createMutation.String())
	createMutation = regexp.MustCompile(`\bcreateIssue\s*\(`)
)

// mayCreate guesses whether text that guard can't parse files an issue.
func mayCreate(text string) bool {
	return createCall.MatchString(text)
}

// issuesEndpoint matches the REST endpoint whose POST files an issue.
var issuesEndpoint = regexp.MustCompile(`^/?repos/[^/]+/[^/]+/issues/?$`)

// createsIssue reports whether gh args, which write to GitHub, file an
// issue: gh issue create or new, a write to a repository's issues
// endpoint, or a GraphQL createIssue mutation.
func createsIssue(args []string) bool {
	if len(args) > 1 && args[0] == "issue" {
		return args[1] == "create" || args[1] == "new"
	}
	if len(args) == 0 || args[0] != "api" {
		return false
	}
	endpoint := apiPositionals(args[1:])
	if len(endpoint) == 0 {
		return false
	}
	if graphqlEndpoint(endpoint[0]) {
		_, fields, _ := apiFlags(args[1:], nil)
		return slices.ContainsFunc(fields, func(f apiField) bool {
			query, ok := strings.CutPrefix(f.value, "query=")
			return ok && createMutation.MatchString(query)
		})
	}
	_, path := apiPath(endpoint[0])
	return issuesEndpoint.MatchString(path)
}

var apiURL = regexp.MustCompile(`^https?://([^/?]+)(/api/v3)?(/[^?]*)?`)

// apiPath splits a gh api endpoint into its host and its path without the
// query. gh api accepts a full URL as well as a repos/... path. host is
// empty for a path.
func apiPath(endpoint string) (host, path string) {
	endpoint, _, _ = strings.Cut(endpoint, "?")
	if m := apiURL.FindStringSubmatch(endpoint); m != nil {
		return strings.ToLower(m[1]), m[3]
	}
	return "", endpoint
}

// graphqlEndpoint reports whether a gh api endpoint is GitHub's GraphQL
// endpoint: graphql, or a full URL to github.com's or a GitHub Enterprise
// host's GraphQL endpoint.
func graphqlEndpoint(endpoint string) bool {
	if endpoint == "graphql" {
		return true
	}
	host, path := apiPath(endpoint)
	return host != "" && (path == "/graphql" || path == "/api/graphql")
}

// mayWrite guesses whether text that guard can't parse writes to GitHub,
// skips a failed review, or runs one of sessionCommands.
func mayWrite(text string) bool {
	return ghWord.MatchString(text) && writeWord.MatchString(text) || gitPush.MatchString(text) || botIssue.MatchString(text) || botSkip.MatchString(text) || botSession.MatchString(text)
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

func isProgram(word, name string) bool {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(word, `\`, "/")))
	return base == name || base == name+".exe"
}

// ghArgs finds a gh invocation anywhere in words, so wrappers such as env,
// xargs and the PowerShell & operator can't hide it. It returns the
// arguments after the -R and --repo flags that precede the subcommand, and
// the repository that the last -R or --repo flag before -- names, or else a
// GH_REPO assignment before gh.
func ghArgs(words []string) (args []string, repo string, ok bool) {
	for i, w := range words {
		if v, found := strings.CutPrefix(w, "GH_REPO="); found {
			repo = v
		}
		if !isProgram(w, "gh") {
			continue
		}
		args := words[i+1:]
		for len(args) > 0 {
			v, n := repoFlag(args)
			if n == 0 {
				break
			}
			if v != "" {
				repo = v
			}
			args = args[n:]
		}
		// gh's flag parser accepts -R after the subcommand too, and the last
		// value wins. gh api rejects -R, so it writes nothing there.
		if len(args) > 1 && args[0] != "api" {
			boolFlags := ghBoolFlags[args[0]+" "+args[1]]
			for j := 1; j < len(args) && args[j] != "--"; j++ {
				v, n := repoFlag(args[j:])
				if n == 0 {
					continue
				}
				switch {
				case mayTakeValue(args[j-1], boolFlags):
					// The word may be the previous flag's value, such as a
					// body that starts with -R.
					repo = "unknown; guard can't tell which argument names it"
				case v != "":
					repo = v
				}
				j += n - 1
			}
		}
		return args, repo, true
	}
	return nil, "", false
}

// repoFlag reads a -R or --repo flag at the start of args. It returns the
// repository the flag names and the number of words it spans, or 0 when
// args starts with another word.
func repoFlag(args []string) (repo string, n int) {
	switch w := args[0]; {
	case w == "-R" || w == "--repo":
		if len(args) > 1 {
			return args[1], 2
		}
		return "", 1
	case strings.HasPrefix(w, "--repo="):
		return strings.TrimPrefix(w, "--repo="), 1
	case strings.HasPrefix(w, "-R") && len(w) > 2:
		// pflag drops the = in -R=o/r.
		return strings.TrimPrefix(w[2:], "="), 1
	}
	return "", 0
}

// mayTakeValue reports whether the flag word may take the next word as its
// value. positionals uses it to skip flag values.
func mayTakeValue(word string, boolFlags []string) bool {
	return strings.HasPrefix(word, "-") && !strings.Contains(word, "=") && !slices.Contains(boolFlags, word) &&
		(strings.HasPrefix(word, "--") || len(word) == 2)
}

var (
	apiRepo   = regexp.MustCompile(`^/?repos/([^/{}]+/[^/{}]+)(/|$)`)
	apiNumber = regexp.MustCompile(`/(issues|pulls)/(\d+)(/|$)`)
	itemURL   = regexp.MustCompile(`^https?://[^/]+/([^/]+/[^/]+)/(issues|pull)/(\d+)`)
)

// ghTarget finds the repository and the issue or PR number that a gh write
// acts on, without a network call. It returns the prompt's Repository and
// Number lines as text. The repository comes from, in order: an
// issue or PR URL, a literal gh api endpoint, repo from --repo or a GH_REPO
// assignment, the GH_REPO environment variable, and the remotes in dir.
// ghRepoSet means an earlier command in the line sets GH_REPO, which guard
// can't follow.
func ghTarget(args []string, repo string, ghRepoSet bool, dir string) (string, string) {
	number := ""
	if len(args) > 0 && args[0] == "api" {
		if endpoint := apiPositionals(args[1:]); len(endpoint) > 0 {
			host, path := apiPath(endpoint[0])
			if m := apiRepo.FindStringSubmatch(path); m != nil {
				if host != "" && host != "api.github.com" {
					// gh names a repository on another host as HOST/OWNER/REPO.
					return host + "/" + m[1], apiNumberOf(path)
				}
				return m[1], apiNumberOf(path)
			}
			number = apiNumberOf(path)
		}
	} else if len(args) > 1 && (args[0] == "issue" || args[0] == "pr") && args[1] != "create" && args[1] != "list" {
		rest := args[2:]
		pos := positionals(rest, ghBoolFlags[args[0]+" "+args[1]]...)
		switch {
		case len(pos) > 0:
			if m := itemURL.FindStringSubmatch(pos[0]); m != nil {
				return m[1], "#" + m[3]
			}
			number = pos[0]
			if isDigits(number) {
				number = "#" + number
			}
		case slices.ContainsFunc(rest, itemURL.MatchString):
			// A URL names the repository too, and gh would use it.
			unknown := "unknown; guard can't tell which argument names it"
			return unknown, unknown
		case slices.ContainsFunc(rest, isDigits):
			number = "unknown; guard can't tell which argument names it"
		case args[0] == "pr":
			number = "the pull request for the current branch"
		}
	}
	switch {
	case repo != "":
	case ghRepoSet:
		repo = "unknown; an earlier command in the line sets GH_REPO"
	case os.Getenv("GH_REPO") != "":
		repo = os.Getenv("GH_REPO")
	default:
		repo = defaultRepo(dir)
	}
	return repo, number
}

func apiNumberOf(endpoint string) string {
	if m := apiNumber.FindStringSubmatch(endpoint); m != nil {
		return "#" + m[2]
	}
	return ""
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// defaultRepo is the repository gh picks from the remotes in dir: the one
// saved by gh repo set-default, then the upstream, github and origin
// remotes, in that order. It names where the repository came from.
func defaultRepo(dir string) string {
	entries, _ := git.ConfigMatches(dir, `^remote\..*\.gh-resolved$`)
	for _, e := range entries {
		remote := strings.TrimSuffix(strings.TrimPrefix(e.Key, "remote."), ".gh-resolved")
		value := e.Value
		if value == "base" {
			value = git.RemoteRepo(dir, remote)
		}
		if value != "" {
			return value + " (set with gh repo set-default)"
		}
	}
	for _, remote := range []string{"upstream", "github", "origin"} {
		if r := git.RemoteRepo(dir, remote); r != "" {
			return r + " (from the " + remote + " remote)"
		}
	}
	return "unknown; gh picks it from the folder " + dir
}

var apiBoolFlags = []string{"--paginate", "--include", "-i", "--silent", "--verbose", "--slurp"}

// apiWord is a gh api word with each -i dropped from the front of a group
// of short flags, because pflag reads -if as -i -f.
func apiWord(a string) string {
	if len(a) > 2 && a[0] == '-' && a[1] != '-' {
		if rest := strings.TrimLeft(a[1:], "i"); rest != "" {
			return "-" + rest
		}
	}
	return a
}

// apiPositionals returns the gh api arguments that aren't flags or flag
// values: the endpoint.
func apiPositionals(args []string) []string {
	words := make([]string, len(args))
	for i, a := range args {
		words[i] = apiWord(a)
	}
	return positionals(words, apiBoolFlags...)
}

// ghBoolFlags lists the flags without a value for each issue and pr write,
// so the number after one isn't read as its value.
var ghBoolFlags = map[string][]string{
	"pr merge":         {"--admin", "--auto", "--delete-branch", "-d", "--disable-auto", "--merge", "-m", "--rebase", "-r", "--squash", "-s"},
	"pr review":        {"--approve", "-a", "--comment", "-c", "--request-changes", "-r"},
	"pr comment":       {"--edit-last", "--delete-last", "--create-if-none", "--editor", "-e", "--web", "-w", "--yes"},
	"issue comment":    {"--edit-last", "--delete-last", "--create-if-none", "--editor", "-e", "--web", "-w", "--yes"},
	"pr close":         {"--delete-branch", "-d"},
	"pr edit":          {"--remove-milestone"},
	"issue edit":       {"--remove-milestone"},
	"pr update-branch": {"--rebase"},
	"issue develop":    {"--checkout", "-c"},
	"pr ready":         {"--undo"},
	"issue delete":     {"--yes"},
}

// readOnly lists the gh commands that run without a prompt. Every other gh
// command asks.
var readOnly = [][]string{
	{"issue", "list"}, {"issue", "view"}, {"issue", "status"},
	{"pr", "list"}, {"pr", "view"}, {"pr", "diff"}, {"pr", "checks"}, {"pr", "status"},
	{"run", "list"}, {"run", "view"},
	{"repo", "view"},
	{"label", "list"},
	{"release", "list"}, {"release", "view"},
	{"search"},
	{"auth", "status"},
	{"version"}, {"--version"}, {"help"},
}

// isReadOnly reports whether gh runs args without writing. changed reports
// whether the shell may change an argument after api.
func isReadOnly(args []string, changed func() bool) bool {
	if slices.Contains(args, "--help") {
		return true
	}
	if len(args) > 0 && args[0] == "api" {
		method, fields, input := apiFlags(args[1:], nil)
		if isGraphqlQuery(args[1:], changed) {
			return true
		}
		if method != "" {
			return strings.EqualFold(method, "GET")
		}
		return len(fields) == 0 && input.value == ""
	}
	for _, r := range readOnly {
		if len(args) >= len(r) && slices.Equal(args[:len(r)], r) {
			return true
		}
	}
	return false
}

// isGraphqlQuery reports whether the arguments after gh api send one literal
// GraphQL query that lacks a mutation. It accepts only the flags that it
// lists, because gh reads an unknown flag, such as -if, in ways that guard
// can't follow. An argument that the shell may expand or split could add a
// field or a flag, so such an argument fails the check. changed reports
// whether one does.
func isGraphqlQuery(args []string, changed func() bool) bool {
	var endpoint []string
	queries := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, value, glued := a, "", false
		switch {
		case !strings.HasPrefix(a, "-"):
			endpoint = append(endpoint, a)
			continue
		case slices.Contains(graphqlBoolFlags, a):
			continue
		case strings.HasPrefix(a, "--") && strings.Contains(a, "="):
			name, value, glued = strings.Cut(a, "=")
		case !strings.HasPrefix(a, "--") && len(a) > 2:
			// pflag reads -fVALUE and -f=VALUE alike.
			name, value, glued = a[:2], strings.TrimPrefix(a[2:], "="), true
		}
		if !slices.Contains(graphqlValueFlags, name) {
			return false
		}
		if !glued {
			if i+1 >= len(args) {
				return false
			}
			i++
			value = args[i]
		}
		switch name {
		case "-X", "--method":
			if !strings.EqualFold(value, "POST") {
				return false
			}
		case "-f", "-F", "--field", "--raw-field":
			k, v, _ := strings.Cut(value, "=")
			if k != "query" {
				continue
			}
			queries++
			typed := name == "-F" || name == "--field"
			if typed && strings.HasPrefix(v, "@") || !graphqlReadOnly(v) {
				return false
			}
		}
	}
	return queries == 1 && slices.Equal(endpoint, []string{"graphql"}) && !changed()
}

var (
	graphqlBoolFlags  = []string{"--paginate", "--slurp", "-i", "--include", "--silent", "--verbose"}
	graphqlValueFlags = []string{"-f", "-F", "--field", "--raw-field", "-X", "--method", "--hostname", "-q", "--jq", "-t", "--template", "--cache"}
)

// graphqlReadOnly reports whether a GraphQL document lacks the mutation and
// subscription keywords outside its comments and strings. A document whose
// string never ends fails the check.
func graphqlReadOnly(doc string) bool {
	var code strings.Builder
	for len(doc) > 0 {
		var end int
		switch {
		case doc[0] == '#':
			end = strings.IndexAny(doc, "\r\n")
			if end < 0 {
				end = len(doc)
			}
		case strings.HasPrefix(doc, `"""`):
			end = blockStringEnd(doc)
		case doc[0] == '"':
			end = stringEnd(doc)
		default:
			code.WriteByte(doc[0])
			doc = doc[1:]
			continue
		}
		if end < 0 {
			return false
		}
		code.WriteByte(' ')
		doc = doc[end:]
	}
	for _, name := range graphqlName.FindAllString(code.String(), -1) {
		if strings.EqualFold(name, "mutation") || strings.EqualFold(name, "subscription") {
			return false
		}
	}
	return true
}

// blockStringEnd is the """ string's length at the start of doc, or -1
// when it never ends.
func blockStringEnd(doc string) int {
	for j := 3; j < len(doc); j++ {
		switch {
		case strings.HasPrefix(doc[j:], `\"""`):
			j += 3
		case strings.HasPrefix(doc[j:], `"""`):
			return j + 3
		}
	}
	return -1
}

// stringEnd is the " string's length at the start of doc, or -1 when it
// never ends on its line.
func stringEnd(doc string) int {
	for j := 1; j < len(doc); j++ {
		switch doc[j] {
		case '\\':
			j++
		case '"':
			return j + 1
		case '\n', '\r':
			return -1
		}
	}
	return -1
}

var graphqlName = regexp.MustCompile(`[_A-Za-z][_0-9A-Za-z]*`)

// apiField is one -f, -F, --field or --raw-field value, or the --input
// file. typed is set for -F and --field, which read @file values from a
// file. known is set when the shell leaves the value's word as written.
type apiField struct {
	value string
	typed bool
	known bool
}

// apiFlags reads gh api's method, its fields and its --input file. expands
// holds, for each of args, whether the shell may change it. A nil expands
// leaves every word as written.
func apiFlags(args []string, expands []bool) (method string, fields []apiField, input apiField) {
	known := func(i int) bool { return expands == nil || !expands[i] }
	for i := 0; i < len(args); i++ {
		a := apiWord(args[i])
		next := func() (string, bool) {
			if i+1 < len(args) {
				i++
				return args[i], known(i)
			}
			return "", true
		}
		switch {
		case a == "-X" || a == "--method":
			method, _ = next()
		case strings.HasPrefix(a, "--method="):
			method = strings.TrimPrefix(a, "--method=")
		case strings.HasPrefix(a, "-X"):
			method = a[2:]
		case a == "-f" || a == "-F" || a == "--field" || a == "--raw-field":
			v, k := next()
			fields = append(fields, apiField{v, a == "-F" || a == "--field", k})
		case strings.HasPrefix(a, "--field=") || strings.HasPrefix(a, "--raw-field="):
			name, v, _ := strings.Cut(a, "=")
			fields = append(fields, apiField{v, name == "--field", known(i)})
		case (strings.HasPrefix(a, "-f") || strings.HasPrefix(a, "-F")) && len(a) > 2:
			// pflag reads -fVALUE and -f=VALUE alike.
			fields = append(fields, apiField{strings.TrimPrefix(a[2:], "="), a[1] == 'F', known(i)})
		case a == "--input":
			v, k := next()
			input = apiField{value: v, known: k}
		case strings.HasPrefix(a, "--input="):
			input = apiField{value: strings.TrimPrefix(a, "--input="), known: known(i)}
		}
	}
	return method, fields, input
}

// apiTexts collects the titles and bodies that a gh api write sends. fields
// hold the field values with each @file already read. A field counts when
// its key is title or body, or ends in [title] or [body]. A graphql call's
// query counts as a body. input is the --input file's text, which guard
// decodes as JSON when it can, and otherwise counts whole as a body.
func apiTexts(endpoint string, fields []apiField, input *draftText) (titles, bodies []draftText) {
	graphql := endpoint == "graphql"
	for _, f := range fields {
		k, v, _ := strings.Cut(f.value, "=")
		switch {
		case k == "title" || strings.HasSuffix(k, "[title]"):
			titles = append(titles, draftText{text: v, known: f.known})
		case k == "body" || strings.HasSuffix(k, "[body]") || graphql && k == "query":
			bodies = append(bodies, draftText{text: v, known: f.known})
		}
	}
	if input == nil {
		return titles, bodies
	}
	var doc any
	if !input.known || json.Unmarshal([]byte(input.text), &doc) != nil {
		return titles, append(bodies, *input)
	}
	var walk func(key string, v any)
	walk = func(key string, v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, e := range v {
				walk(k, e)
			}
		case []any:
			for _, e := range v {
				walk(key, e)
			}
		case string:
			switch {
			case key == "title":
				titles = append(titles, draftText{text: v, known: true})
			case key == "body" || graphql && key == "query":
				bodies = append(bodies, draftText{text: v, known: true})
			}
		}
	}
	walk("", doc)
	return titles, bodies
}

// flagValues returns each named flag's values, in the --flag value,
// --flag=value and -fvalue forms.
func flagValues(args []string, names ...string) []string {
	var values []string
	for _, t := range flagTexts(args, make([]bool, len(args)), names...) {
		values = append(values, t.text)
	}
	return values
}

// flagTexts is flagValues, with each value known when expands shows that
// the shell leaves its word as written.
func flagTexts(args []string, expands []bool, names ...string) []draftText {
	var values []draftText
	for i := 0; i < len(args); i++ {
		for _, n := range names {
			switch {
			case args[i] == n && i+1 < len(args):
				values = append(values, draftText{text: args[i+1], known: !expands[i+1]})
				i++
			case strings.HasPrefix(n, "--") && strings.HasPrefix(args[i], n+"="):
				values = append(values, draftText{text: args[i][len(n)+1:], known: !expands[i]})
			case !strings.HasPrefix(n, "--") && strings.HasPrefix(args[i], n) && len(args[i]) > len(n):
				values = append(values, draftText{text: args[i][len(n):], known: !expands[i]})
			default:
				continue
			}
			break
		}
	}
	return values
}

func allKnown(texts []draftText) bool {
	return !slices.ContainsFunc(texts, func(t draftText) bool { return !t.known })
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

// ghPrompt describes one gh write: the action, the repository and the
// number, then the title, labels and full text that it sends. Claude Code
// shows the raw command under the prompt, so the prompt leaves it out. d is
// the write's draft when the write is one of draftWrites and sends a title
// or a body.
func (g *lineGuard) ghPrompt(c shellCommand, args []string, repo, dir string) (text string, d *draft) {
	p := &promptLines{}
	add, addText := p.add, p.addText
	action := "gh"
	if len(args) > 0 && args[0] == "api" {
		action = "gh api"
	} else if len(args) > 0 {
		action = "gh " + strings.Join(args[:min(2, len(args))], " ")
	}
	add("Action", action)
	// A word before gh, such as $V in env $V gh, may set GH_REPO.
	argWarnings(p, c, 0, "write something other than this prompt shows")
	repo, number := ghTarget(args, repo, g.ghRepoSet, dir)
	add("Repository", repo)
	if number != "" {
		add("Number", number)
	}
	sub := strings.Join(args[:min(2, len(args))], " ")
	var titles, bodies []draftText
	rest := args[min(2, len(args)):]
	restExpands := c.expands[len(c.words)-len(rest):]
	switch {
	case len(args) > 0 && args[0] == "api":
		method, fields, input := apiFlags(args[1:], c.expands[len(c.words)-len(args)+1:])
		if method == "" {
			method = "POST"
		}
		add("Method", strings.ToUpper(method))
		endpoint := apiPositionals(args[1:])
		add("Endpoint", endpoint...)
		var read []apiField
		for _, f := range fields {
			k, v, _ := strings.Cut(f.value, "=")
			if file, ok := strings.CutPrefix(v, "@"); ok && f.typed {
				text, known := g.fileBody(c, file, dir)
				addText("Field "+k+" (from "+file+")", text)
				read = append(read, apiField{value: k + "=" + text, known: known && f.known})
				continue
			}
			add("Field "+k, v)
			read = append(read, f)
		}
		var in *draftText
		if input.value != "" {
			text, known := g.fileBody(c, input.value, dir)
			addText("Input ("+input.value+")", text)
			in = &draftText{text: text, known: known && input.known}
		}
		titles, bodies = apiTexts(strings.Join(endpoint[:min(1, len(endpoint))], ""), read, in)
		if len(titles)+len(bodies) > 0 {
			d = &draft{action: action, repo: repo, titles: titles, bodies: bodies}
		}
	case sub == "label create" || sub == "label edit":
		add("Name", positionals(rest, "--force", "-f")...)
		add("Description", flagValues(rest, "--description", "-d")...)
		add("Color", flagValues(rest, "--color", "-c")...)
	default:
		titleFlags := []string{"--title", "-t"}
		bodyFlags := []string{"--body", "-b"}
		fileFlags := []string{"--body-file", "-F"}
		switch sub {
		case "issue close", "issue reopen", "pr close", "pr reopen":
			titleFlags, bodyFlags, fileFlags = nil, []string{"--comment", "-c"}, nil
		case "pr merge":
			titleFlags = []string{"--subject", "-t"}
		case "release create", "release edit":
			bodyFlags, fileFlags = []string{"--notes", "-n"}, []string{"--notes-file", "-F"}
		case "project item-create", "project item-edit":
			// -t is --template in gh project.
			titleFlags, bodyFlags, fileFlags = []string{"--title"}, []string{"--body"}, nil
		}
		add("Title", flagValues(rest, titleFlags...)...)
		titles = flagTexts(rest, restExpands, titleFlags...)
		if labels := flagValues(rest, "--label", "-l", "--add-label"); len(labels) > 0 {
			add("Labels", strings.Join(labels, ", "))
		}
		if labels := flagValues(rest, "--remove-label"); len(labels) > 0 {
			add("Labels removed", strings.Join(labels, ", "))
		}
		for _, b := range flagTexts(rest, restExpands, bodyFlags...) {
			addText("Body", b.text)
			bodies = append(bodies, b)
		}
		for _, f := range flagTexts(rest, restExpands, fileFlags...) {
			text, known := g.fileBody(c, f.text, dir)
			addText("Body (from "+f.text+")", text)
			bodies = append(bodies, draftText{text: text, known: known && f.known})
		}
		if sub == "release create" {
			for _, w := range rest {
				name, _, _ := strings.Cut(w, "=")
				if name == "--generate-notes" || name == "--notes-from-tag" {
					// gh writes these notes itself, so the chat can't have
					// shown them.
					add("Body", "(written by gh "+name+")")
					bodies = append(bodies, draftText{source: "gh release create " + name + " writes; pass the notes with --notes-file instead"})
				}
			}
		}
		if sub == "pr create" || sub == "pr edit" {
			add("Base", flagValues(rest, "--base", "-B")...)
		}
		if sub == "pr create" {
			add("Head", flagValues(rest, "--head", "-H")...)
			if slices.ContainsFunc(rest, isFillFlag) {
				// gh writes each text that the command leaves out from the
				// commits, so the chat can't have shown it.
				if len(titles) == 0 {
					add("Title", "(written from the commits)")
					titles = append(titles, draftText{source: "gh pr create --fill writes from the commits; pass the title with --title instead"})
				}
				if len(bodies) == 0 {
					add("Body", "(written from the commits)")
					bodies = append(bodies, draftText{source: "gh pr create --fill writes from the commits; pass the body with --body-file instead"})
				}
			}
		}
	}
	if slices.Contains(draftWrites, sub) && len(titles)+len(bodies) > 0 {
		d = &draft{action: action, repo: repo, titles: titles, bodies: bodies}
	}
	return p.String(), d
}

// isFillFlag reports whether a gh pr create word is --fill, --fill-first,
// --fill-verbose or -f. pflag reads -f inside a group of short flags too,
// after -d, -w or -e, which take no value.
func isFillFlag(w string) bool {
	name, _, _ := strings.Cut(w, "=")
	if name == "--fill" || name == "--fill-first" || name == "--fill-verbose" {
		return true
	}
	short, ok := strings.CutPrefix(w, "-")
	return ok && !strings.HasPrefix(short, "-") && strings.HasPrefix(strings.TrimLeft(short, "dwe"), "f")
}

// argWarnings adds a Warning line when the shell expands one of c's words
// from index first on, and one when PowerShell splits one of them at a ".
// effect says what the command may do instead.
func argWarnings(p *promptLines, c shellCommand, first int, effect string) {
	if c.expandsFrom(first) {
		p.add("Warning", "the shell expands some of the arguments, and guard shows them unexpanded, so the command may "+effect)
	}
	if c.splitsFrom(first) {
		p.add("Warning", "PowerShell splits an argument that holds a double quote, so the command may "+effect)
	}
}

// draftWrites lists the gh writes whose title and body the chat must show
// before they run: each gh write that sends the title or body of an issue, a
// PR, a comment, a review, a merge commit, a release or a project's draft
// issue. Settings,
// such as a project's readme or a label's description, stay out. gh secret
// set stays out, because its body is a secret.
var draftWrites = []string{
	"issue create", "issue new", "issue edit", "issue comment", "issue close", "issue reopen",
	"pr create", "pr edit", "pr comment", "pr close", "pr reopen", "pr merge", "pr review",
	"release create", "release edit", "project item-create", "project item-edit",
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

// botIssueCall is a bot-sessions issue create command that botSessionsIssueArgs
// finds.
type botIssueCall struct {
	botSessionsDir
	// sub is the issue word's index, and first is the first argument's
	// index.
	sub, first int
	// repo is the repository that a GH_REPO assignment before the command names.
	repo string
}

// botSessionsIssueArgs finds bot-sessions issue create in c, run from dir. It
// skips -C DIR pairs after bot-sessions, as bot-sessions itself does. A word
// that the shell expands may be issue or create too. After an expanded issue
// word, a literal create is skipped.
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
		if j >= len(c.words) {
			continue
		}
		create := j+1 < len(c.words) && c.words[j+1] == "create"
		switch {
		case c.changes(j) && create:
			call.sub, call.first = j, j+2
		case c.changes(j):
			call.sub, call.first = j, j+1
		case c.words[j] == "issue" && j+1 < len(c.words) && (create || c.changes(j+1)):
			call.sub, call.first = j, j+2
		default:
			continue
		}
		return call, true
	}
	return botIssueCall{}, false
}

// issuePrompt describes bot-sessions issue create: the repository, then the title,
// labels, body, blockers and parent that it files, and its draft. It returns
// "" for --help, which files nothing. The draft is nil when the arguments
// don't parse.
func (g *lineGuard) issuePrompt(c shellCommand, call botIssueCall) (string, *draft) {
	p := &promptLines{}
	p.add("Action", "bot-sessions issue create")
	args := c.words[call.first:]
	envRepo, dir := call.repo, call.dir
	// The shell may split an expanded word into several flags.
	expanded := c.changesFrom(call.start)
	argWarnings(p, c, call.start, "file something other than this prompt shows")
	if call.unresolved != "" {
		p.add("Warning", fmt.Sprintf("guard can't find the folder -C %s, because cygpath couldn't convert the path, so the repository and body may differ from this prompt", call.unresolved))
	}
	req, err := issueflags.Parse(args)
	switch {
	case errors.Is(err, pflag.ErrHelp) && !expanded:
		return "", nil
	case errors.Is(err, pflag.ErrHelp):
		p.add("Problem", "the arguments as written ask for help, but the expanded command may file an issue")
		return p.String(), nil
	case err != nil && expanded:
		p.add("Problem", fmt.Sprintf("the arguments as written don't parse (%v)", err))
		return p.String(), nil
	case err != nil:
		p.add("Problem", fmt.Sprintf("the arguments don't parse (%v), so the command files nothing", err))
		return p.String(), nil
	}
	repo := req.Repo
	if repo == "" {
		repo = envRepo
	}
	repo, _ = ghTarget([]string{"issue", "create"}, repo, g.ghRepoSet, dir)
	p.add("Repository", repo)
	p.add("Title", req.Title)
	if len(req.Labels) > 0 {
		p.add("Labels", strings.Join(req.Labels, ", "))
	}
	text, known := g.fileBody(c, req.BodyFile, dir)
	p.addText("Body (from "+req.BodyFile+")", text)
	argExpands := c.expands[call.first:]
	title := draftText{text: req.Title, known: allKnown(flagTexts(args, argExpands, "--title", "-t"))}
	body := draftText{text: text, known: known && !slices.Contains(c.expands[call.start:call.sub], true) && allKnown(flagTexts(args, argExpands, "--body-file", "-F"))}
	if len(req.Blockers) > 0 {
		var refs []string
		for _, b := range req.Blockers {
			refs = append(refs, b.String())
		}
		p.add("Blocked by", strings.Join(refs, ", "))
	}
	if req.Parent != "" {
		p.add("Parent", "#"+req.Parent)
	}
	return p.String(), &draft{action: "bot-sessions issue create", repo: repo, titles: []draftText{title}, bodies: []draftText{body}}
}

// findJob is a variable so tests can supply a fixed job.
var findJob = roborev.FindJob

// botSessionsCall is a bot-sessions command that botSessionsSubArgs finds.
type botSessionsCall struct {
	botSessionsDir
	// first is the first argument's index.
	first int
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
	argWarnings(p, c, call.start, "skip a job other than this prompt shows")
	if call.unresolved != "" {
		p.add("Warning", fmt.Sprintf("guard can't find the folder -C %s, because cygpath couldn't convert the path, so the job may differ from this prompt", call.unresolved))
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
		p.add("Problem", fmt.Sprintf("guard can't look the job up (%v)", err))
		return p.String()
	}
	p.add("Ref", job.GitRef)
	p.add("Error", roborev.ErrorLine(job.Error))
	return p.String()
}

// sessionCommands are the bot-sessions commands that merge a pull request,
// approve a plan, or open or close a session. A session that runs one acts
// for the maintainer, so guard asks first.
var sessionCommands = []string{"approve", "build", "continue", "end", "merge", "plan", "prune", "restart", "review", "start"}

// handOffCommands are the sessionCommands that a ready session hands its
// tab to. bot-sessions records the command, and the session's tab runs it
// after a turn that ends with the session ready.
var handOffCommands = []string{"build", "continue", "end", "plan", "restart", "review", "start"}

// addHandOff says when a session that runs bot-sessions sub hands its tab
// to the command. Outside a session, the command runs at once.
func addHandOff(p *promptLines, sub string) {
	if os.Getenv(ModeEnv) != "" && slices.Contains(handOffCommands, sub) {
		p.add("Session", "when this session's step is done and no other command waits for its tab, the session closes after this turn and the command runs in its tab; otherwise the command runs at once")
	}
}

// sessionCommandPrompt describes bot-sessions sub, one of sessionCommands:
// the repository and each argument, with issue numbers as #N. It returns ""
// for --help, which acts on nothing.
func sessionCommandPrompt(c shellCommand, call botSessionsCall, sub string) string {
	p := &promptLines{}
	p.add("Action", "bot-sessions "+sub)
	args, dir := c.words[call.first:], call.dir
	expanded := c.changesFrom(call.start)
	argWarnings(p, c, call.start, "act on something other than this prompt shows")
	if call.unresolved != "" {
		p.add("Warning", fmt.Sprintf("guard can't find the folder -C %s, because cygpath couldn't convert the path, so the repository may differ from this prompt", call.unresolved))
	}
	// Cobra parses the help flag with pflag too.
	flags := pflag.NewFlagSet(sub, pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	help := flags.BoolP("help", "h", false, "")
	if flags.Parse(args) == nil && *help && !expanded {
		return ""
	}
	// The command uses the upstream remote when it exists, and origin
	// otherwise. It sets GH_REPO itself.
	remote := "origin"
	if remotes, err := git.Remotes(dir); err == nil && slices.Contains(remotes, "upstream") {
		remote = "upstream"
	}
	repo := "unknown; the " + remote + " remote in " + dir + " names no GitHub repository"
	if r := git.RemoteRepo(dir, remote); r != "" {
		repo = r + " (from the " + remote + " remote)"
	}
	p.add("Repository", repo)
	var arguments []string
	for _, a := range args {
		arguments = append(arguments, issueRef(a))
	}
	if len(arguments) == 0 {
		arguments = append(arguments, "none")
	}
	p.add("Arguments", strings.Join(arguments, ", "))
	addHandOff(p, sub)
	return p.String()
}

// issueRef shows an issue number as #N, and a range FIRST:LAST by its ends.
// guard can't tell which numbers inside a range name issues without asking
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
func restartPrompt(c shellCommand, call botSessionsCall) string {
	args := c.words[call.first:]
	expanded := c.changesFrom(call.start)
	// Cobra parses the command's flags with pflag too.
	flags := pflag.NewFlagSet("restart", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	mode := flags.StringP("mode", "m", "", "")
	fresh := flags.Bool("fresh", false, "")
	reason := flags.String("reason", "", "")
	help := flags.BoolP("help", "h", false, "")
	err := flags.Parse(args)
	if err == nil && *help && !expanded {
		return ""
	}
	p := &promptLines{}
	p.add("Action", "bot-sessions restart")
	argWarnings(p, c, call.start, "restart something other than this prompt shows")
	if call.unresolved != "" {
		p.add("Warning", fmt.Sprintf("guard can't find the folder -C %s, because cygpath couldn't convert the path", call.unresolved))
	}
	p.add("Folder", call.dir)
	if err != nil {
		p.add("Problem", fmt.Sprintf("the arguments don't parse (%v)", err))
		return p.String()
	}
	addHandOff(p, "restart")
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
	switch {
	case *fresh && *mode == "plan":
		p.add("Fresh", "yes: each worktree is recreated from the default branch, and its branch checkout, uncommitted files and plan files are discarded")
	case *fresh:
		p.add("Problem", "--fresh needs --mode plan, so the command restarts nothing")
	}
	if *reason != "" {
		p.addText("Reason", *reason)
	}
	return p.String()
}

// fileText is the text gh reads from file, or a line that says why the
// prompt can't show it.
func (g *lineGuard) fileText(c shellCommand, file, dir string) string {
	text, _ := g.fileBody(c, file, dir)
	return text
}

// fileBody is fileText, and known reports whether guard read the text.
func (g *lineGuard) fileBody(c shellCommand, file, dir string) (text string, known bool) {
	if file == "-" {
		if c.hasStdin {
			return c.stdin, true
		}
		return "(read from standard input, which the prompt can't show)", false
	}
	path, ok := resolvePath(dir, file, !g.ps)
	if !ok {
		return fmt.Sprintf("(guard can't find %s, because cygpath couldn't convert the path)", file), false
	}
	if w, ok := g.written[path]; ok {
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

// gitPushArgs finds git push in words and returns the folder git runs in
// and the arguments after push.
func gitPushArgs(words []string, dir string, posix bool) (string, []string, bool) {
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
		if len(args) > 0 && args[0] == "push" {
			return dir, args[1:], true
		}
		return "", nil, false
	}
	return "", nil, false
}

// pushPrompt describes a git push: the remote and its repository, the
// branch and the commits that the remote lacks.
func (g *lineGuard) pushPrompt(c shellCommand, dir string, args []string) string {
	pos := positionals(args, "-u", "--set-upstream", "-f", "--force", "--force-with-lease", "--tags", "--all", "--dry-run", "-n", "--no-verify", "-q", "--quiet", "-v", "--verbose", "--follow-tags", "--delete", "-d", "--atomic", "--porcelain", "--progress", "--prune", "--mirror")
	gitIn := func(args ...string) string {
		out, _ := git.Output(dir, args...)
		return out
	}
	branch := gitIn("symbolic-ref", "-q", "--short", "HEAD")
	remote := ""
	if len(pos) > 0 {
		remote = pos[0]
	} else if branch != "" {
		// git's own order for a push without a remote.
		for _, key := range []string{"branch." + branch + ".pushRemote", "remote.pushDefault", "branch." + branch + ".remote"} {
			if remote = gitIn("config", key); remote != "" {
				break
			}
		}
	}
	if remote == "" {
		remote = "origin"
	}
	refs := pos[min(1, len(pos)):]
	if len(refs) == 0 && branch != "" {
		refs = []string{branch}
	}
	remoteLine := "Remote: " + remote
	if r := git.RemoteRepo(dir, remote); r != "" {
		remoteLine += " (" + r + ")"
	}
	lines := []string{"Action: git push", remoteLine}
	for _, ref := range refs {
		src, dst, found := strings.Cut(strings.TrimPrefix(ref, "+"), ":")
		if !found {
			dst = src
		}
		lines = append(lines, "Branch: "+src+" -> "+dst)
		if src == "" {
			continue
		}
		log := gitIn("log", "--oneline", "-n", "100", src, "--not", "--remotes="+remote)
		if log == "" {
			log = "(none that the remote lacks, or git couldn't list them)"
		}
		lines = append(lines, "Commits:", log)
	}
	return strings.Join(lines, "\n")
}
