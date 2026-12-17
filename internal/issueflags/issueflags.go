// Package issueflags parses the flags of bot-sessions issue create.
package issueflags

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/singledash"
	"github.com/spf13/pflag"
)

// Request is what bot-sessions issue create files. The approval hook parses these
// flags with Parse to show the request in the permission prompt.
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

type targetList []Target

func (l *targetList) String() string {
	names := make([]string, len(*l))
	for i, t := range *l {
		names[i] = t.String()
	}
	return strings.Join(names, ", ")
}

func (l *targetList) Set(v string) error {
	r, err := ParseRef(v)
	if err == nil {
		*l = append(*l, r)
	}
	return err
}

func (l *targetList) Type() string { return "issue" }

// NewFlagSet returns bot-sessions issue create's flags, which fill req.
func NewFlagSet(req *Request) *pflag.FlagSet {
	flags := pflag.NewFlagSet("bot-sessions issue create", pflag.ContinueOnError)
	flags.StringVarP(&req.Repo, "repo", "R", "", "the repository as owner/repo; gh picks it from the folder when it is left out")
	flags.StringVarP(&req.Title, "title", "t", "", "the issue's title")
	flags.StringVarP(&req.BodyFile, "body-file", "F", "", "the file that holds the issue's body")
	// A string array keeps a comma inside a label, where a slice splits it.
	flags.StringArrayVarP(&req.Labels, "label", "l", nil, "a label to add; repeat it for more; the command also adds "+gh.ReadyLabel)
	flags.VarP((*targetList)(&req.Blockers), "blocked-by", "B", "an open issue that blocks this one, as a number or owner/repo#number; repeat it for more")
	flags.StringVarP(&req.Parent, "parent", "P", "", "the parent issue's number")
	return flags
}

// Parse reads bot-sessions issue create's arguments. It returns pflag.ErrHelp when
// the help flag is true.
func Parse(args []string) (Request, error) {
	var req Request
	flags := NewFlagSet(&req)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	// Cobra's help flag is a bool, so --help=false files the issue. Without
	// this flag, pflag returns ErrHelp for any help flag.
	help := flags.BoolP("help", "h", false, "")
	if err := singledash.Check(flags, args); err != nil {
		return req, err
	}
	if err := flags.Parse(args); err != nil {
		return req, err
	}
	if *help {
		return req, pflag.ErrHelp
	}
	return req, Validate(&req, flags.Args())
}

// Validate checks the request that the flags filled and the positional
// arguments, which bot-sessions issue create rejects. It adds gh.ReadyLabel
// to the labels, because a filed issue is approved for bot-sessions.
func Validate(req *Request, args []string) error {
	req.Parent = strings.TrimPrefix(req.Parent, "#")
	if !slices.ContainsFunc(req.Labels, func(l string) bool { return strings.EqualFold(l, gh.ReadyLabel) }) {
		req.Labels = append(req.Labels, gh.ReadyLabel)
	}
	switch {
	case len(args) > 0:
		return fmt.Errorf("unexpected argument %q", args[0])
	case req.Title == "":
		return errors.New("--title is required")
	case req.BodyFile == "":
		return errors.New("--body-file is required")
	case req.BodyFile == "-":
		return errors.New("--body-file can't read standard input; write the body to a file")
	case req.Parent != "" && !isDigits(req.Parent):
		return fmt.Errorf("--parent %q is not a number", req.Parent)
	}
	return nil
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}
