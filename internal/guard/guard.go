package guard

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
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/issueflags"
	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
	"github.com/joshwlivingston/bot-sessions/internal/prdraft"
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

// Run makes Claude Code ask before a shell command runs a bot-sessions
// command that acts for the maintainer, and shows the full text that each
// such command sends. A session's own gh and git commands run on the
// session's token, which decides the writes that GitHub accepts. The
// permission prompt is the only approval. When the current turn's chat
// lacks a title or body that bot-sessions issue create or submit sends, the
// prompt starts with a warning, and a body counts only inside a fenced code
// block. Guard denies such a command when it can't read the title or body,
// because the prompt can't show it. A skill's shell command can't ask, so
// guard blocks it.
// Any input guard can't read asks too, because a bot-sessions command must
// never pass unseen.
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
		if in.TranscriptPath == "" {
			return guardAsk(in, noChatWarning+"\n\n"+reason, stdout, stderr)
		}
		missing, unread, unknown, err := chatMissing(in.TranscriptPath, drafts, chatWait)
		if err != nil {
			return guardAsk(in, noChatWarning+"\n\n"+reason, stdout, stderr)
		}
		if unknown {
			msg := denyUnknown
			if unread {
				msg += " " + denyUnread
			}
			return guardDeny(in, msg+"\n\n"+missing, stdout, stderr)
		}
		if missing != "" {
			return guardAsk(in, unshownWarning+"\n\n"+missing+"\n\n"+reason, stdout, stderr)
		}
	}
	return guardAsk(in, reason, stdout, stderr)
}

// noChatWarning starts the prompt when guard can't read the transcript.
const noChatWarning = "Warning: guard can't read the session's chat, so it didn't check that the draft was shown"

// unshownWarning starts the prompt when the chat in the current turn lacks a
// write's title or body that guard can read. The permission prompt can cut
// off a long body, so the chat is where the maintainer usually reads it.
const unshownWarning = "Warning: the chat in this turn lacks this write's exact title or body. Read the full text in this prompt before you approve."

// denyUnknown is guard's message when a write's title or body is one that
// guard can't read, so neither the chat nor the prompt can show it.
const denyUnknown = "bot-sessions guard blocked this write, because it can't read the write's title or body, and the permission prompt must show the full text. A Missing entry with a which clause names text that guard can't read."

// denyUnread follows denyUnknown when guard can't read a title or body, so
// no chat can show it.
const denyUnread = "bot-sessions guard can't read a title or body that the shell expands, that comes from standard input, or that comes from a file it can't read. Pass each one as quoted text, or write the body to a file first: in Bash with a quoted here-document, or in PowerShell with an @'...'@ here-string piped to Set-Content."

// chatWait is how long guard waits for the transcript to show a draft.
// Claude Code can write a text block that the chat showed to the transcript
// seconds after the next tool's hook starts.
var chatWait = 5 * time.Second

// chatMissing reads the current turn's chat from the transcript at path and
// describes each draft it lacks, as unshown does. While a draft that guard
// can read is missing, it reads the transcript again every 100 ms until wait
// has passed.
func chatMissing(path string, drafts []draft, wait time.Duration) (missing string, unread, unknown bool, err error) {
	deadline := time.Now().Add(wait)
	for {
		chat, err := claude.TurnTexts(path)
		if err != nil {
			return "", false, false, err
		}
		missing, unread, unknown = unshown(drafts, chat)
		if missing == "" || unknown || !time.Now().Before(deadline) {
			return missing, unread, unknown, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// draft is the text that one bot-sessions command sends to GitHub, which the chat must show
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
	// cause, such as a draft that guard can't find.
	source string
}

// unshown describes each draft whose title or body chat's messages lack, or
// returns "" when they show them all. A title counts anywhere in a message. A
// body counts only inside one fenced code block, because chat renders prose
// as markdown, which hides link targets and HTML comments. unknown reports
// whether guard couldn't read a title or body, and unread whether the shell,
// standard input or a missing file is the cause.
func unshown(drafts []draft, chat []string) (missing string, unread, unknown bool) {
	var blocks []string
	for i, message := range chat {
		chat[i] = strings.ReplaceAll(message, "\r\n", "\n")
		blocks = append(blocks, codeBlocks(chat[i])...)
	}
	check := func(label string, texts []draftText, places []string) string {
		for _, t := range texts {
			if !t.known {
				unknown = true
			}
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
	return strings.Join(parts, "\n\n"), unread, unknown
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
// which guard leaves unchecked, because bot-sessions installs as an .exe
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

// guardReason describes each bot-sessions command in command that asks, or
// returns "" when command runs none. psExe is the PowerShell program that runs command, or
// "" for a POSIX shell. drafts holds the text that each write sends, and
// creates reports whether command files an issue.
func guardReason(command, psExe, cwd string) (reason string, drafts []draft, creates bool) {
	parts, drafts, creates := guardLine(command, psExe, cwd, 0)
	return strings.Join(parts, "\n\n"), drafts, creates
}

// maxNesting limits how deep guard follows scripts inside scripts, such as
// bash -c "eval '...'".
const maxNesting = 4

// guardLine describes each bot-sessions command in command that asks, one
// prompt text per command. creates reports whether a bot-sessions issue
// create in command, or in a script it runs, files an issue.
func guardLine(command, psExe, cwd string, depth int) (parts []string, drafts []draft, creates bool) {
	powershell := psExe != ""
	line, err := splitCommands(command, powershell)
	if err != nil {
		if mayAsk(command) {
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
				var text string
				switch sub {
				case "restart":
					text = restartPrompt(c, call)
				case "submit":
					var ds []draft
					text, ds = g.submitPrompt(c, call)
					drafts = append(drafts, ds...)
				default:
					text = sessionCommandPrompt(c, call, sub)
				}
				if text != "" {
					parts = append(parts, text)
				}
			}
		}
		// An assignment before a program lasts for that command only.
		if !runsProgram(c.words) && setsGhRepo(c.words) {
			g.ghRepoSet = true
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
		if mayAsk(text) {
			parts = append(parts, "bot-sessions guard doesn't read the commands that the shell expands in this text, and it may write to GitHub:\n\n"+text)
		}
	}
	return parts, drafts, creates
}

// runsProgram reports whether words run gh or bot-sessions, which read a
// GH_REPO assignment before them for that command only.
func runsProgram(words []string) bool {
	return slices.ContainsFunc(words, func(w string) bool { return isProgram(w, "gh") || isProgram(w, "bot-sessions") })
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
	// changed holds each path that an earlier command in the line changes
	// without a text that guard can read, such as a copy's target. A path
	// covers the files under it, because a target may be a folder.
	changed []string
}

type writtenFile struct {
	text string
	// known is false when guard can't tell the text.
	known bool
}

// splitsQuotes reports whether the line's PowerShell splits an argument at
// a ". It asks PowerShell at most once per line. A line that names
// $PSNativeCommandArgumentPassing may set it to Legacy before bot-sessions runs, so it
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
	f, found := g.writtenAt(path)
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
// PowerShell's Set-Content, Out-File, Add-Content and Tee-Object. It marks
// the files that cp, mv, install, ln, Copy-Item, Move-Item, sed -i and git
// checkout, restore and switch change.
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
func (g *lineGuard) psCopy(name string, args []string, dir string) {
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
// the files under it, with a text that guard can't read. A later write to
// one of those files sets its text again.
func (g *lineGuard) markChanged(dir, path string) {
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
func (g *lineGuard) writtenAt(path string) (w writtenFile, found bool) {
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
	// A dash continues a word, so review-gate leaves review unmatched.
	botSession = regexp.MustCompile(`\bbot-sessions(\.exe)?\b[^\n]*\s(` + strings.Join(sessionCommands, "|") + `)([^\w-]|$)`)
)

// createCall matches bot-sessions issue create. It needs the program word,
// so text that only mentions issue creation stays unmatched.
var createCall = regexp.MustCompile(`\bbot-sessions(\.exe)?["']?(\s+-C\s+("[^"]*"|'[^']*'|\S+))*\s+issue\s+create\b`)

// mayCreate guesses whether text that guard can't parse files an issue.
func mayCreate(text string) bool {
	return createCall.MatchString(text)
}

// mayAsk guesses whether text that guard can't parse files an issue, skips a
// failed review, or runs one of sessionCommands.
func mayAsk(text string) bool {
	return botIssue.MatchString(text) || botSkip.MatchString(text) || botSession.MatchString(text)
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

// mayTakeValue reports whether the flag word may take the next word as its
// value. positionals uses it to skip flag values.
func mayTakeValue(word string, boolFlags []string) bool {
	return strings.HasPrefix(word, "-") && !strings.Contains(word, "=") && !slices.Contains(boolFlags, word) &&
		(strings.HasPrefix(word, "--") || len(word) == 2)
}

// issueRepo names the repository that bot-sessions issue create files in,
// without a network call. The repository comes from, in order: repo from
// --repo or a GH_REPO assignment, the GH_REPO environment variable, and the
// remotes in dir. ghRepoSet means an earlier command in the line sets
// GH_REPO, which guard can't follow.
func issueRepo(repo string, ghRepoSet bool, dir string) string {
	switch {
	case repo != "":
		return repo
	case ghRepoSet:
		return "unknown; an earlier command in the line sets GH_REPO"
	case os.Getenv("GH_REPO") != "":
		return os.Getenv("GH_REPO")
	}
	return defaultRepo(dir)
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// defaultRepo is the repository gh picks from the remotes in dir: the one
// saved by gh repo set-default, then the upstream, github and origin
// remotes, in that order. It names where the repository came from.
func defaultRepo(dir string) string {
	entries, _ := (git.Git{}).ConfigMatches(dir, `^remote\..*\.gh-resolved$`)
	for _, e := range entries {
		remote := strings.TrimSuffix(strings.TrimPrefix(e.Key, "remote."), ".gh-resolved")
		value := e.Value
		if value == "base" {
			value = (git.Git{}).RemoteRepo(dir, remote)
		}
		if value != "" {
			return value + " (set with gh repo set-default)"
		}
	}
	for _, remote := range []string{"upstream", "github", "origin"} {
		if r := (git.Git{}).RemoteRepo(dir, remote); r != "" {
			return r + " (from the " + remote + " remote)"
		}
	}
	return "unknown; gh picks it from the folder " + dir
}

// flagTexts returns each named flag's values, in the --flag value,
// --flag=value and -fvalue forms. A value is known when expands shows that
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
	repo = issueRepo(repo, g.ghRepoSet, dir)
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
var findJob = (roborev.Roborev{}).FindJob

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

// sessionCommands are the bot-sessions commands that push a branch, open,
// edit or merge a pull request, approve a plan, or open or close a session.
// A session that runs one acts for the maintainer, so guard asks first.
var sessionCommands = []string{"approve", "build", "continue", "end", "merge", "plan", "prune", "restart", "review", "submit"}

// handOffCommands are the sessionCommands that a ready session hands its
// tab to. bot-sessions records the command, and the session's tab runs it
// after a turn that ends with the session ready.
var handOffCommands = []string{"build", "continue", "end", "plan", "restart", "review"}

// addHandOff says when a session that runs bot-sessions sub hands its tab
// to the command. Outside a session, the command runs at once.
func addHandOff(p *promptLines, sub string) {
	if os.Getenv(ModeEnv) != "" && slices.Contains(handOffCommands, sub) {
		p.add("Session", "when this session's step is done and no other command waits for its tab, the session closes after this turn and the command runs in its tab; otherwise the command runs at once")
	}
}

// sessionCommandPrompt describes bot-sessions sub, one of sessionCommands
// other than restart and submit, which restartPrompt and submitPrompt
// describe: the repository and each
// argument, with issue numbers as #N. It returns ""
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
	p.add("Repository", upstreamRepo(dir))
	addArguments(p, args)
	addHandOff(p, sub)
	return p.String()
}

// draftFile is the text of the draft at path, or else problem says why guard
// can't read it. A draft that an earlier command in the line writes has the
// text that command writes. A written file with the draft's name, under
// another form of its path, leaves the text unknown.
func (g *lineGuard) draftFile(path string) (text, problem string) {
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
}

// submitPrompt describes bot-sessions submit: the repository, and for each
// issue the branch, the remote it is pushed to, and the pull request title
// and body from the issue's draft. drafts holds each title and body for the
// chat check. A draft that guard can't find is unknown, so guard denies the
// call. It returns "" for --help, which submits nothing.
func (g *lineGuard) submitPrompt(c shellCommand, call botSessionsCall) (string, []draft) {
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
	argWarnings(p, c, call.start, "submit something other than this prompt shows")
	if call.unresolved != "" {
		p.add("Warning", fmt.Sprintf("guard can't find the folder -C %s, because cygpath couldn't convert the path, so the repository may differ from this prompt", call.unresolved))
	}
	repo := upstreamRepo(dir)
	p.add("Repository", repo)
	addArguments(p, args)
	unknown := func(source string) (string, []draft) {
		return p.String(), []draft{{action: "bot-sessions submit", repo: repo, titles: []draftText{{source: source}}}}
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
		p.add("Problem", fmt.Sprintf("guard can't find the main worktree (%v)", err))
		return unknown("comes from a main worktree that guard can't find")
	}
	root := filepath.FromSlash(paths[0])
	// bot-sessions opens issue n's worktree in this folder. Git in a folder
	// that it doesn't list acts on the main checkout.
	worktree := func(n int) (string, bool) {
		wt := filepath.Join(root, ".claude", "worktrees", "issue-"+strconv.Itoa(n))
		return wt, slices.ContainsFunc(paths, func(p string) bool {
			a, b := filepath.Clean(filepath.FromSlash(p)), filepath.Clean(wt)
			return a == b || goos == "windows" && strings.EqualFold(a, b)
		})
	}
	var numbers []int
	if *all {
		// --all names each recorded review session with a draft. Each such
		// session has a worktree, and an ended one has none.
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
			return unknown("comes from a range, whose issues guard can't list without GitHub")
		}
		numbers = append(numbers, n)
	}
	pushRemote := "origin"
	if hasRemote(dir, "fork") {
		pushRemote = "fork"
	}
	if r := (git.Git{}).RemoteRepo(dir, pushRemote); r != "" {
		pushRemote += " (" + r + ")"
	}
	var drafts []draft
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
			// drafts guard can't find.
			drafts = append(drafts, draft{action: "bot-sessions submit", repo: repo, titles: []draftText{{source: "comes from " + path + ", which guard can't read: " + problem}}})
			continue
		}
		title, body, err := prdraft.Parse([]byte(text))
		if err != nil {
			p.add("Draft", fmt.Sprintf("(%s: %v; submit stops for #%d before it pushes)", path, err, n))
			continue
		}
		p.add("Title", title)
		p.addText("Body", body)
		drafts = append(drafts, draft{action: "bot-sessions submit", repo: repo, titles: []draftText{{text: title, known: true}}, bodies: []draftText{{text: body, known: true}}})
	}
	return p.String(), drafts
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

// fileBody is the text that bot-sessions issue create reads from file, or a line that says why the
// prompt can't show it. known reports whether guard read the text.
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
// restore or switch may change. whole is set when guard can't tell which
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
// A change that guard can't narrow covers the worktree. --show-cdup names
// the worktree relative to git's folder, so the mark keeps the form of the
// line's paths, where --show-toplevel may give a long or resolved form.
func (g *lineGuard) gitChanges(c shellCommand, dir string) {
	gitDir, sub, args, ok := gitArgs(c.words, dir, !g.ps)
	if !ok || (sub != "checkout" && sub != "restore" && sub != "switch") {
		return
	}
	paths, whole := gitPaths(sub, args)
	// Git expands globs and pathspec magic, such as :/, which guard can't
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
