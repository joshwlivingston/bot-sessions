package guard

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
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

// Run makes Claude Code ask before a shell command writes to GitHub,
// and shows the full text that each write sends. The permission prompt is
// the only approval. When the current turn's chat lacks a write's title or
// body, the prompt starts with a warning, and a body counts only inside a
// fenced code block. Guard denies a write whose title or body it can't read,
// because the prompt can't show it. A skill's shell command can't ask, so
// guard blocks it.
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
// which guard leaves unchecked, because gh and bot-sessions install as .exe
// files.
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
// endpoint: graphql, /graphql, or a full URL to github.com's or a GitHub
// Enterprise host's GraphQL endpoint. gh sends /graphql as a REST POST to the
// API root, and GitHub runs its query field as GraphQL.
func graphqlEndpoint(endpoint string) bool {
	if endpoint == "graphql" {
		return true
	}
	host, path := apiPath(endpoint)
	if host == "" {
		return strings.TrimPrefix(path, "/") == "graphql"
	}
	return path == "/graphql" || path == "/api/graphql"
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
	tokens, ok := graphqlTokens(doc)
	if !ok {
		return false
	}
	for _, t := range tokens {
		if t.kind == graphqlNameToken && (strings.EqualFold(t.text, "mutation") || strings.EqualFold(t.text, "subscription")) {
			return false
		}
	}
	return true
}

// graphqlToken is a name, a string with its quotes, or one other
// character of a GraphQL document.
type graphqlToken struct {
	kind int
	text string
}

const (
	graphqlNameToken = iota + 1
	graphqlStringToken
	graphqlPunctToken
)

// graphqlTokens splits a GraphQL document into tokens, without its
// comments, spaces and commas. A $ and the variable's name after it are two
// tokens. ok is false when a string never ends.
func graphqlTokens(doc string) (tokens []graphqlToken, ok bool) {
	for len(doc) > 0 {
		end, kind := 1, graphqlPunctToken
		switch {
		case doc[0] == '#':
			end, kind = strings.IndexAny(doc, "\r\n"), 0
			if end < 0 {
				end = len(doc)
			}
		case strings.HasPrefix(doc, `"""`):
			end, kind = blockStringEnd(doc), graphqlStringToken
		case doc[0] == '"':
			end, kind = stringEnd(doc), graphqlStringToken
		case strings.IndexByte(" \t\r\n,", doc[0]) >= 0:
			kind = 0
		default:
			if m := graphqlName.FindStringIndex(doc); m != nil {
				end, kind = m[1], graphqlNameToken
			}
		}
		if end < 0 {
			return nil, false
		}
		if kind != 0 {
			tokens = append(tokens, graphqlToken{kind: kind, text: doc[:end]})
		}
		doc = doc[end:]
	}
	return tokens, true
}

// graphqlVars finds the variables that a GraphQL document passes to a
// free-text argument, such as b in body: $b, and maps each one to the
// argument's textKind. A string argument written in the document needs no
// entry, because the whole document counts as a body.
func graphqlVars(doc string) map[string]string {
	tokens, _ := graphqlTokens(doc)
	vars := map[string]string{}
	for i := 0; i+3 < len(tokens); i++ {
		name, colon, dollar, v := tokens[i], tokens[i+1], tokens[i+2], tokens[i+3]
		if name.kind != graphqlNameToken || colon.text != ":" || dollar.text != "$" || v.kind != graphqlNameToken {
			continue
		}
		if kind := textKind(name.text); kind != "" {
			vars[v.text] = kind
		}
	}
	return vars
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

var graphqlName = regexp.MustCompile(`^[_A-Za-z][_0-9A-Za-z]*`)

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

// textNames lists the gh api field and JSON key names whose values GitHub
// stores as prose, in lower case without underscores, by textKind.
var textNames = map[string]string{
	"title": "title", "subject": "title", "committitle": "title", "commitheadline": "title", "headline": "title",
	"body": "body", "message": "body", "description": "body", "notes": "body", "commitmessage": "body", "commitbody": "body",
}

// textKind is title or body when a gh api field or JSON key names free
// text, and "" otherwise. A nested key counts by its last segment, so
// comments[][body] counts as body.
func textKind(key string) string {
	if i := strings.LastIndex(key, "["); i >= 0 {
		key = strings.TrimSuffix(key[i+1:], "]")
	}
	return textNames[strings.ReplaceAll(strings.ToLower(key), "_", "")]
}

// apiTexts collects the titles and bodies that a gh api write sends. fields
// hold the field values with each @file already read. A field counts when
// textKind names its key, or when vars, the GraphQL variables that a
// free-text argument takes, holds it. A graphql call's query counts as a
// body. input is the --input file's text, which guard decodes as JSON when
// it can, and otherwise counts whole as a body.
func apiTexts(endpoint string, fields []apiField, input *draftText, vars map[string]string) (titles, bodies []draftText) {
	graphql := endpoint == "graphql"
	add := func(kind string, t draftText) {
		switch kind {
		case "title":
			titles = append(titles, t)
		case "body":
			bodies = append(bodies, t)
		}
	}
	for _, f := range fields {
		k, v, _ := strings.Cut(f.value, "=")
		kind := textKind(k)
		if graphql && k == "query" {
			kind = "body"
		} else if graphql && vars[k] != "" {
			kind = vars[k]
		}
		add(kind, draftText{text: v, known: f.known})
	}
	if input == nil {
		return titles, bodies
	}
	var doc any
	if !input.known || json.Unmarshal([]byte(input.text), &doc) != nil {
		return titles, append(bodies, *input)
	}
	// walk adds each string under a free-text key. kind, when set, is the
	// free-text kind of every string under v.
	var walk func(key, kind string, v any)
	walk = func(key, kind string, v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, e := range v {
				walk(k, kind, e)
			}
		case []any:
			for _, e := range v {
				walk(key, kind, e)
			}
		case string:
			switch {
			case kind != "":
				add(kind, draftText{text: v, known: true})
			case graphql && key == "query":
				add("body", draftText{text: v, known: true})
			default:
				add(textKind(key), draftText{text: v, known: true})
			}
		}
	}
	walk("", "", doc)
	if req, ok := doc.(map[string]any); ok && graphql {
		variables, _ := req["variables"].(map[string]any)
		for name, kind := range vars {
			if v, ok := variables[name]; ok {
				walk(name, kind, v)
			}
		}
	}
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
// the write's draft when the write sends a title or a body.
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
		vars := map[string]string{}
		for _, f := range read {
			if q, ok := strings.CutPrefix(f.value, "query="); ok {
				maps.Copy(vars, graphqlVars(q))
			}
		}
		var req struct{ Query string }
		if in != nil && json.Unmarshal([]byte(in.text), &req) == nil {
			maps.Copy(vars, graphqlVars(req.Query))
		}
		titles, bodies = apiTexts(strings.Join(endpoint[:min(1, len(endpoint))], ""), read, in, vars)
	case sub == "label create" || sub == "label edit":
		add("Name", positionals(rest, "--force", "-f")...)
		var texts []flagText
		titles, texts = g.ghTexts(c, sub, rest, restExpands, dir)
		showTexts(p, texts)
		bodies = draftTexts(texts)
		add("Color", flagValues(rest, "--color", "-c")...)
	default:
		titleTexts, bodyTexts := g.ghTexts(c, sub, rest, restExpands, dir)
		for _, t := range titleTexts {
			add("Title", t.text)
		}
		titles = titleTexts
		if labels := flagValues(rest, "--label", "-l", "--add-label"); len(labels) > 0 {
			add("Labels", strings.Join(labels, ", "))
		}
		if labels := flagValues(rest, "--remove-label"); len(labels) > 0 {
			add("Labels removed", strings.Join(labels, ", "))
		}
		showTexts(p, bodyTexts)
		bodies = draftTexts(bodyTexts)
		if sub == "pr create" || sub == "pr edit" {
			add("Base", flagValues(rest, "--base", "-B")...)
		}
		if sub == "pr create" {
			add("Head", flagValues(rest, "--head", "-H")...)
		}
	}
	if len(titles)+len(bodies) > 0 && !slices.Contains(valueCommands, sub) {
		d = &draft{action: action, repo: repo, titles: titles, bodies: bodies}
	}
	return p.String(), d
}

// titleFlags and bodyFlags list the long gh flags whose values GitHub
// stores as prose. Every gh command reads them the same way. A -file
// flag's text is the file's.
var (
	titleFlags = []string{"--title", "--subject"}
	bodyFlags  = []string{"--body", "--body-file", "--comment", "--notes", "--notes-file", "--description", "--desc"}
)

// shortTextFlags maps each gh command to its short flags that send free
// text, and each short flag to its long flag. The map is per command,
// because gh reuses short flags: -b is --base in gh issue develop, -F is
// --field in gh workflow run, -d is --draft in gh pr create, and -t is
// --template in gh project item-create.
var shortTextFlags = map[string]map[string]string{
	"issue create":   titleBodyShort,
	"issue new":      titleBodyShort,
	"issue edit":     titleBodyShort,
	"pr create":      titleBodyShort,
	"pr new":         titleBodyShort,
	"pr edit":        titleBodyShort,
	"issue comment":  bodyShort,
	"pr comment":     bodyShort,
	"pr review":      bodyShort,
	"issue close":    {"-c": "--comment"},
	"issue reopen":   {"-c": "--comment"},
	"pr close":       {"-c": "--comment"},
	"pr reopen":      {"-c": "--comment"},
	"pr merge":       {"-t": "--subject", "-b": "--body", "-F": "--body-file"},
	"release create": releaseShort,
	"release edit":   releaseShort,
	"gist create":    {"-d": "--desc"},
	"gist edit":      {"-d": "--desc"},
	"repo create":    {"-d": "--description"},
	"repo edit":      {"-d": "--description"},
	"label create":   {"-d": "--description"},
	"label edit":     {"-d": "--description"},
	"secret set":     {"-b": "--body"},
	"variable set":   {"-b": "--body"},
	"ssh-key add":    {"-t": "--title"},
	"gpg-key add":    {"-t": "--title"},
	// gh repo deploy-key add has three words, and sub holds the first two.
	"repo deploy-key": {"-t": "--title"},
}

var (
	titleBodyShort = map[string]string{"-t": "--title", "-b": "--body", "-F": "--body-file"}
	bodyShort      = map[string]string{"-b": "--body", "-F": "--body-file"}
	releaseShort   = map[string]string{"-t": "--title", "-n": "--notes", "-F": "--notes-file"}
)

// valueCommands send a secret's or a variable's value with --body. The
// value isn't prose, so the chat needn't show it, and the prompt shows it.
var valueCommands = []string{"secret set", "variable set"}

// flagText is a body that a gh flag sends, with the heading that the
// prompt shows it under.
type flagText struct {
	draftText
	heading string
}

// ghTexts finds the titles and bodies in the arguments after gh sub, flag
// by flag in the order of titleFlags and bodyFlags. expands holds whether
// the shell expands each argument.
func (g *lineGuard) ghTexts(c shellCommand, sub string, args []string, expands []bool, dir string) (titles []draftText, bodies []flagText) {
	args, expands = ungroupFlags(args, expands, append(slices.Clone(ghBoolFlags[sub]), textCommandBools[sub]...))
	names := func(long string) []string {
		names := []string{long}
		for short, l := range shortTextFlags[sub] {
			if l == long {
				names = append(names, short)
			}
		}
		return names
	}
	for _, f := range titleFlags {
		titles = append(titles, flagTexts(args, expands, names(f)...)...)
	}
	for _, f := range bodyFlags {
		// gh pr review --comment takes no value.
		if slices.Contains(ghBoolFlags[sub], f) {
			continue
		}
		heading := "Body"
		if f == "--description" || f == "--desc" {
			heading = "Description"
		}
		for _, t := range flagTexts(args, expands, names(f)...) {
			if !strings.HasSuffix(f, "-file") {
				bodies = append(bodies, flagText{draftText: t, heading: heading})
				continue
			}
			text, known := g.fileBody(c, t.text, dir)
			bodies = append(bodies, flagText{draftText: draftText{text: text, known: known && t.known}, heading: heading + " (from " + t.text + ")"})
		}
	}
	if sub == "release create" {
		for _, w := range args {
			name, _, _ := strings.Cut(w, "=")
			if name == "--generate-notes" || name == "--notes-from-tag" {
				// gh writes these notes itself, so the chat can't have
				// shown them.
				bodies = append(bodies, flagText{draftText: draftText{text: "(written by gh " + name + ")", source: "gh release create " + name + " writes; pass the notes with --notes-file instead"}, heading: "Body"})
			}
		}
	}
	if sub == "pr create" && slices.ContainsFunc(args, isFillFlag) {
		// gh writes each text that the command leaves out from the commits,
		// so the chat can't have shown it.
		const fill = "(written from the commits)"
		if len(titles) == 0 {
			titles = append(titles, draftText{text: fill, source: "gh pr create --fill writes from the commits; pass the title with --title instead"})
		}
		if len(bodies) == 0 {
			bodies = append(bodies, flagText{draftText: draftText{text: fill, source: "gh pr create --fill writes from the commits; pass the body with --body-file instead"}, heading: "Body"})
		}
	}
	return titles, bodies
}

// textCommandBools lists the flags without a value of the gh commands with
// text flags that ghBoolFlags leaves out. They stay out of ghBoolFlags,
// which positionals uses to find an issue or PR number.
var textCommandBools = map[string][]string{
	"pr create":      prCreateBools,
	"pr new":         prCreateBools,
	"issue create":   {"-w", "--web", "-e", "--editor"},
	"issue new":      {"-w", "--web", "-e", "--editor"},
	"release create": {"-d", "--draft", "-p", "--prerelease", "--generate-notes", "--latest", "--verify-tag", "--notes-from-tag"},
	"release edit":   {"--draft", "--prerelease", "--latest", "--verify-tag"},
	"gist create":    {"-p", "--public", "-w", "--web"},
}

var prCreateBools = []string{"-d", "--draft", "-w", "--web", "-e", "--editor", "-f", "--fill", "--fill-first", "--fill-verbose", "--dry-run", "--no-maintainer-edit"}

// ungroupFlags splits each word that groups short flags after a short flag
// in bools, such as -st in gh pr merge, into one word per flag. pflag reads
// the rest of the word after the last of bools as the next flag, with its
// value glued on or in the next word. A flag's value, and each word after
// --, stays whole.
func ungroupFlags(args []string, expands []bool, bools []string) ([]string, []bool) {
	var outArgs []string
	var outExpands []bool
	isValue := false
	for i, a := range args {
		if !isValue && a == "--" {
			return append(outArgs, args[i:]...), append(outExpands, expands[i:]...)
		}
		words := []string{a}
		if !isValue && len(a) > 2 && a[0] == '-' && a[1] != '-' && slices.Contains(bools, a[:2]) {
			words = nil
			rest := a[1:]
			for rest != "" && slices.Contains(bools, "-"+rest[:1]) {
				words = append(words, "-"+rest[:1])
				rest = rest[1:]
			}
			if rest != "" {
				words = append(words, "-"+rest)
			}
		}
		for _, w := range words {
			outArgs = append(outArgs, w)
			outExpands = append(outExpands, expands[i])
		}
		isValue = !isValue && mayTakeValue(words[len(words)-1], bools)
	}
	return outArgs, outExpands
}

// showTexts adds each body to p under its heading. A description takes one
// line.
func showTexts(p *promptLines, texts []flagText) {
	for _, t := range texts {
		if t.heading == "Description" {
			p.add(t.heading, t.text)
			continue
		}
		p.addText(t.heading, t.text)
	}
}

func draftTexts(texts []flagText) []draftText {
	var out []draftText
	for _, t := range texts {
		out = append(out, t.draftText)
	}
	return out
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
var sessionCommands = []string{"approve", "build", "continue", "end", "merge", "plan", "prune", "restart", "review", "start", "submit"}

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

// fileBody is the text gh reads from file, or a line that says why the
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

// gitPushArgs finds git push in words and returns the folder git runs in
// and the arguments after push.
func gitPushArgs(words []string, dir string, posix bool) (string, []string, bool) {
	gitDir, sub, args, ok := gitArgs(words, dir, posix)
	if !ok || sub != "push" {
		return "", nil, false
	}
	return gitDir, args, true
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

// pushPrompt describes a git push: the remote and its repository, the
// branch and the commits that the remote lacks.
func (g *lineGuard) pushPrompt(c shellCommand, dir string, args []string) string {
	pos := positionals(args, "-u", "--set-upstream", "-f", "--force", "--force-with-lease", "--tags", "--all", "--dry-run", "-n", "--no-verify", "-q", "--quiet", "-v", "--verbose", "--follow-tags", "--delete", "-d", "--atomic", "--porcelain", "--progress", "--prune", "--mirror")
	gitIn := func(args ...string) string {
		out, _ := (git.Git{}).Output(dir, args...)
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
	if r := (git.Git{}).RemoteRepo(dir, remote); r != "" {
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
