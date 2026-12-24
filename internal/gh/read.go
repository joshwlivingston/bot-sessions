package gh

import "strings"

// Read is a gh read that the local copy answers.
type Read struct {
	// Command is the gh command, such as issue view.
	Command string
	// Repo is the repository as Write.Repo names it.
	Repo string
	// Arg is the number or branch that the command names, or "" when it
	// names none. A URL names its number, and its repository in Repo.
	Arg string
	// Flags maps each flag's long name, such as --state, to its values. A
	// switch has one empty value.
	Flags map[string][]string
}

// readFlag is a flag that a read accepts. value is set for a flag that
// takes a value.
type readFlag struct {
	names []string
	value bool
}

var (
	repoFlag  = readFlag{[]string{"--repo", "-R"}, true}
	stateFlag = readFlag{[]string{"--state", "-s"}, true}
	limitFlag = readFlag{[]string{"--limit", "-L"}, true}
	logFailed = readFlag{[]string{"--log-failed"}, false}
)

// readForms lists each read that the local copy answers, with the flags
// that it accepts and whether it takes one argument.
var readForms = map[string]struct {
	flags []readFlag
	arg   bool
}{
	"issue view": {[]readFlag{repoFlag}, true},
	"pr view":    {[]readFlag{repoFlag}, true},
	"pr checks":  {[]readFlag{repoFlag}, true},
	"run view":   {[]readFlag{repoFlag, logFailed}, true},
	"issue list": {[]readFlag{repoFlag, stateFlag, limitFlag}, false},
	"pr list":    {[]readFlag{repoFlag, stateFlag, limitFlag}, false},
}

// ParseRead names the read in args, a gh command line without gh, that the
// local copy answers. envRepo is GH_REPO's value. It reports false for any
// other command line, such as a write, a read with --json, --jq, --web or
// --comments, and a read with a flag outside its list.
func ParseRead(args []string, envRepo string) (Read, bool) {
	if len(args) < 2 {
		return Read{}, false
	}
	r := Read{Command: args[0] + " " + args[1]}
	form, ok := readForms[r.Command]
	if !ok {
		return Read{}, false
	}
	var positional []string
	for i := 2; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			positional = append(positional, a)
			continue
		}
		name, value, inline := strings.Cut(a, "=")
		var flag *readFlag
		for j := range form.flags {
			for _, n := range form.flags[j].names {
				if n == name {
					flag = &form.flags[j]
				}
			}
		}
		if flag == nil || inline && !flag.value {
			return Read{}, false
		}
		if flag.value && !inline {
			if i+1 == len(args) {
				return Read{}, false
			}
			i++
			value = args[i]
		}
		if r.Flags == nil {
			r.Flags = map[string][]string{}
		}
		r.Flags[flag.names[0]] = append(r.Flags[flag.names[0]], value)
	}
	if repos := r.Flags["--repo"]; len(repos) > 0 {
		r.Repo = repos[len(repos)-1]
	}
	if len(positional) > 1 || form.arg != (len(positional) == 1) {
		return Read{}, false
	}
	if r.Repo == "" {
		r.Repo = envRepo
	}
	if len(positional) == 1 {
		r.Arg = strings.TrimPrefix(positional[0], "#")
		if m := itemURL.FindStringSubmatch(r.Arg); m != nil {
			r.Repo, r.Arg = m[1]+"/"+m[2], m[3]
		}
		if !strings.HasPrefix(r.Command, "pr ") && !IsNumber(r.Arg) {
			return Read{}, false
		}
	}
	return r, true
}

// IsNumber reports whether s is a number of decimal digits.
func IsNumber(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}
