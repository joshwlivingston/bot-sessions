package guard

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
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
	"unicode/utf16"

	"github.com/joshwlivingston/bot-sessions/internal/gitremote"
	"github.com/joshwlivingston/bot-sessions/internal/issueflags"
	"github.com/joshwlivingston/bot-sessions/internal/transcript"
)

// goos is runtime.GOOS. Tests replace it to stand in for Windows.
var goos = runtime.GOOS

type guardInput struct {
	HookEventName string          `json:"hook_event_name"`
	ToolName      string          `json:"tool_name"`
	ToolInput     json.RawMessage `json:"tool_input"`
	Command       string          `json:"command"`
	Cwd           string          `json:"cwd"`
	// TranscriptPath is the session's transcript, where guard finds the
	// drafts shown in chat.
	TranscriptPath string `json:"transcript_path"`
	// ToolUseID names the current tool call, which the transcript already
	// holds when the hook runs.
	ToolUseID string `json:"tool_use_id"`
}

// Run makes Claude Code ask before a shell command writes to GitHub,
// and shows the exact text the command sends. Writes that the maintainer
// approved in chat run without a prompt, each one once. A skill's shell
// command can't ask, so guard blocks it. Any input guard can't read asks
// too, because a GitHub write must never pass unseen.
//
// Run reads the hook input from stdin and returns the exit code.
func Run(stdin io.Reader, stdout, stderr io.Writer) int {
	var in guardInput
	data, err := io.ReadAll(stdin)
	if err == nil {
		err = json.Unmarshal(data, &in)
	}
	if err != nil {
		return guardDecision(in, "ask", fmt.Sprintf("bot-sessions guard couldn't read the hook input (%v), so it asks for every command.", err), stdout, stderr)
	}
	command, ok := in.command()
	if !ok {
		return guardDecision(in, "ask", "bot-sessions guard found no command in the tool input, so it asks.\n\nTool input:\n"+string(in.ToolInput), stdout, stderr)
	}
	drafts := &chatDrafts{path: in.TranscriptPath, toolUseID: in.ToolUseID}
	reason, approved := guardReason(command, in.ToolName == "PowerShell", in.Cwd, drafts)
	if reason == "" {
		return 0
	}
	if approved && in.HookEventName != "PreSkillShellCommand" && !drafts.repeatsWrite(command, in.ToolName == "PowerShell", in.Cwd) {
		return guardDecision(in, "allow", "bot-sessions guard: the maintainer approved this write in chat.", stdout, stderr)
	}
	return guardDecision(in, "ask", reason, stdout, stderr)
}

func (in guardInput) command() (string, bool) {
	var ti struct {
		Command *string `json:"command"`
	}
	if len(in.ToolInput) > 0 && json.Unmarshal(in.ToolInput, &ti) == nil && ti.Command != nil {
		return *ti.Command, true
	}
	if in.Command != "" {
		return in.Command, true
	}
	return "", false
}

// guardDecision writes decision, which is "ask" or "allow", as the hook's
// output. A skill's shell command is blocked instead.
func guardDecision(in guardInput, decision, reason string, stdout, stderr io.Writer) int {
	if in.HookEventName == "PreSkillShellCommand" {
		fmt.Fprintln(stderr, "A skill's shell command can't ask for approval, so bot-sessions guard blocked it. Run the command in the Bash or PowerShell tool instead.\n\n"+reason)
		return 2
	}
	json.NewEncoder(stdout).Encode(map[string]any{
		"hookSpecificOutput": map[string]string{
			"hookEventName":            "PreToolUse",
			"permissionDecision":       decision,
			"permissionDecisionReason": reason,
		},
	})
	return 0
}

// guardReason describes each GitHub write in command, or returns "" when
// command makes none. approved reports whether the maintainer approved
// every write in chat.
func guardReason(command string, powershell bool, cwd string, drafts *chatDrafts) (reason string, approved bool) {
	parts, approved := guardLine(command, powershell, cwd, drafts, 0)
	var texts []string
	for _, p := range parts {
		texts = append(texts, p.text)
	}
	return strings.Join(texts, "\n\n"), approved
}

// guardPart is the prompt text for one GitHub write, and the key that
// tells writes apart.
type guardPart struct {
	text string
	// key is the write's values and texts without where each text comes
	// from, so the same body read from another file is the same write.
	key string
	// values is the key without the texts.
	values string
	// approved is set when the maintainer approved the write in chat.
	approved bool
}

// plainPart is a part whose whole text tells it apart.
func plainPart(text string) guardPart {
	return guardPart{text: text, key: text, values: text}
}

// chatDrafts reads the transcript once, on the first value that guard
// checks.
type chatDrafts struct {
	path string
	// toolUseID is the current tool call, which never counts as a run since
	// the approval.
	toolUseID string
	loaded    bool
	texts     []string
	// approved is the agent's last message before the maintainer's latest
	// typed message, when that message is approve. It is nil otherwise.
	approved *approvedDraft
	// ran holds the commands of the tool calls after the approval.
	ran []toolCall
}

// approvedDraft is the message that the maintainer approved.
type approvedDraft struct {
	// prose is the message's text outside its code blocks, where the draft
	// shows every value except the body.
	prose    string
	sections []draftSection
}

// draftSection is one fenced code block and the prose between the previous
// block and it. A draft for several writes shows each write's values in
// the section that ends with its body.
type draftSection struct {
	prose string
	body  string
}

// approvalReply is the typed message that approves the draft right before
// it.
const approvalReply = "approve"

// chatActions lists the writes that guard lets the maintainer approve in
// chat. Guard can check everything that each of them sends against the
// draft.
var chatActions = []string{"bot-sessions issue", "gh issue comment", "gh issue edit", "gh pr comment", "gh pr create", "gh pr edit"}

func (d *chatDrafts) load() {
	if d.loaded {
		return
	}
	d.loaded = true
	d.readTranscript()
}

// approvedToken reports whether text shows value as a whole word, so #4
// doesn't match #45 and bug doesn't match debug. A value that starts with
// # may follow a repository, as in o/r#4.
func approvedToken(text, value string) bool {
	if value == "" {
		return false
	}
	for i := 0; ; {
		j := strings.Index(text[i:], value)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(value)
		before := value[0] == '#' || start == 0 || !isNameChar(text[start-1])
		// A sentence may end right after the value.
		after := end == len(text) || !isNameChar(text[end]) || text[end] == '.' && (end+1 == len(text) || !isNameChar(text[end+1]))
		if before && after {
			return true
		}
		i = start + 1
	}
}

func isNameChar(b byte) bool {
	return b >= '0' && b <= '9' || b == '/' || b == '_' || b == '-' || b == '.' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// approvedLine reports whether a line of text shows value in full: the
// whole line, or the text after a label such as "Title:". Markdown marks
// around either one don't count.
func approvedLine(text, value string) bool {
	if value == "" {
		return false
	}
	const marks = " \t*_`\"'#->"
	for _, line := range strings.Split(text, "\n") {
		line = strings.Trim(line, marks+"\r")
		_, afterLabel, labeled := strings.Cut(line, ":")
		if line == value || labeled && strings.Trim(afterLabel, marks) == value {
			return true
		}
	}
	return false
}

// repeatsWrite reports whether a write in command repeats an earlier write
// in command, or a write of a tool call after the approval, as guard reads
// each command in cwd. A write is known by its key, so a retry with other
// spacing or another body file is the same write. Each approved write runs
// once, and a tool call later in the same message never counts as one that
// ran.
func (d *chatDrafts) repeatsWrite(command string, powershell bool, cwd string) bool {
	writes, _ := guardLine(command, powershell, cwd, nil, 0)
	d.load()
	ran, ranValues := map[string]bool{}, map[string]bool{}
	for _, c := range d.ran {
		parts, _ := guardLine(c.command, c.powershell, cwd, d, 0)
		for _, p := range parts {
			// Guard reads an earlier write's body file now, after the write
			// ran. The file may have changed since, unless the draft still
			// approves the write as guard reads it.
			if p.approved {
				ran[p.key] = true
			} else {
				ranValues[p.values] = true
			}
		}
	}
	seen := map[string]bool{}
	for _, w := range writes {
		if ran[w.key] || ranValues[w.values] || seen[w.key] {
			return true
		}
		seen[w.key] = true
	}
	return false
}

// matches reports whether text equals the whole content of a fenced code
// block that the agent wrote before the maintainer's latest typed message.
// A code block shows its raw text, so the maintainer read exactly what gh
// sends. A draft in the same turn as the command never counts, because the
// maintainer hasn't had a turn to read it.
func (d *chatDrafts) matches(text string) bool {
	text = normalizeDraft(text)
	if d == nil || text == "" {
		return false
	}
	d.load()
	return slices.Contains(d.texts, text)
}

func normalizeDraft(text string) string {
	return strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
}

// readTranscript reads the session's transcript in one pass. It fills
// texts with the fenced code blocks in the text of assistant messages
// written before the latest message that the maintainer typed. When that
// message is approve, it fills approved with the agent's last message
// before it, and ran with the commands of the tool calls after it.
//
// Thinking blocks, tool inputs and tool results hold no text, so they never
// count. Claude Code marks a typed message with origin kind "human"; a
// notification, an interruption, a summary and anything a session writes
// lack it. Claude Code saves each part of a message as its own line, with
// the message's id. A transcript that can't be read gives nothing.
func (d *chatDrafts) readTranscript() {
	if d.path == "" {
		return
	}
	f, err := os.Open(d.path)
	if err != nil {
		return
	}
	defer f.Close()
	var drafts, pending []string
	var ran []toolCall
	var approved *approvedDraft
	var lastID string
	var lastText []string
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 64<<20)
	for sc.Scan() {
		var line struct {
			Type        string `json:"type"`
			IsMeta      bool   `json:"isMeta"`
			IsSidechain bool   `json:"isSidechain"`
			Origin      struct {
				Kind string `json:"kind"`
			} `json:"origin"`
			Message struct {
				ID      string          `json:"id"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil || line.IsSidechain {
			continue
		}
		text := transcript.ContentText(line.Message.Content)
		switch {
		case line.Type == "assistant":
			pending = append(pending, codeBlocks(text)...)
			if line.Message.ID == "" || line.Message.ID != lastID {
				lastID, lastText = line.Message.ID, nil
			}
			if text != "" {
				lastText = append(lastText, text)
			}
			if approved != nil {
				ran = append(ran, toolCommands(line.Message.Content, d.toolUseID)...)
			}
		case line.Type == "user" && line.Origin.Kind == "human" && !line.IsMeta && strings.TrimSpace(text) != "":
			drafts = append(drafts, pending...)
			pending, ran, approved = nil, nil, nil
			if strings.EqualFold(strings.TrimSpace(text), approvalReply) {
				all := strings.Join(lastText, "\n")
				sections, prose := splitFences(all)
				approved = &approvedDraft{prose: prose, sections: sections}
			}
		}
	}
	if sc.Err() != nil {
		return
	}
	d.texts, d.approved, d.ran = drafts, approved, ran
}

// toolCall is a shell command that an earlier tool call ran.
type toolCall struct {
	command    string
	powershell bool
}

// toolCommands returns the command of each tool call in content, except
// the call named skipID.
func toolCommands(content json.RawMessage, skipID string) []toolCall {
	var parts []struct {
		Type  string `json:"type"`
		ID    string `json:"id"`
		Name  string `json:"name"`
		Input struct {
			Command string `json:"command"`
		} `json:"input"`
	}
	json.Unmarshal(content, &parts)
	var commands []toolCall
	for _, p := range parts {
		if p.Type == "tool_use" && p.ID != skipID {
			commands = append(commands, toolCall{p.Input.Command, p.Name == "PowerShell"})
		}
	}
	return commands
}

// codeBlocks returns the normalized content of each fenced code block in
// markdown.
func codeBlocks(markdown string) []string {
	sections, _ := splitFences(markdown)
	var blocks []string
	for _, s := range sections {
		blocks = append(blocks, s.body)
	}
	return blocks
}

// splitFences returns a section for each fenced code block in markdown,
// with the block's normalized content, and the lines outside every block.
// A block opens with three or more backticks or tildes and closes with a
// fence of the same character that is at least as long. The lines of a
// block that never closes count as neither.
func splitFences(markdown string) (sections []draftSection, prose string) {
	var body, outside []string
	// since is where the prose of the next section starts in outside.
	since := 0
	fence := ""
	for _, line := range strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimLeft(line, " ")
		if fence == "" {
			if len(line)-len(trimmed) <= 3 && (strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")) {
				fence = trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, trimmed[:1]))]
				body = nil
				continue
			}
			outside = append(outside, line)
			continue
		}
		if len(line)-len(trimmed) <= 3 && strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]+" ") == "" {
			if b := normalizeDraft(strings.Join(body, "\n")); b != "" {
				sections = append(sections, draftSection{prose: strings.Join(outside[since:], "\n"), body: b})
				since = len(outside)
			}
			fence = ""
			continue
		}
		body = append(body, line)
	}
	return sections, strings.Join(outside, "\n")
}

// maxNesting limits how deep guard follows scripts inside scripts, such as
// bash -c "eval '...'".
const maxNesting = 4

// guardLine describes each GitHub write in command, one part per write,
// and reports whether the maintainer approved every one of them in chat.
// A write that guard can't fully read is never approved.
func guardLine(command string, powershell bool, cwd string, drafts *chatDrafts, depth int) ([]guardPart, bool) {
	line, err := splitCommands(command, powershell)
	if err != nil {
		if mayWrite(command) {
			return []guardPart{plainPart(fmt.Sprintf("bot-sessions guard couldn't parse this command (%v), and it may write to GitHub:\n\n%s", err, command))}, false
		}
		return nil, false
	}
	g := &lineGuard{ps: powershell, line: line, cwd: cwd, drafts: drafts, dirs: map[int][]string{}, written: map[string]writtenFile{}}
	var parts []guardPart
	approved := true
	add := func(part guardPart, ok bool) {
		parts = append(parts, part)
		approved = approved && ok
	}
	for _, c := range line.cmds {
		if g.changeDir(c) {
			continue
		}
		dir := g.dir(g.scopeOf(c))
		args, repo, isGh := ghArgs(c.words)
		if isGh && !isReadOnly(args, c.expands[len(c.words)-len(args):]) {
			add(g.ghPrompt(c, args, repo, dir))
		}
		if sub, repo, ok := botSessionsIssueArgs(c); ok {
			if r, ok := g.issuePrompt(c, sub, repo, dir); r.text != "" {
				add(r, ok)
			}
		}
		// An assignment before gh lasts for that command only.
		if !isGh && setsGhRepo(c.words) {
			g.ghRepoSet = true
		}
		if gitDir, args, ok := gitPushArgs(c.words, dir, !powershell); ok {
			add(plainPart(g.pushPrompt(c, gitDir, args)), false)
		}
		script, inner, ok, err := innerScript(c.words, powershell)
		if !ok && err == nil {
			script, ok, err = g.shellInput(c, dir)
		}
		switch {
		case err != nil:
			add(plainPart(fmt.Sprintf("bot-sessions guard can't read the script that this command runs (%v):\n\n%s", err, c.text)), false)
		case ok && depth >= maxNesting:
			add(plainPart("bot-sessions guard stops reading scripts nested this deep:\n\n"+c.text), false)
		case ok:
			if nested, ok := guardLine(script, inner, dir, drafts, depth+1); len(nested) > 0 {
				parts = append(parts, nested...)
				approved = approved && ok
			}
		}
		g.recordWrites(c, dir)
	}
	for _, text := range line.unparsed {
		if mayWrite(text) {
			add(plainPart("bot-sessions guard doesn't read the commands that the shell expands in this text, and it may write to GitHub:\n\n"+text), false)
		}
	}
	return parts, approved && len(parts) > 0
}

// setsGhRepo reports whether words may set GH_REPO for the rest of the
// line. Any mention counts, because a shell has many ways to set it.
func setsGhRepo(words []string) bool {
	return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(strings.ToUpper(w), "GH_REPO") })
}

// lineGuard holds what guard learns while it walks one command line.
type lineGuard struct {
	ps   bool
	line shellLine
	cwd  string
	// ghRepoSet is set once a command in the line sets GH_REPO.
	ghRepoSet bool
	// drafts holds the texts shown in chat that a body may match.
	drafts *chatDrafts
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
// PowerShell's Set-Content, Out-File and Add-Content.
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
		_, appendTo := named["-append"]
		appendTo = appendTo || name == "add-content"
		paths := pos[:min(1, len(pos))]
		for _, k := range []string{"-path", "-filepath", "-literalpath"} {
			if v, ok := named[k]; ok {
				paths = []string{v}
			}
		}
		w := writtenFile{}
		if v, ok := named["-value"]; ok && !appendTo {
			w = g.literal(v + "\n")
		} else if c.hasStdin && !appendTo {
			w = g.stdinText(c)
		}
		for _, p := range paths {
			g.record(dir, p, w)
		}
	}
}

func (g *lineGuard) record(dir, path string, w writtenFile) {
	if p, ok := resolvePath(dir, path, !g.ps); ok {
		g.written[p] = w
	}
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

// literal is text that came from command words. The parser expands no
// variables or substitutions, so text with $ is unknown.
func (g *lineGuard) literal(text string) writtenFile {
	return writtenFile{text, !strings.Contains(text, "$") && (g.ps || !strings.Contains(text, "`"))}
}

// psParams reads PowerShell parameters, whose names ignore case and may be
// shortened. Each -Name takes the next word as its value unless it is one
// of switches. Shortened names are returned in full when they match one of
// knownParams.
func psParams(args []string, switches ...string) (map[string]string, []string) {
	named := map[string]string{}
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
			named[name] = a[len(a)-len(value):]
		case slices.Contains(switches, name):
			named[name] = ""
		case i+1 < len(args):
			named[name] = args[i+1]
			i++
		default:
			named[name] = ""
		}
	}
	return named, pos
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
// returns the script and whether PowerShell parses it.
func innerScript(words []string, powershell bool) (script string, ps, ok bool, err error) {
	for i, w := range words {
		args := words[i+1:]
		lower := strings.ToLower(w)
		switch {
		case isShell(w):
			for j, a := range args {
				if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a, "c") && j+1 < len(args) {
					return args[j+1], false, true, nil
				}
			}
			return "", false, false, nil
		case isProgram(w, "pwsh") || isProgram(w, "powershell"):
			for j, a := range args {
				la := strings.ToLower(a)
				switch {
				case la == "-e" || la == "-ec" || len(la) >= 4 && strings.HasPrefix("-encodedcommand", la):
					if j+1 >= len(args) {
						return "", true, false, nil
					}
					s, err := decodeEncodedCommand(args[j+1])
					return s, true, err == nil, err
				case la == "-c" || len(la) >= 3 && strings.HasPrefix("-command", la):
					return strings.Join(args[j+1:], " "), true, true, nil
				case la == "-f" || len(la) >= 3 && strings.HasPrefix("-file", la):
					return "", true, false, nil
				}
			}
			// Windows PowerShell runs its arguments as a command.
			if isProgram(w, "powershell") {
				if pos := positionals(args, "-NoProfile", "-NoLogo", "-NonInteractive", "-Sta", "-Mta"); len(pos) > 0 {
					return strings.Join(pos, " "), true, true, nil
				}
			}
			return "", true, false, nil
		case lower == "eval" && !powershell:
			return strings.Join(args, " "), false, len(args) > 0, nil
		case powershell && (lower == "iex" || lower == "invoke-expression"):
			if len(args) > 0 && strings.EqualFold(args[0], "-Command") {
				args = args[1:]
			}
			if len(args) == 0 {
				return "", true, false, fmt.Errorf("its script comes from the pipeline")
			}
			return strings.Join(args, " "), true, true, nil
		case isProgram(w, "cmd"):
			for j, a := range args {
				if strings.EqualFold(a, "/c") || strings.EqualFold(a, "/k") {
					return strings.Join(args[j+1:], " "), false, true, nil
				}
			}
			return "", false, false, nil
		}
	}
	return "", false, false, nil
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
)

// mayWrite guesses whether text that guard can't parse writes to GitHub.
func mayWrite(text string) bool {
	return ghWord.MatchString(text) && writeWord.MatchString(text) || gitPush.MatchString(text) || botIssue.MatchString(text)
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
// false when such a path can't be converted.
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
// value, by the same guess that positionals makes.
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
// acts on, without a network call. It returns the text of the prompt's
// Repository and Number lines. The repository comes from, in order: an
// issue or PR URL, a literal gh api endpoint, repo from --repo or a GH_REPO
// assignment, the GH_REPO environment variable, and the remotes in dir.
// ghRepoSet means an earlier command in the line sets GH_REPO, which guard
// can't follow.
func ghTarget(args []string, repo string, ghRepoSet bool, dir string) (string, string) {
	number := ""
	if len(args) > 0 && args[0] == "api" {
		if endpoint := positionals(args[1:], apiBoolFlags...); len(endpoint) > 0 {
			if m := apiRepo.FindStringSubmatch(endpoint[0]); m != nil {
				return m[1], apiNumberOf(endpoint[0])
			}
			number = apiNumberOf(endpoint[0])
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
	cmd := exec.Command("git", "config", "--get-regexp", `^remote\..*\.gh-resolved$`)
	cmd.Dir = dir
	out, _ := cmd.Output()
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		key, value, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		remote := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".gh-resolved")
		if value == "base" {
			value = gitremote.Repo(dir, remote)
		}
		if value != "" {
			return value + " (set with gh repo set-default)"
		}
	}
	for _, remote := range []string{"upstream", "github", "origin"} {
		if r := gitremote.Repo(dir, remote); r != "" {
			return r + " (from the " + remote + " remote)"
		}
	}
	return "unknown; gh picks it from the folder " + dir
}

var apiBoolFlags = []string{"--paginate", "--include", "-i", "--silent", "--verbose", "--slurp"}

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

// isReadOnly reports whether gh runs args without writing. expands holds,
// for each argument, whether the shell may expand it.
func isReadOnly(args []string, expands []bool) bool {
	if slices.Contains(args, "--help") {
		return true
	}
	if len(args) > 0 && args[0] == "api" {
		method, fields, input := apiFlags(args[1:])
		if isGraphqlQuery(args[1:], expands[1:]) {
			return true
		}
		if method != "" {
			return strings.EqualFold(method, "GET")
		}
		return len(fields) == 0 && input == ""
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
// can't follow. An argument that the shell may expand could add a field or
// a flag, so any such argument fails the check.
func isGraphqlQuery(args []string, expands []bool) bool {
	if slices.Contains(expands, true) {
		return false
	}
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
	return queries == 1 && slices.Equal(endpoint, []string{"graphql"})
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

// blockStringEnd is the length of the """ string that starts doc, or -1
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

// stringEnd is the length of the " string that starts doc, or -1 when it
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

// apiField is one -f, -F, --field or --raw-field value. typed is set for
// -F and --field, which read @file values from a file.
type apiField struct {
	value string
	typed bool
}

// apiFlags reads gh api's method, its fields and its --input file.
func apiFlags(args []string) (method string, fields []apiField, input string) {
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
		case a == "-X" || a == "--method":
			method = next()
		case strings.HasPrefix(a, "--method="):
			method = strings.TrimPrefix(a, "--method=")
		case strings.HasPrefix(a, "-X"):
			method = a[2:]
		case a == "-f" || a == "-F" || a == "--field" || a == "--raw-field":
			fields = append(fields, apiField{next(), a == "-F" || a == "--field"})
		case strings.HasPrefix(a, "--field=") || strings.HasPrefix(a, "--raw-field="):
			name, v, _ := strings.Cut(a, "=")
			fields = append(fields, apiField{v, name == "--field"})
		case (strings.HasPrefix(a, "-f") || strings.HasPrefix(a, "-F")) && len(a) > 2:
			fields = append(fields, apiField{a[2:], a[1] == 'F'})
		case a == "--input":
			input = next()
		case strings.HasPrefix(a, "--input="):
			input = strings.TrimPrefix(a, "--input=")
		}
	}
	return method, fields, input
}

// flagValues returns the values of the named flags, in the --flag value,
// --flag=value and -fvalue forms.
func flagValues(args []string, names ...string) []string {
	var values []string
	for i := 0; i < len(args); i++ {
		for _, n := range names {
			switch {
			case args[i] == n && i+1 < len(args):
				values = append(values, args[i+1])
				i++
			case strings.HasPrefix(n, "--") && strings.HasPrefix(args[i], n+"="):
				values = append(values, args[i][len(n)+1:])
			case !strings.HasPrefix(n, "--") && strings.HasPrefix(args[i], n) && len(args[i]) > len(n):
				values = append(values, args[i][len(n):])
			default:
				continue
			}
			break
		}
	}
	return values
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
// shows the raw command under the prompt, so the prompt leaves it out. It
// also reports whether the maintainer approved every value in chat.
func (g *lineGuard) ghPrompt(c shellCommand, args []string, repo, dir string) (guardPart, bool) {
	p := &promptLines{drafts: g.drafts}
	add, addText := p.add, p.addText
	action := "gh"
	if len(args) > 0 && args[0] == "api" {
		action = "gh api"
	} else if len(args) > 0 {
		action = "gh " + strings.Join(args[:min(2, len(args))], " ")
	}
	add("Action", action)
	repo, number := ghTarget(args, repo, g.ghRepoSet, dir)
	add("Repository", repo)
	if number != "" {
		add("Number", number)
	}
	sub := strings.Join(args[:min(2, len(args))], " ")
	rest := args[min(2, len(args)):]
	switch {
	case len(args) > 0 && args[0] == "api":
		method, fields, input := apiFlags(args[1:])
		if method == "" {
			method = "POST"
		}
		add("Method", strings.ToUpper(method))
		add("Endpoint", positionals(args[1:], apiBoolFlags...)...)
		for _, f := range fields {
			k, v, _ := strings.Cut(f.value, "=")
			if file, ok := strings.CutPrefix(v, "@"); ok && f.typed {
				text, known := g.fileText(c, file, dir)
				addText("Field "+k+" (from "+file+")", text, known)
				continue
			}
			add("Field "+k, v)
		}
		if input != "" {
			text, known := g.fileText(c, input, dir)
			addText("Input ("+input+")", text, known)
		}
	case sub == "label create" || sub == "label edit":
		add("Name", positionals(rest, "--force", "-f")...)
		add("Description", flagValues(rest, "--description", "-d")...)
		add("Color", flagValues(rest, "--color", "-c")...)
	default:
		add("Title", flagValues(rest, "--title", "-t")...)
		if labels := flagValues(rest, "--label", "-l", "--add-label"); len(labels) > 0 {
			add("Labels", strings.Join(labels, ", "))
		}
		if labels := flagValues(rest, "--remove-label"); len(labels) > 0 {
			add("Labels removed", strings.Join(labels, ", "))
		}
		bodyFlags := []string{"--body", "-b"}
		if sub == "issue close" || sub == "pr close" || sub == "pr merge" {
			bodyFlags = []string{"--comment", "-c", "--body", "-b"}
		}
		for _, b := range flagValues(rest, bodyFlags...) {
			addText("Body", b, g.literal(b).known)
		}
		for _, f := range flagValues(rest, "--body-file", "-F") {
			text, known := g.fileText(c, f, dir)
			addText("Body (from "+f+")", text, known)
		}
		if sub == "pr create" || sub == "pr edit" {
			add("Base", flagValues(rest, "--base", "-B")...)
		}
		if sub == "pr create" {
			add("Head", flagValues(rest, "--head", "-H")...)
		}
	}
	return p.part(slices.Contains(chatActions, action) && sendsOnlyShown(sub, rest) && p.approved())
}

// chatFlags lists the flags of the writes approved in chat whose values
// the prompt shows. Any other flag, such as --fill, --reviewer or
// --delete-last, changes what the write does in a way that the draft can't
// show.
var chatFlags = []string{"--repo", "-R", "--title", "-t", "--body", "-b", "--body-file", "-F", "--label", "-l", "--add-label", "--base", "-B"}

// sendsOnlyShown reports whether the arguments after a gh write use only
// chatFlags, and set what the write needs: a body for a comment, a title
// and a body for a new PR, and something to change for an edit.
func sendsOnlyShown(sub string, rest []string) bool {
	shown := chatFlags
	if sub == "pr create" {
		// Only gh pr create takes a head branch, and its prompt shows it.
		shown = append(slices.Clip(chatFlags), "--head", "-H")
	}
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		name, _, glued := strings.Cut(a, "=")
		switch {
		case a == "--":
			i = len(rest)
		case slices.Contains(shown, a):
			i++
		case strings.HasPrefix(a, "--"):
			if !glued || !slices.Contains(shown, name) {
				return false
			}
		case strings.HasPrefix(a, "-") && len(a) > 1:
			if len(a) < 3 || !slices.Contains(shown, a[:2]) {
				return false
			}
		}
	}
	has := func(names ...string) bool { return len(flagValues(rest, names...)) > 0 }
	body := has("--body", "-b", "--body-file", "-F")
	switch sub {
	case "issue comment", "pr comment":
		return body
	case "pr create":
		return body && has("--title", "-t")
	}
	return body || has("--title", "-t", "--label", "-l", "--add-label", "--base", "-B")
}

// promptLines builds a permission prompt's text, one labeled line at a
// time.
type promptLines struct {
	lines  []string
	drafts *chatDrafts
	// values holds each labeled value that the prompt shows on one line.
	values []shownValue
	// bodies holds each text that the prompt shows in full or as a match,
	// with its label.
	bodies []shownValue
	// unknownText is set once a text may differ from what the command sends.
	unknownText bool
}

type shownValue struct{ label, value string }

func (p *promptLines) add(label string, values ...string) {
	for _, v := range values {
		p.lines = append(p.lines, label+": "+v)
		p.values = append(p.values, shownValue{label, v})
	}
}

// approved reports whether the maintainer approved every value and text
// in chat. A write with one body is checked against each section of the
// approved message whose code block equals the body, and passes when one
// section's prose shows every value. A write without a body is checked
// against all of the message's prose. A write with several bodies, or a
// text that guard can't know, is never approved.
func (p *promptLines) approved() bool {
	if p.drafts == nil || p.unknownText || len(p.bodies) > 1 {
		return false
	}
	p.drafts.load()
	d := p.drafts.approved
	if d == nil {
		return false
	}
	if len(p.bodies) == 0 {
		return p.approvedIn(d.prose)
	}
	body := normalizeDraft(p.bodies[0].value)
	return slices.ContainsFunc(d.sections, func(s draftSection) bool {
		return s.body == body && p.approvedIn(s.prose)
	})
}

// approvedIn reports whether prose shows every value of the prompt.
func (p *promptLines) approvedIn(prose string) bool {
	return !slices.ContainsFunc(p.values, func(v shownValue) bool { return !approves(prose, v.label, v.value) })
}

// approves reports whether prose shows the value on the line labeled
// label. A line that the draft can't show is never approved.
func approves(prose, label, value string) bool {
	switch label {
	case "Action":
		return slices.Contains(chatActions, value)
	case "Repository":
		// The line may name where the repository came from.
		name, _, _ := strings.Cut(value, " (")
		return !strings.HasPrefix(value, "unknown") && approvedToken(prose, name)
	case "Number", "Parent", "Base", "Head":
		return approvedToken(prose, value)
	case "Title":
		return approvedLine(prose, value)
	case "Labels", "Blocked by":
		for _, v := range strings.Split(value, ", ") {
			if !approvedToken(prose, v) {
				return false
			}
		}
		return true
	}
	return false
}

// addText shows text in full, or one line when text is known exactly and
// matches a draft in chat.
func (p *promptLines) addText(label, text string, known bool) {
	p.bodies = append(p.bodies, shownValue{label, text})
	p.unknownText = p.unknownText || !known
	if known && p.drafts.matches(text) {
		p.lines = append(p.lines, label+": matches the draft shown in chat before your last message")
		return
	}
	// The prompt shows a carriage return as a stray character.
	text = strings.ReplaceAll(text, "\r\n", "\n")
	p.lines = append(p.lines, label+":", strings.TrimRight(text, "\r\n"))
}

func (p *promptLines) String() string {
	return strings.Join(p.lines, "\n")
}

// part is the prompt's text with a key of its values and texts, and
// whether the maintainer approved the write. A text's label leaves out its
// source, as in "Body (from body.md)".
func (p *promptLines) part(approved bool) (guardPart, bool) {
	var values, texts []string
	for _, v := range p.values {
		values = append(values, v.label+": "+v.value)
	}
	for _, b := range p.bodies {
		label, _, _ := strings.Cut(b.label, " (")
		texts = append(texts, label+":\n"+normalizeDraft(b.value))
	}
	v := strings.Join(values, "\n")
	return guardPart{text: p.String(), key: v + "\n" + strings.Join(texts, "\n"), values: v, approved: approved}, approved
}

// botSessionsIssueArgs finds bot-sessions issue in c and returns the index
// of the issue word, and the repository that a GH_REPO assignment before it
// names. A subcommand word that the shell expands may be issue too.
func botSessionsIssueArgs(c shellCommand) (sub int, repo string, ok bool) {
	for i, w := range c.words {
		if v, found := strings.CutPrefix(w, "GH_REPO="); found {
			repo = v
		}
		if isProgram(w, "bot-sessions") && i+1 < len(c.words) && (c.words[i+1] == "issue" || c.expands[i+1]) {
			return i + 1, repo, true
		}
	}
	return 0, "", false
}

// issuePrompt describes bot-sessions issue: the repository, then the title,
// labels, body, blockers and parent that it files. It returns "" for -help,
// which files nothing. It also reports whether the maintainer approved
// every value in chat.
func (g *lineGuard) issuePrompt(c shellCommand, sub int, envRepo, dir string) (guardPart, bool) {
	p := &promptLines{drafts: g.drafts}
	p.add("Action", "bot-sessions issue")
	args := c.words[sub+1:]
	// The shell may split an expanded word into several flags.
	expanded := slices.Contains(c.expands[sub:], true)
	if expanded {
		p.add("Warning", "the shell expands some of the arguments, and guard shows them unexpanded, so the command may file something other than this prompt shows")
	}
	req, err := issueflags.Parse(args, io.Discard)
	switch {
	case errors.Is(err, flag.ErrHelp) && !expanded:
		return guardPart{}, false
	case errors.Is(err, flag.ErrHelp):
		p.add("Problem", "the arguments as written ask for help, but the expanded command may file an issue")
		return p.part(false)
	case err != nil && expanded:
		p.add("Problem", fmt.Sprintf("the arguments as written don't parse (%v)", err))
		return p.part(false)
	case err != nil:
		p.add("Problem", fmt.Sprintf("the arguments don't parse (%v), so the command files nothing", err))
		return p.part(false)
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
	text, known := g.fileText(c, req.BodyFile, dir)
	p.addText("Body (from "+req.BodyFile+")", text, known)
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
	return p.part(p.approved())
}

// fileText is the text gh reads from file, or a line that says why the
// prompt can't show it. known is false when the text is that line, or may
// differ from what the shell sends.
func (g *lineGuard) fileText(c shellCommand, file, dir string) (text string, known bool) {
	if file == "-" {
		if c.hasStdin {
			w := g.stdinText(c)
			return c.stdin, w.known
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
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, _ := cmd.Output()
		return strings.TrimSpace(string(out))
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
	if r := gitremote.Repo(dir, remote); r != "" {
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
