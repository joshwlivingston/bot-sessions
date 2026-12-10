// Package issueflags parses the flags of bot-sessions issue.
package issueflags

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// Request is what bot-sessions issue files. The guard reads the same
// flags to show it in the permission prompt.
type Request struct {
	Repo     string
	Title    string
	BodyFile string
	Labels   []string
	Blockers []Target
	Parent   string
}

// Target names an issue by its number, and by its repository when it lives
// in another one.
type Target struct {
	Repo   string
	Number string
}

func (r Target) String() string {
	return r.Repo + "#" + r.Number
}

var crossRepoRef = regexp.MustCompile(`^([^/\s#]+/[^/\s#]+)#(\d+)$`)

// ParseRef reads an issue written as a number, #number or
// owner/repo#number.
func ParseRef(s string) (Target, error) {
	s = strings.TrimPrefix(s, "#")
	if isDigits(s) {
		return Target{Number: s}, nil
	}
	if m := crossRepoRef.FindStringSubmatch(s); m != nil {
		return Target{Repo: m[1], Number: m[2]}, nil
	}
	return Target{}, fmt.Errorf("%q names no issue; use a number or owner/repo#number", s)
}

type stringList []string

func (l *stringList) String() string { return strings.Join(*l, ", ") }

func (l *stringList) Set(v string) error {
	*l = append(*l, v)
	return nil
}

type targetList []Target

func (l *targetList) String() string { return fmt.Sprint(*l) }

func (l *targetList) Set(v string) error {
	r, err := ParseRef(v)
	if err == nil {
		*l = append(*l, r)
	}
	return err
}

// NewFlagSet returns bot-sessions issue's flags, which fill req.
func NewFlagSet(req *Request) *flag.FlagSet {
	flags := flag.NewFlagSet("bot-sessions issue", flag.ContinueOnError)
	flags.StringVar(&req.Repo, "repo", "", "the repository as owner/repo; gh picks it from the folder when it is left out")
	flags.StringVar(&req.Title, "title", "", "the issue's title")
	flags.StringVar(&req.BodyFile, "body-file", "", "the file that holds the issue's body")
	flags.Var((*stringList)(&req.Labels), "label", "a label to add; repeat it for more")
	flags.Var((*targetList)(&req.Blockers), "blocked-by", "an open issue that blocks this one, as a number or owner/repo#number; repeat it for more")
	flags.StringVar(&req.Parent, "parent", "", "the number of the parent issue")
	return flags
}

// Parse reads bot-sessions issue's arguments. Flag errors go to output. It
// returns flag.ErrHelp for a help flag and prints nothing for it.
func Parse(args []string, output io.Writer) (Request, error) {
	var req Request
	flags := NewFlagSet(&req)
	flags.SetOutput(output)
	flags.Usage = func() {}
	if err := flags.Parse(args); err != nil {
		return req, err
	}
	req.Parent = strings.TrimPrefix(req.Parent, "#")
	switch {
	case flags.NArg() > 0:
		return req, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	case req.Title == "":
		return req, errors.New("-title is required")
	case req.BodyFile == "":
		return req, errors.New("-body-file is required")
	case req.BodyFile == "-":
		return req, errors.New("-body-file can't read standard input; write the body to a file")
	case req.Parent != "" && !isDigits(req.Parent):
		return req, fmt.Errorf("-parent %q is not a number", req.Parent)
	}
	return req, nil
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}
