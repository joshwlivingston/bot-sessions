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

	"github.com/joshwlivingston/bot-sessions/internal/issueflags"
)

func init() {
	commands = append(commands, command{
		name:    "issue",
		summary: "file an issue with its labels, blockers and parent",
		tools:   []string{"gh"},
		usage:   "bot-sessions issue -title TITLE -body-file FILE [-repo OWNER/REPO] [-label LABEL]... [-blocked-by N]... [-parent N]",
		flags:   func() *flag.FlagSet { return issueflags.NewFlagSet(new(issueflags.Request)) },
		run:     runIssue,
	})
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
	req, err := issueflags.Parse(args, &flagErrors)
	if errors.Is(err, flag.ErrHelp) {
		printCommandUsage(lookupCommand("issue"), stdout)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions issue: %v\n", err)
		fmt.Fprint(stderr, flagErrors.String())
		printCommandUsage(lookupCommand("issue"), stderr)
		return 2
	}
	if !preflight("issue", stderr) {
		return 1
	}
	repo := req.Repo
	if repo == "" {
		repo = "{owner}/{repo}"
	}
	endpoint := func(r issueflags.Target) string {
		if r.Repo == "" {
			r.Repo = repo
		}
		return "repos/" + r.Repo + "/issues/" + r.Number
	}
	// Every number is checked before the create, so a typo files nothing.
	blockerIDs := make([]string, len(req.Blockers))
	for i, b := range req.Blockers {
		out, err := runGh("api", endpoint(b), "--jq", ".id")
		if err != nil {
			fmt.Fprintf(stderr, "bot-sessions issue: blocker %s: %v\n", b, err)
			return 1
		}
		blockerIDs[i] = strings.TrimSpace(string(out))
	}
	parent := issueflags.Target{Number: req.Parent}
	if req.Parent != "" {
		if _, err := runGh("api", endpoint(parent), "--jq", ".number"); err != nil {
			fmt.Fprintf(stderr, "bot-sessions issue: parent %s: %v\n", parent, err)
			return 1
		}
	}
	create := []string{"issue", "create"}
	if req.Repo != "" {
		create = append(create, "--repo", req.Repo)
	}
	create = append(create, "--title", req.Title, "--body-file", req.BodyFile)
	for _, l := range req.Labels {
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
	created := issueflags.Target{Number: m[1]}
	fmt.Fprintf(stdout, "created #%s %s\n", created.Number, m[0])
	code := 0
	failed := func(link string, err error) {
		fmt.Fprintf(stderr, "bot-sessions issue: created #%s, but linking %s failed: %v\n", created.Number, link, err)
		code = 1
	}
	for i, b := range req.Blockers {
		if _, err := runGh("api", "--method", "POST", endpoint(created)+"/dependencies/blocked_by", "-F", "issue_id="+blockerIDs[i]); err != nil {
			failed("blocker "+b.String(), err)
		}
	}
	if req.Parent != "" {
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
