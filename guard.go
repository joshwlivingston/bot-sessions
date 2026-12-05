package main

import (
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
	"slices"
	"strings"
	"unicode/utf16"
)

func init() {
	commands = append(commands, command{
		name:    "guard",
		summary: "Claude Code hook that shows a GitHub write in the permission prompt",
		hidden:  true,
		run:     runGuard,
	})
}

type guardInput struct {
	HookEventName string          `json:"hook_event_name"`
	ToolName      string          `json:"tool_name"`
	ToolInput     json.RawMessage `json:"tool_input"`
	Command       string          `json:"command"`
	Cwd           string          `json:"cwd"`
}

// runGuard makes Claude Code ask before a shell command writes to GitHub,
// and shows the exact text the command sends. A skill's shell command can't
// ask, so guard blocks it. Any input guard can't read asks too, because a
// GitHub write must never pass unseen.
func runGuard(args []string, stdout, stderr io.Writer) int {
	var in guardInput
	data, err := io.ReadAll(stdin)
	if err == nil {
		err = json.Unmarshal(data, &in)
	}
	if err != nil {
		return guardDecision(in, fmt.Sprintf("bot-sessions guard couldn't read the hook input (%v), so it asks for every command.", err), stdout, stderr)
	}
	command, ok := in.command()
	if !ok {
		return guardDecision(in, "bot-sessions guard found no command in the tool input, so it asks.\n\nTool input:\n"+string(in.ToolInput), stdout, stderr)
	}
	reason := guardReason(command, in.ToolName == "PowerShell", in.Cwd)
	if reason == "" {
		return 0
	}
	return guardDecision(in, reason, stdout, stderr)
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

func guardDecision(in guardInput, reason string, stdout, stderr io.Writer) int {
	if in.HookEventName == "PreSkillShellCommand" {
		fmt.Fprintln(stderr, "A skill's shell command can't ask for approval, so bot-sessions guard blocked it. Run the command in the Bash or PowerShell tool instead.\n\n"+reason)
		return 2
	}
	json.NewEncoder(stdout).Encode(map[string]any{
		"hookSpecificOutput": map[string]string{
			"hookEventName":            "PreToolUse",
			"permissionDecision":       "ask",
			"permissionDecisionReason": reason,
		},
	})
	return 0
}

// guardReason describes each GitHub write in command, or returns "" when
// command makes none.
func guardReason(command string, powershell bool, cwd string) string {
	return guardLine(command, powershell, cwd, 0)
}

// maxNesting limits how deep guard follows scripts inside scripts, such as
// bash -c "eval '...'".
const maxNesting = 4

func guardLine(command string, powershell bool, cwd string, depth int) string {
	line, err := splitCommands(command, powershell)
	if err != nil {
		if mayWrite(command) {
			return fmt.Sprintf("bot-sessions guard couldn't parse this command (%v), and it may write to GitHub:\n\n%s", err, command)
		}
		return ""
	}
	g := &lineGuard{ps: powershell, line: line, cwd: cwd, dirs: map[int][]string{}, written: map[string]writtenFile{}}
	var parts []string
	for _, c := range line.cmds {
		if g.changeDir(c) {
			continue
		}
		dir := g.dir(c.scope)
		if args, ok := ghArgs(c.words); ok && !isReadOnly(args) {
			parts = append(parts, g.ghPrompt(c, args, dir))
		}
		if gitDir, args, ok := gitPushArgs(c.words, dir, !powershell); ok {
			parts = append(parts, g.pushPrompt(c, gitDir, args))
		}
		script, inner, ok, err := innerScript(c.words, powershell)
		switch {
		case err != nil:
			parts = append(parts, fmt.Sprintf("bot-sessions guard can't read the script that this command runs (%v):\n\n%s", err, c.text))
		case ok && depth >= maxNesting:
			parts = append(parts, "bot-sessions guard stops reading scripts nested this deep:\n\n"+c.text)
		case ok:
			if r := guardLine(script, inner, dir, depth+1); r != "" {
				parts = append(parts, r)
			}
		}
		g.recordWrites(c, dir)
	}
	for _, text := range line.unparsed {
		if mayWrite(text) {
			parts = append(parts, "bot-sessions guard doesn't read the commands that the shell expands in this text, and it may write to GitHub:\n\n"+text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// lineGuard holds what guard learns while it walks one command line.
type lineGuard struct {
	ps   bool
	line shellLine
	cwd  string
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
	st := g.dirs[c.scope]
	switch strings.ToLower(c.words[0]) {
	case "cd", "set-location", "sl", "chdir":
		if len(args) != 1 {
			return false
		}
		d := resolvePath(g.dir(c.scope), args[0], !g.ps)
		if len(st) == 0 {
			st = append(st, d)
		} else {
			st[len(st)-1] = d
		}
	case "pushd", "push-location":
		if len(args) != 1 {
			return false
		}
		st = append(st, resolvePath(g.dir(c.scope), args[0], !g.ps))
	case "popd", "pop-location":
		if len(st) > 0 {
			st = st[:len(st)-1]
		}
	default:
		return false
	}
	g.dirs[c.scope] = st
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
			w = writtenFile{c.stdin, true}
		case c.words[0] == "echo" && !g.ps:
			w = writtenFile{strings.Join(c.words[1:], " ") + "\n", true}
		}
		g.written[resolvePath(dir, r.target, !g.ps)] = w
	}
	name := strings.ToLower(c.words[0])
	args := c.words[1:]
	var paths []string
	w := writtenFile{}
	switch name {
	case "tee":
		paths = positionals(args, "-a", "--append", "-i", "-p")
		if c.hasStdin && !slices.Contains(args, "-a") && !slices.Contains(args, "--append") {
			w = writtenFile{c.stdin, true}
		}
	case "set-content", "out-file", "add-content", "tee-object":
		paths = flagValues(args, "-Path", "-FilePath", "-LiteralPath")
		if len(paths) == 0 {
			paths = positionals(args, "-NoNewline", "-Force", "-Append", "-NoClobber")
		}
		paths = paths[:min(1, len(paths))]
		appendTo := name == "add-content" || slices.ContainsFunc(args, func(a string) bool { return strings.EqualFold(a, "-Append") })
		if v := flagValues(args, "-Value"); len(v) > 0 && !appendTo {
			w = writtenFile{v[0] + "\n", true}
		} else if c.hasStdin && !appendTo {
			w = writtenFile{c.stdin, true}
		}
	}
	for _, p := range paths {
		g.written[resolvePath(dir, p, !g.ps)] = w
	}
}

// innerScript finds a script that c hands to another shell: bash -c,
// eval, pwsh -Command or -EncodedCommand, Invoke-Expression, or cmd /c. It
// returns the script and whether PowerShell parses it.
func innerScript(words []string, powershell bool) (script string, ps, ok bool, err error) {
	for i, w := range words {
		args := words[i+1:]
		lower := strings.ToLower(w)
		switch {
		case isProgram(w, "bash") || isProgram(w, "sh") || isProgram(w, "zsh") || isProgram(w, "dash") || isProgram(w, "ksh"):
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
)

// mayWrite guesses whether text that guard can't parse writes to GitHub.
func mayWrite(text string) bool {
	return ghWord.MatchString(text) && writeWord.MatchString(text) || gitPush.MatchString(text)
}

var gitBashDrive = regexp.MustCompile(`^/([a-zA-Z])(/.*)?$`)

// cygpath converts a Git Bash path such as /tmp/x to a Windows path. It is
// a variable so tests can supply a fixed mapping.
var cygpath = func(path string) (string, error) {
	out, err := exec.Command("cygpath", "-w", path).Output()
	return strings.TrimSpace(string(out)), err
}

// resolvePath joins a relative path to dir. On Windows, a Bash path such as
// /c/Users or /tmp is converted to a Windows path when posix is set.
func resolvePath(dir, path string, posix bool) string {
	if goos == "windows" && posix && strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") {
		if m := gitBashDrive.FindStringSubmatch(path); m != nil {
			path = m[1] + ":" + m[2] + "/"
		} else if win, err := cygpath(path); err == nil && win != "" {
			path = win
		} else {
			// Joining a rooted Bash path to dir would name the wrong file.
			return path
		}
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = home + path[1:]
		}
	}
	if filepath.IsAbs(path) || dir == "" {
		return filepath.Clean(path)
	}
	return filepath.Join(dir, path)
}

func isProgram(word, name string) bool {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(word, `\`, "/")))
	return base == name || base == name+".exe"
}

// ghArgs finds a gh invocation anywhere in words, so wrappers such as env,
// xargs and the PowerShell & operator can't hide it. The -R and --repo flags
// before the subcommand are dropped.
func ghArgs(words []string) ([]string, bool) {
	for i, w := range words {
		if !isProgram(w, "gh") {
			continue
		}
		args := words[i+1:]
		for len(args) > 0 {
			switch {
			case args[0] == "-R" || args[0] == "--repo":
				args = args[min(2, len(args)):]
				continue
			case strings.HasPrefix(args[0], "--repo=") || strings.HasPrefix(args[0], "-R") && len(args[0]) > 2:
				args = args[1:]
				continue
			}
			break
		}
		return args, true
	}
	return nil, false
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

func isReadOnly(args []string) bool {
	if slices.Contains(args, "--help") {
		return true
	}
	if len(args) > 0 && args[0] == "api" {
		method, fields, input := apiFlags(args[1:])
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
			if !strings.Contains(a, "=") && !slices.Contains(boolFlags, a) && (strings.HasPrefix(a, "--") || len(a) == 2) {
				i++
			}
		default:
			out = append(out, a)
		}
	}
	return out
}

// ghPrompt describes one gh write: the command, then the title, labels and
// full text that it sends.
func (g *lineGuard) ghPrompt(c shellCommand, args []string, dir string) string {
	lines := []string{"GitHub write: " + c.text}
	add := func(label string, values ...string) {
		for _, v := range values {
			lines = append(lines, label+": "+v)
		}
	}
	addText := func(label, text string) {
		lines = append(lines, label+":", strings.TrimRight(text, "\n"))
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
		add("Endpoint", positionals(args[1:], "--paginate", "--include", "-i", "--silent", "--verbose", "--slurp")...)
		for _, f := range fields {
			k, v, _ := strings.Cut(f.value, "=")
			if file, ok := strings.CutPrefix(v, "@"); ok && f.typed {
				addText("Field "+k+" (from "+file+")", g.fileText(c, file, dir))
				continue
			}
			add("Field "+k, v)
		}
		if input != "" {
			addText("Input ("+input+")", g.fileText(c, input, dir))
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
			addText("Body", b)
		}
		for _, f := range flagValues(rest, "--body-file", "-F") {
			addText("Body (from "+f+")", g.fileText(c, f, dir))
		}
	}
	return strings.Join(lines, "\n")
}

// fileText is the text gh reads from file, or a line that says why the
// prompt can't show it.
func (g *lineGuard) fileText(c shellCommand, file, dir string) string {
	if file == "-" {
		if c.hasStdin {
			return c.stdin
		}
		return "(read from standard input, which the prompt can't show)"
	}
	path := resolvePath(dir, file, !g.ps)
	if w, ok := g.written[path]; ok {
		if w.known {
			return w.text
		}
		return fmt.Sprintf("(an earlier command in the line writes %s, and the prompt can't show what it writes)", path)
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Sprintf("(%s is missing)", path)
	}
	if err != nil {
		return fmt.Sprintf("(%s can't be read: %v)", path, err)
	}
	return string(data)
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
					dir = resolvePath(dir, args[1], posix)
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

// pushPrompt describes a git push: the remote, the branch and the commits
// that the remote lacks.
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
		remote = gitIn("config", "branch."+branch+".remote")
	}
	if remote == "" {
		remote = "origin"
	}
	refs := pos[min(1, len(pos)):]
	if len(refs) == 0 && branch != "" {
		refs = []string{branch}
	}
	lines := []string{"GitHub write: " + c.text, "Remote: " + remote}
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
