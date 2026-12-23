package gh

import (
	"regexp"
	"slices"
	"strings"
)

// Write names what a gh command line writes to GitHub, and what it sends.
type Write struct {
	// IsWrite is false only for a command on the read list.
	IsWrite bool
	// Command is the gh command, such as issue create, or api.
	Command string
	// Repo is the repository that an issue URL, a pull request URL or an
	// api path names, as gh acts on it, else the one that --repo or -R
	// names, else GH_REPO. It is HOST/OWNER/NAME for a URL, and OWNER/NAME
	// otherwise. An empty Repo means the upstream remote's repository.
	Repo string
	// Numbers lists each issue and pull request that the command touches.
	Numbers []string
	// Created is set for issue create and pr create, whose number comes
	// from the URL that gh prints.
	Created bool
	// CurrentPR is set for a pr command without an argument, which acts on
	// the current branch's pull request.
	CurrentPR bool
	// PRBranch is the branch that a pr command names in place of a number.
	// The command acts on that branch's pull request.
	PRBranch string
	// Titles and Bodies list the inline text that the command sends.
	Titles, Bodies []string
	// Files lists each file that gh reads for the command.
	Files []FileArg
}

// FileArg is a file that a gh argument names. Args[Index] is Prefix
// followed by Path. Path is - for standard input.
type FileArg struct {
	Flag, Path, Prefix string
	Index              int
}

// readCommands lists the gh commands that only read. A command missing from
// the list counts as a write.
var readCommands = map[string][]string{
	"issue":    {"list", "view", "status"},
	"pr":       {"list", "view", "status", "checks", "diff", "checkout"},
	"run":      {"list", "view", "watch", "download"},
	"repo":     {"view", "list"},
	"release":  {"list", "view", "download"},
	"label":    {"list"},
	"workflow": {"list", "view"},
	// git runs gh auth git-credential as its credential helper.
	"auth": {"status", "token", "git-credential"},
}

// readAny lists the gh commands whose every subcommand reads.
var readAny = []string{"search", "status", "help", "version"}

// valueFlags lists the flags of gh's issue, pr and api commands that take a
// value, so their values aren't read as numbers.
var valueFlags = []string{
	"--repo", "-R", "--title", "-t", "--subject", "--body", "-b", "--body-file", "-F",
	"--comment", "-c", "--label", "-l", "--add-label", "--remove-label",
	"--assignee", "-a", "--add-assignee", "--remove-assignee", "--milestone", "-m",
	"--project", "-p", "--add-project", "--remove-project", "--reason", "-r",
	"--base", "-B", "--head", "-H", "--template", "-T", "--reviewer",
	"--add-reviewer", "--remove-reviewer", "--match-head-commit", "-A", "--author-email",
	"--duplicate-of", "--method", "-X", "--field", "--raw-field", "-f", "--header",
	"--input", "--jq", "-q", "--hostname", "--cache", "--preview",
	"--recover", "--name", "-n", "--branch-repo", "--color", "--description", "-d",
}

// switches lists the flags that are switches in one command and take a
// value in others.
var switches = map[string][]string{
	"issue develop": {"-c", "-l"},
	"pr create":     {"-d", "-f"},
	"pr merge":      {"-d", "-m", "-r", "-s"},
	"pr close":      {"-d"},
	"pr review":     {"-a", "-r", "-c", "--comment"},
}

// numbered lists the issue and pr subcommands that take numbers.
var numbered = map[string][]string{
	"issue": {"edit", "comment", "close", "reopen", "delete", "transfer", "lock", "unlock", "pin", "unpin", "develop"},
	"pr":    {"edit", "comment", "close", "reopen", "merge", "ready", "review", "lock", "unlock", "update-branch"},
}

var (
	itemURL  = regexp.MustCompile(`^https?://([^/]+)/([^/]+/[^/]+)/(?:issues|pull)/(\d+)`)
	itemPath = regexp.MustCompile(`^/?repos/([^/]+/[^/]+)/(?:issues|pulls)/(\d+)(?:/|$)`)
	number   = regexp.MustCompile(`^#?(\d+)$`)
	mutation = regexp.MustCompile(`\bmutation\b`)
)

// ParseWrite names what gh args writes. envRepo is GH_REPO's value.
func ParseWrite(args []string, envRepo string) Write {
	var w Write
	var positional []string
	var flags []flag
	isRead := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if a == "--help" || a == "-h" || a == "--version" {
			isRead = true
			continue
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			positional = append(positional, a)
			continue
		}
		name, value, inline := strings.Cut(a, "=")
		if !inline && !strings.HasPrefix(a, "--") && len(a) > 2 {
			// pflag reads -tTitle as -t Title.
			name, value, inline = a[:2], a[2:], true
		}
		f := flag{name: name, index: i}
		if inline {
			f.value, f.prefix = value, name+"="
			if !strings.HasPrefix(a, name+"=") {
				f.prefix = name
			}
		} else if takesValue(name, positional) && i+1 < len(args) {
			i++
			f.value, f.index = args[i], i
		}
		flags = append(flags, f)
	}
	w.Repo = envRepo
	for _, f := range flags {
		if f.name == "--repo" || f.name == "-R" {
			w.Repo = f.value
		}
	}
	top, sub := "", ""
	if len(positional) > 0 {
		top = positional[0]
	}
	if len(positional) > 1 {
		sub = positional[1]
	}
	w.Command = strings.TrimSpace(top + " " + sub)
	if top == "api" {
		w.Command = top
	}
	switch {
	case isRead, top == "", slices.Contains(readAny, top), slices.Contains(readCommands[top], sub):
		return w
	case top == "api":
		return parseAPI(w, flags, positional[1:])
	}
	w.IsWrite = true
	if top != "issue" && top != "pr" {
		return w
	}
	textFlags := flags
	if sub == "develop" {
		// develop sends no text, and its -b names the base branch.
		textFlags = nil
	}
	for _, f := range textFlags {
		switch f.name {
		case "--title", "-t", "--subject":
			w.Titles = append(w.Titles, f.value)
		case "--body", "-b":
			w.Bodies = append(w.Bodies, f.value)
		case "--comment", "-c":
			if !slices.Contains(switches[top+" "+sub], f.name) {
				w.Bodies = append(w.Bodies, f.value)
			}
		case "--body-file", "-F":
			w.Files = append(w.Files, FileArg{Flag: f.name, Path: f.value, Prefix: f.prefix, Index: f.index})
		}
	}
	if sub == "create" {
		w.Created = true
		return w
	}
	if !slices.Contains(numbered[top], sub) {
		return w
	}
	for _, p := range positional[2:] {
		if m := itemURL.FindStringSubmatch(p); m != nil {
			w.Repo = m[1] + "/" + m[2]
			w.Numbers = append(w.Numbers, m[3])
		} else if m := number.FindStringSubmatch(p); m != nil {
			w.Numbers = append(w.Numbers, m[1])
		} else if top == "pr" {
			w.PRBranch = p
		}
		if sub == "transfer" || top == "pr" {
			// A pr command takes one argument. transfer's second argument
			// names the destination repository.
			break
		}
	}
	w.CurrentPR = top == "pr" && len(positional) == 2
	return w
}

// takesValue reports whether the flag name takes the next argument as its
// value, in the command that positional starts.
func takesValue(name string, positional []string) bool {
	if len(positional) > 1 && slices.Contains(switches[positional[0]+" "+positional[1]], name) {
		return false
	}
	return slices.Contains(valueFlags, name)
}

// flag is one flag in a gh command line. args[index] holds its value, after
// prefix.
type flag struct {
	name, value, prefix string
	index               int
}

// parseAPI names what gh api writes. A request is a read when it names GET,
// or when it names no method and sends no field or input. A graphql request
// is a write when its query holds a mutation, or when gh reads the query
// from a file or from --input.
func parseAPI(w Write, flags []flag, positional []string) Write {
	endpoint := ""
	if len(positional) > 0 {
		endpoint = positional[0]
	}
	method, sends := "", false
	// A query from a file or from --input can hold a mutation.
	query, queryFile, input := "", false, false
	for _, f := range flags {
		switch f.name {
		case "--method", "-X":
			method = strings.ToUpper(f.value)
		case "--field", "-F", "--raw-field", "-f":
			sends = true
			key, value, _ := strings.Cut(f.value, "=")
			typed := f.name == "--field" || f.name == "-F"
			if key == "query" {
				query, queryFile = value, typed && strings.HasPrefix(value, "@")
			}
			if typed && strings.HasPrefix(value, "@") {
				w.Files = append(w.Files, FileArg{Flag: f.name, Path: value[1:], Prefix: f.prefix + key + "=@", Index: f.index})
			} else {
				w.Bodies = append(w.Bodies, f.value)
			}
		case "--input":
			sends, input = true, true
			w.Files = append(w.Files, FileArg{Flag: f.name, Path: f.value, Prefix: f.prefix, Index: f.index})
		}
	}
	if endpoint == "graphql" {
		w.IsWrite = input || queryFile || mutation.MatchString(query)
	} else {
		w.IsWrite = method != "" && method != "GET" || method == "" && sends
	}
	if !w.IsWrite {
		return Write{Command: w.Command, Repo: w.Repo}
	}
	if m := itemPath.FindStringSubmatch(endpoint); m != nil {
		// gh fills {owner}/{repo} from GH_REPO or the current repository.
		if !strings.Contains(m[1], "{") {
			w.Repo = m[1]
		}
		w.Numbers = []string{m[2]}
	}
	return w
}
