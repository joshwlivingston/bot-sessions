package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
)

func init() {
	commands = append(commands, command{
		name:    "issue",
		summary: "file an issue with its labels, blockers and parent",
		tools:   []string{"gh"},
		run:     runIssue,
	})
}

// issueRequest is what bot-sessions issue files. Guard reads the same flags
// to show it in the permission prompt.
type issueRequest struct {
	repo     string
	title    string
	bodyFile string
	labels   []string
	blockers []issueTarget
	parent   string
}

// issueTarget names an issue by its number, and by its repository when it lives
// in another one.
type issueTarget struct {
	repo   string
	number string
}

func (r issueTarget) String() string {
	return r.repo + "#" + r.number
}

var crossRepoRef = regexp.MustCompile(`^([^/\s#]+/[^/\s#]+)#(\d+)$`)

func parseIssueRef(s string) (issueTarget, error) {
	s = strings.TrimPrefix(s, "#")
	if isDigits(s) {
		return issueTarget{number: s}, nil
	}
	if m := crossRepoRef.FindStringSubmatch(s); m != nil {
		return issueTarget{repo: m[1], number: m[2]}, nil
	}
	return issueTarget{}, fmt.Errorf("%q names no issue; use a number or owner/repo#number", s)
}

type stringList []string

func (l *stringList) String() string { return strings.Join(*l, ", ") }

func (l *stringList) Set(v string) error {
	*l = append(*l, v)
	return nil
}

type targetList []issueTarget

func (l *targetList) String() string { return fmt.Sprint(*l) }

func (l *targetList) Set(v string) error {
	r, err := parseIssueRef(v)
	if err == nil {
		*l = append(*l, r)
	}
	return err
}

// parseIssueArgs reads bot-sessions issue's arguments. Flag errors go to
// output.
func parseIssueArgs(args []string, output io.Writer) (issueRequest, error) {
	var req issueRequest
	flags := flag.NewFlagSet("bot-sessions issue", flag.ContinueOnError)
	flags.SetOutput(output)
	flags.StringVar(&req.repo, "repo", "", "the repository as owner/repo; gh picks it from the folder when it is left out")
	flags.StringVar(&req.title, "title", "", "the issue's title")
	flags.StringVar(&req.bodyFile, "body-file", "", "the file that holds the issue's body")
	flags.Var((*stringList)(&req.labels), "label", "a label to add; repeat it for more")
	flags.Var((*targetList)(&req.blockers), "blocked-by", "an open issue that blocks this one, as a number or owner/repo#number; repeat it for more")
	flags.StringVar(&req.parent, "parent", "", "the number of the parent issue")
	if err := flags.Parse(args); err != nil {
		return req, err
	}
	req.parent = strings.TrimPrefix(req.parent, "#")
	switch {
	case flags.NArg() > 0:
		return req, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	case req.title == "":
		return req, errors.New("-title is required")
	case req.bodyFile == "":
		return req, errors.New("-body-file is required")
	case req.bodyFile == "-":
		return req, errors.New("-body-file can't read standard input; write the body to a file")
	case req.parent != "" && !isDigits(req.parent):
		return req, fmt.Errorf("-parent %q is not a number", req.parent)
	}
	return req, nil
}

// runGh runs gh and returns its output, or an error that holds what gh
// printed to stderr. Tests replace it.
var runGh = func(args ...string) ([]byte, error) {
	cmd := exec.Command("gh", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if msg := strings.TrimSpace(stderr.String()); err != nil && msg != "" {
		err = errors.New(msg)
	}
	return out, err
}

var createdURL = regexp.MustCompile(`https?://\S+/issues/(\d+)\s*$`)

// runIssue files an issue, then links each blocker and the parent. The gh
// calls it makes never reach guard, so the maintainer approves the whole
// issue in the prompt for this one command.
func runIssue(args []string, stdout, stderr io.Writer) int {
	var flagErrors bytes.Buffer
	req, err := parseIssueArgs(args, &flagErrors)
	if err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintf(stderr, "bot-sessions issue: %v\n", err)
		}
		fmt.Fprint(stderr, flagErrors.String())
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if !preflight("issue", stderr) {
		return 1
	}
	repo := req.repo
	if repo == "" {
		repo = "{owner}/{repo}"
	}
	endpoint := func(r issueTarget) string {
		if r.repo == "" {
			r.repo = repo
		}
		return "repos/" + r.repo + "/issues/" + r.number
	}
	// Every number is checked before the create, so a typo files nothing.
	blockerIDs := make([]string, len(req.blockers))
	for i, b := range req.blockers {
		out, err := runGh("api", endpoint(b), "--jq", ".id")
		if err != nil {
			fmt.Fprintf(stderr, "bot-sessions issue: blocker %s: %v\n", b, err)
			return 1
		}
		blockerIDs[i] = strings.TrimSpace(string(out))
	}
	parent := issueTarget{number: req.parent}
	if req.parent != "" {
		if _, err := runGh("api", endpoint(parent), "--jq", ".number"); err != nil {
			fmt.Fprintf(stderr, "bot-sessions issue: parent %s: %v\n", parent, err)
			return 1
		}
	}
	create := []string{"issue", "create"}
	if req.repo != "" {
		create = append(create, "--repo", req.repo)
	}
	create = append(create, "--title", req.title, "--body-file", req.bodyFile)
	for _, l := range req.labels {
		create = append(create, "--label", l)
	}
	out, err := runGh(create...)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions issue: gh issue create: %v\n", err)
		return 1
	}
	m := createdURL.FindStringSubmatch(strings.TrimSpace(string(out)))
	if m == nil {
		fmt.Fprintf(stderr, "bot-sessions issue: gh issue create printed no issue URL, so nothing was linked: %s\n", strings.TrimSpace(string(out)))
		return 1
	}
	created := issueTarget{number: m[1]}
	fmt.Fprintf(stdout, "created #%s %s\n", created.number, m[0])
	code := 0
	failed := func(link string, err error) {
		fmt.Fprintf(stderr, "bot-sessions issue: created #%s, but linking %s failed: %v\n", created.number, link, err)
		code = 1
	}
	for i, b := range req.blockers {
		if _, err := runGh("api", "--method", "POST", endpoint(created)+"/dependencies/blocked_by", "-F", "issue_id="+blockerIDs[i]); err != nil {
			failed("blocker "+b.String(), err)
		}
	}
	if req.parent != "" {
		id, err := runGh("api", endpoint(created), "--jq", ".id")
		if err == nil {
			_, err = runGh("api", "--method", "POST", endpoint(parent)+"/sub_issues", "-F", "sub_issue_id="+strings.TrimSpace(string(id)))
		}
		if err != nil {
			failed("parent "+parent.String(), err)
		}
	}
	return code
}
