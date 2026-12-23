package approval

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/issueprompt"
	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
	"github.com/joshwlivingston/bot-sessions/internal/prdraft"
	"github.com/joshwlivingston/bot-sessions/internal/roborev"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/pflag"
)

// Describe describes the bot-sessions command args for the maintainer's
// prompt: the action, the repository, each target, and each title and body
// that the command sends. args start at the command's name, after any -C
// options, and the command runs in dir. mode is the session's mode.
// Describe records the bytes of each file that the prompt shows in
// Targets.Files, so the command refuses a file that changed after the
// prompt. It returns an error for a command that runs without approval,
// for help, for bot-sessions issue outside a draft session, and for
// targets that resolve can't find.
func Describe(dir string, args []string, mode string, commands Commands, resolve Resolver) (Action, error) {
	name := CommandName(args)
	if len(args) == 0 || !commands[name].Protected(name, args, mode, name == "review-gate" && hasFlag(args[1:], "--skip")) {
		return Action{}, fmt.Errorf("bot-sessions %s runs without approval; run it in the shell", strings.Join(args, " "))
	}
	if name == "issue" || name == "gh" && gh.ParseWrite(args[1:], os.Getenv("GH_REPO")).Command == "issue create" {
		if denial := session.DenyIssueCreate(mode); denial != "" {
			return Action{}, errors.New(denial)
		}
	}
	if name == "" && commandAfterFlags(args) {
		return Action{}, fmt.Errorf("bot-sessions %s names a command after flags, which bot-sessions refuses; name the command first", strings.Join(args, " "))
	}
	a, err := describe(dir, args, mode, commands, resolve)
	if err == nil && a.Prompt == "" {
		err = fmt.Errorf("bot-sessions %s prints help and acts on nothing; run it in the shell", strings.Join(args, " "))
	}
	return a, err
}

// CommandName is the top-level command that args run: the first word, or
// "" for the root command, which a flag or an issue before any command word
// names.
func CommandName(args []string) string {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") || issuerange.IsArg(args[0]) {
		return ""
	}
	return args[0]
}

// hasFlag reports whether args hold the flag name, alone or with =value.
func hasFlag(args []string, name string) bool {
	return slices.ContainsFunc(args, func(a string) bool { return a == name || strings.HasPrefix(a, name+"=") })
}

// describe describes a protected command. Its Prompt is "" for help.
func describe(dir string, args []string, mode string, commands Commands, resolve Resolver) (Action, error) {
	dir = filepath.Clean(dir)
	name := CommandName(args)
	if name == ShowCommand {
		return showAction(dir, args, mode, commands, resolve)
	}
	rest := args
	if name != "" {
		rest = args[1:]
	}
	var targets Targets
	if resolve != nil {
		t, err := resolve(dir, args)
		switch {
		case name == "issue" || name == "draft" || name == "review-gate" || name == "gh":
			// These commands select no issues, so only whether they run
			// without a prompt counts.
			targets = Targets{Auto: err == nil && t.Auto, AutoProblem: t.AutoProblem}
		case err != nil:
			label := name
			if label == "" {
				label = "bot-sessions N"
			}
			return Action{}, fmt.Errorf("bot-sessions approval couldn't resolve the targets for %s. %v", label, err)
		default:
			targets = t
		}
	}
	var text string
	var drafts []chatcheck.Draft
	switch name {
	case "":
		text = nextPrompt(dir, args, mode, commands)
	case "issue":
		text, drafts = issuePrompt(dir, rest, &targets)
	case "gh":
		text, drafts = ghPrompt(dir, rest, &targets)
	case "review-gate":
		text = reviewGatePrompt(dir, rest)
	case "draft":
		text = draftPrompt(dir, rest, &targets)
	case "restart":
		text = restartPrompt(dir, rest, mode, commands)
	case "replan":
		text = replanPrompt(dir, rest, mode, commands)
	case "submit":
		text, drafts = submitPrompt(dir, rest, &targets)
	default:
		text = sessionCommandPrompt(dir, name, rest, mode, commands)
	}
	if text == "" {
		return Action{}, nil
	}
	drafts = append(drafts, targets.Drafts...)
	if targets.Details != "" {
		text += "\n" + targets.Details
	}
	if targets.AutoProblem != "" {
		text += "\nProblem: " + targets.AutoProblem
	}
	return Action{Dir: dir, Args: args, Prompt: text, Targets: targets, Drafts: drafts}, nil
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

// joinPath resolves file against dir, as bot-sessions resolves a relative
// path against the folder it runs in.
func joinPath(dir, file string) string {
	if filepath.IsAbs(file) {
		return filepath.Clean(file)
	}
	return filepath.Join(dir, file)
}

// fileBody is the text of file, resolved against dir, or a line that says
// why the prompt can't show it. known reports whether the text was read.
func fileBody(dir, file string) (text, path string, known bool) {
	if file == "-" {
		return "(read from standard input, which the prompt can't show)", "", false
	}
	path = joinPath(dir, file)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Sprintf("(%s is missing)", path), path, false
	}
	if err != nil {
		return fmt.Sprintf("(%s can't be read: %v)", path, err), path, false
	}
	return string(data), path, true
}

// issuePrompt describes bot-sessions issue with issueprompt.Describe, and
// records the body file's bytes in targets.
func issuePrompt(dir string, args []string, targets *Targets) (string, []chatcheck.Draft) {
	prompt, draft := issueprompt.Describe(issueprompt.Call{
		Args: args,
		Dir:  dir,
		Body: func(file string) (string, bool) {
			text, path, known := fileBody(dir, file)
			if known {
				targets.Files = map[string]string{path: text}
			}
			return text, known
		},
	})
	if draft == nil {
		return prompt, nil
	}
	return prompt, []chatcheck.Draft{*draft}
}

// ghPrompt describes bot-sessions gh: the gh command line, each issue and
// pull request that it touches, and each title, body and file that it
// sends. It records the file's bytes in targets. gh reads only one standard
// input, so a write that reads more than one file gets an unknown body.
func ghPrompt(dir string, args []string, targets *Targets) (string, []chatcheck.Draft) {
	w := gh.ParseWrite(args, os.Getenv("GH_REPO"))
	repo := w.Repo
	if repo == "" {
		repo = upstreamRepo(dir)
	}
	p := &promptLines{}
	p.add("Action", "bot-sessions gh")
	p.add("Repository", repo)
	p.add("Command", "gh "+quoteArgs(args))
	var touched []string
	for _, n := range w.Numbers {
		touched = append(touched, "#"+n)
	}
	switch {
	case w.Created && w.Command == "issue create":
		touched = append(touched, "a new issue")
	case w.Created:
		touched = append(touched, "a new pull request")
	case w.CurrentPR:
		touched = append(touched, "the current branch's pull request")
	case w.PRBranch != "":
		touched = append(touched, "the pull request of the branch "+w.PRBranch)
	}
	var details []string
	if len(touched) > 0 {
		details = append(details, "Touches: "+strings.Join(touched, ", "))
		p.add("Touches", strings.Join(touched, ", "))
	}
	draft := chatcheck.Draft{Action: "bot-sessions gh", Repo: repo, Details: details}
	for _, t := range w.Titles {
		p.add("Title", t)
		draft.Titles = append(draft.Titles, chatcheck.Text{Text: t, Known: true})
	}
	for _, b := range w.Bodies {
		p.addText("Body", b)
		draft.Bodies = append(draft.Bodies, chatcheck.Text{Text: b, Known: true})
	}
	several := len(w.Files) > 1
	for _, f := range w.Files {
		text, path, known := fileBody(dir, f.Path)
		body := chatcheck.Text{Text: text, Known: known && !several}
		if several {
			body.Source = "comes from one of several files, and gh reads only one standard input"
		}
		p.addText("Body (from "+f.Path+")", text)
		draft.Bodies = append(draft.Bodies, body)
		if known && !several {
			targets.Files = map[string]string{path: text}
		}
	}
	if several {
		p.add("Problem", "the command reads more than one file, and gh reads only one standard input, so the run tool refuses it")
	}
	if len(draft.Titles)+len(draft.Bodies) == 0 {
		return p.String(), nil
	}
	return p.String(), []chatcheck.Draft{draft}
}

// quoteArgs joins args with spaces, and quotes each argument that holds a
// space, a quote or nothing, so the line reads as the command's arguments.
func quoteArgs(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = a
		if a == "" || strings.ContainsAny(a, " \t\n\"'") {
			quoted[i] = strconv.Quote(a)
		}
	}
	return strings.Join(quoted, " ")
}

// findJob is a variable so tests can supply a fixed job.
var findJob = (roborev.Roborev{}).FindJob

// reviewGatePrompt describes bot-sessions review-gate --skip: the failed job
// that the gate stops blocking on. It returns "" for a command without
// --skip, and for help, because those leave the gate as it is.
func reviewGatePrompt(dir string, args []string) string {
	// Cobra parses the command's flags with pflag too.
	flags := pflag.NewFlagSet("review-gate", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Bool("branch", false, "")
	skip := flags.Int("skip", 0, "")
	help := flags.BoolP("help", "h", false, "")
	err := flags.Parse(args)
	if err == nil && (*help || !flags.Changed("skip")) {
		return ""
	}
	p := &promptLines{}
	p.add("Action", "bot-sessions review-gate --skip")
	p.add("Repository", upstreamRepo(dir))
	if err != nil {
		p.add("Problem", fmt.Sprintf("the arguments don't parse (%v), so the command skips nothing", err))
		return p.String()
	}
	p.add("Job", fmt.Sprint(*skip))
	job, err := findJob(dir, *skip)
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

// nextPrompt describes bot-sessions N, which runs each issue's next
// workflow step: the repository and each argument, with issue numbers as
// #N. It returns "" for --help, --version and a dry run, which print text
// and act on nothing.
func nextPrompt(dir string, args []string, mode string, commands Commands) string {
	flags := nextFlags()
	parsed := flags.Parse(args) == nil
	help, _ := flags.GetBool("help")
	version, _ := flags.GetBool("version")
	if parsed && (help || version) || previewsNext(args) {
		return ""
	}
	p := &promptLines{}
	p.add("Action", "bot-sessions N (the next workflow step)")
	p.add("Repository", upstreamRepo(dir))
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

// commandAfterFlags reports whether args, the root command's arguments,
// hold a word other than an issue after the flags. bot-sessions refuses
// such a command before anything runs.
func commandAfterFlags(args []string) bool {
	flags := nextFlags()
	if flags.Parse(args) != nil {
		return false
	}
	return slices.ContainsFunc(flags.Args(), func(a string) bool { return !issuerange.IsArg(a) })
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

// draftPrompt describes bot-sessions draft in a setup session, or with
// --auto: the repository, the auto list, and the message, or the file and
// its text. A setup session
// proposes a draft session for each change, and the maintainer picks which
// ones open. It returns "" for --help, which opens nothing.
func draftPrompt(dir string, args []string, targets *Targets) string {
	// Cobra parses the command's flags with pflag too.
	flags := pflag.NewFlagSet("draft", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	file := flags.String("file", "", "")
	agentName := flags.String("agent", "", "")
	agentArgs := flags.String("agent-args", "", "")
	auto := flags.String("auto", "", "")
	help := flags.BoolP("help", "h", false, "")
	err := flags.Parse(args)
	if err == nil && *help {
		return ""
	}
	messages := flags.Args()
	p := &promptLines{}
	p.add("Action", "bot-sessions draft")
	p.add("Repository", upstreamRepo(dir))
	if *agentName != "" {
		p.add("Agent", *agentName)
	}
	if *agentArgs != "" {
		p.add("Agent flags", *agentArgs)
	}
	if flags.Changed("auto") {
		var names []string
		for _, name := range strings.Split(*auto, ",") {
			if name = strings.TrimSpace(name); name != "" {
				names = append(names, name)
			}
		}
		list := strings.Join(names, ", ")
		if list == "" {
			list = "empty"
		}
		p.add("Auto list", list+"; written to plans/N.auto for each issue that the session files")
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
		text, path, known := fileBody(dir, *file)
		targets.Files = map[string]string{}
		if known {
			targets.Files[path] = text
		}
		p.addText("Message", text)
	default:
		p.addText("Message", messages[0])
	}
	return p.String()
}

// sessionCommandPrompt describes bot-sessions sub, a command that asks,
// other than those with their own prompt: the repository and each
// argument, with issue numbers as #N. It returns "" for --help, which acts
// on nothing.
func sessionCommandPrompt(dir, sub string, args []string, mode string, commands Commands) string {
	// Cobra parses the help flag with pflag too.
	flags := pflag.NewFlagSet(sub, pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	help := flags.BoolP("help", "h", false, "")
	if flags.Parse(args) == nil && *help {
		return ""
	}
	p := &promptLines{}
	p.add("Action", "bot-sessions "+sub)
	p.add("Repository", upstreamRepo(dir))
	addArguments(p, args)
	addHandOff(p, sub, mode, commands)
	return p.String()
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

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// issueRef shows an issue number as #N, and a range FIRST:LAST by its ends.
// The prompt can't tell which numbers inside a range name issues without
// asking GitHub. A malformed range shows as written, because the command
// rejects it.
func issueRef(arg string) string {
	if isDigits(arg) {
		return "#" + arg
	}
	if r, isRange, err := issuerange.Parse(arg); isRange && err == nil {
		return fmt.Sprintf("issues #%d to #%d", r.First, r.Last)
	}
	return arg
}

// submitPrompt describes bot-sessions submit: the repository, and for each
// issue the branch, the remote it is pushed to, and the pull request title
// and body from the issue's draft. It records each draft's bytes in
// targets. drafts holds each title and body for the chat check. A draft
// that can't be read is unknown, so the chat check denies the call. It
// returns "" for --help, which submits nothing.
func submitPrompt(dir string, args []string, targets *Targets) (string, []chatcheck.Draft) {
	// Cobra parses the command's flags with pflag too.
	flags := pflag.NewFlagSet("submit", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	all := flags.BoolP("all", "a", false, "")
	flags.Bool("issues-only", false, "")
	flags.Bool("prs-only", false, "")
	help := flags.BoolP("help", "h", false, "")
	err := flags.Parse(args)
	if err == nil && *help {
		return "", nil
	}
	p := &promptLines{}
	p.add("Action", "bot-sessions submit")
	repo := upstreamRepo(dir)
	p.add("Repository", repo)
	addArguments(p, args)
	unknown := func(source string) (string, []chatcheck.Draft) {
		return p.String(), []chatcheck.Draft{{Action: "bot-sessions submit", Repo: repo, Titles: []chatcheck.Text{{Source: source}}}}
	}
	if err != nil {
		p.add("Problem", fmt.Sprintf("the arguments don't parse (%v)", err))
		return p.String(), nil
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
	base := (git.Git{}).DefaultBranch(root)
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
		data, err := os.ReadFile(path)
		if err != nil {
			p.add("Draft", "("+path+" can't be read)")
			// A number without a draft can name a pull request, whose issues'
			// drafts the prompt can't find.
			drafts = append(drafts, chatcheck.Draft{Action: "bot-sessions submit", Repo: repo, Titles: []chatcheck.Text{{Source: "comes from " + path + ", which bot-sessions can't read"}}})
			continue
		}
		if targets.Files == nil {
			targets.Files = map[string]string{}
		}
		targets.Files[path] = string(data)
		title, body, err := prdraft.Parse(data)
		if err != nil {
			p.add("Draft", fmt.Sprintf("(%s: %v; submit stops for #%d before it pushes)", path, err, n))
			drafts = append(drafts, chatcheck.Draft{Action: "bot-sessions submit", Repo: repo, Titles: []chatcheck.Text{{Source: fmt.Sprintf("comes from %s, which bot-sessions can't parse (%v)", path, err)}}})
			continue
		}
		p.add("Title", title)
		p.addText("Body", body)
		details := []string{fmt.Sprintf("Issue: #%d", n), "Base: " + base}
		drafts = append(drafts, chatcheck.Draft{Action: "bot-sessions submit", Repo: repo, Details: details, Titles: []chatcheck.Text{{Text: title, Known: true}}, Bodies: []chatcheck.Text{{Text: body, Known: true}}})
	}
	return p.String(), drafts
}

// restartPrompt describes bot-sessions restart: the folder, each number,
// the new mode and the reason. A restart ends a
// session, so it asks even though it writes nothing to GitHub. It returns ""
// for help, which restarts nothing.
func restartPrompt(dir string, args []string, currentMode string, commands Commands) string {
	// Cobra parses the command's flags with pflag too.
	flags := pflag.NewFlagSet("restart", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	mode := flags.StringP("mode", "m", "", "")
	flags.BoolP("all", "a", false, "")
	flags.Bool("issues-only", false, "")
	flags.Bool("prs-only", false, "")
	flags.String("agent", "", "")
	flags.String("agent-args", "", "")
	reason := flags.String("reason", "", "")
	help := flags.BoolP("help", "h", false, "")
	err := flags.Parse(args)
	if err == nil && *help {
		return ""
	}
	p := &promptLines{}
	p.add("Action", "bot-sessions restart")
	p.add("Repository", upstreamRepo(dir))
	p.add("Folder", dir)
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
	if *reason != "" {
		p.addText("Reason", *reason)
	}
	return p.String()
}

// replanPrompt describes bot-sessions replan, which discards work, so the
// prompt names what it deletes. It returns "" for --help.
func replanPrompt(dir string, args []string, currentMode string, commands Commands) string {
	// Cobra parses the command's flags with pflag too.
	flags := pflag.NewFlagSet("replan", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Bool("issues-only", false, "")
	flags.Bool("prs-only", false, "")
	flags.String("agent", "", "")
	flags.String("agent-args", "", "")
	reason := flags.String("reason", "", "")
	help := flags.BoolP("help", "h", false, "")
	err := flags.Parse(args)
	if err == nil && *help {
		return ""
	}
	p := &promptLines{}
	p.add("Action", "bot-sessions replan")
	p.add("Repository", upstreamRepo(dir))
	p.add("Folder", dir)
	if err != nil {
		p.add("Problem", fmt.Sprintf("the arguments don't parse (%v)", err))
		return p.String()
	}
	addHandOff(p, "replan", currentMode, commands)
	var numbers []string
	for _, a := range flags.Args() {
		numbers = append(numbers, issueRef(a))
	}
	p.add("Numbers", strings.Join(numbers, ", "))
	if *reason != "" {
		p.addText("Reason", *reason)
	}
	p.add("Deletes", "each issue's plans/N.md and plans/N.json, and each of its worktrees with their uncommitted files; each worktree is recreated from the default branch")
	return p.String()
}

// Matches reports whether the command args, run in dir, still matches a,
// the approved action: Describe gives the same prompt, targets and drafts.
// A file that changed after the prompt, or a pull request that now closes
// other issues, refuses.
func Matches(a Action, commands Commands, dir string, args []string, mode string, resolve Resolver) bool {
	if !slices.Equal(args, a.Args) {
		return false
	}
	got, err := Describe(dir, args, mode, commands, resolve)
	return err == nil && got.Prompt == a.Prompt && reflect.DeepEqual(got.Targets, a.Targets) && reflect.DeepEqual(got.Drafts, a.Drafts)
}
