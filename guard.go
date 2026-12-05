package main

import (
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
	cmds, err := splitCommands(command, powershell)
	if err != nil {
		if mayWrite(command) {
			return fmt.Sprintf("bot-sessions guard couldn't parse this command (%v), and it may write to GitHub:\n\n%s", err, command)
		}
		return ""
	}
	var parts []string
	dir := cwd
	for _, c := range cmds {
		if d, ok := changedDir(c.words, dir); ok {
			dir = d
			continue
		}
		if args, ok := ghArgs(c.words); ok && !isReadOnly(args) {
			parts = append(parts, ghPrompt(c, args, dir))
		}
		if gitDir, args, ok := gitPushArgs(c.words, dir); ok {
			parts = append(parts, pushPrompt(c, gitDir, args))
		}
	}
	return strings.Join(parts, "\n\n")
}

var (
	ghWord    = regexp.MustCompile(`(^|[\s;&|("'/\\])gh(\.exe)?[\s"']`)
	writeWord = regexp.MustCompile(`\b(create|edit|comment|close|api|merge|delete|push|reopen|transfer|review)\b`)
	gitPush   = regexp.MustCompile(`\bgit\b[^\n]*\bpush\b`)
)

// mayWrite guesses whether a command line that splitCommands can't parse
// writes to GitHub.
func mayWrite(command string) bool {
	return ghWord.MatchString(command) && writeWord.MatchString(command) || gitPush.MatchString(command)
}

// changedDir follows cd, Set-Location and pushd, so a relative --body-file
// resolves where the command runs.
func changedDir(words []string, dir string) (string, bool) {
	if len(words) != 2 {
		return "", false
	}
	switch strings.ToLower(words[0]) {
	case "cd", "set-location", "sl", "pushd", "chdir":
		return resolvePath(dir, words[1]), true
	}
	return "", false
}

var gitBashDrive = regexp.MustCompile(`^/([a-zA-Z])(/.*)?$`)

// resolvePath joins a relative path to dir. On Windows it reads a Git Bash
// path such as /c/Users as C:/Users.
func resolvePath(dir, path string) string {
	if goos == "windows" {
		if m := gitBashDrive.FindStringSubmatch(path); m != nil {
			path = m[1] + ":" + m[2] + "/"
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

// apiFlags reads gh api's method, its -f, -F, --field and --raw-field
// values, and its --input file.
func apiFlags(args []string) (method string, fields []string, input string) {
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
			fields = append(fields, next())
		case strings.HasPrefix(a, "--field=") || strings.HasPrefix(a, "--raw-field="):
			_, v, _ := strings.Cut(a, "=")
			fields = append(fields, v)
		case (strings.HasPrefix(a, "-f") || strings.HasPrefix(a, "-F")) && len(a) > 2:
			fields = append(fields, a[2:])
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
func ghPrompt(c shellCommand, args []string, dir string) string {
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
			k, v, _ := strings.Cut(f, "=")
			if file, ok := strings.CutPrefix(v, "@"); ok {
				addText("Field "+k+" (from "+file+")", fileText(c, file, dir))
				continue
			}
			add("Field "+k, v)
		}
		if input != "" {
			addText("Input ("+input+")", fileText(c, input, dir))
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
			addText("Body (from "+f+")", fileText(c, f, dir))
		}
	}
	return strings.Join(lines, "\n")
}

// fileText is the text gh reads from file, or a line that says why the
// prompt can't show it.
func fileText(c shellCommand, file, dir string) string {
	if file == "-" {
		if c.hasStdin {
			return c.stdin
		}
		return "(read from standard input, which the prompt can't show)"
	}
	path := resolvePath(dir, file)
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
func gitPushArgs(words []string, dir string) (string, []string, bool) {
	for i, w := range words {
		if !isProgram(w, "git") {
			continue
		}
		args := words[i+1:]
		for len(args) > 0 && strings.HasPrefix(args[0], "-") {
			if (args[0] == "-C" || args[0] == "-c") && len(args) > 1 {
				if args[0] == "-C" {
					dir = resolvePath(dir, args[1])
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
func pushPrompt(c shellCommand, dir string, args []string) string {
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
