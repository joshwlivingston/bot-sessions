package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/issueflags"
	"github.com/spf13/cobra"
)

// newIssueCmd groups the issue commands. A flag before the subcommand would
// let Cobra find create after it, so the parent parses nothing itself.
func newIssueCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:                "issue",
		Short:              "file issues",
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, a := range args {
				if a != "-h" && a != "--help" {
					return errors.New("name a subcommand before its flags, as in bot-sessions issue create --title ...")
				}
			}
			return cmd.Help()
		},
	}
	cmd.AddCommand(newIssueCreateCmd())
	return cmd
}

func newIssueCreateCmd() *cobra.Command {
	var req issueflags.Request
	cmd := &cobra.Command{
		Use:         "create --title TITLE --body-file FILE [--repo OWNER/REPO] [--label LABEL]... [--blocked-by N]... [--parent N]",
		Short:       "file an issue with its labels, blockers and parent",
		Annotations: toolsAnnotation("gh"),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Guard runs the same checks, so the prompt shows what the
			// command files.
			if err := issueflags.Validate(&req, args); err != nil {
				return err
			}
			return runE(func(_ []string, stdout, stderr io.Writer) int {
				return runIssue(req, stdout, stderr)
			})(cmd, args)
		},
	}
	cmd.Flags().AddFlagSet(issueflags.NewFlagSet(&req))
	return cmd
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
func runIssue(req issueflags.Request, stdout, stderr io.Writer) int {
	if !preflight("issue create", stderr) {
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
			fmt.Fprintf(stderr, "bot-sessions issue create: blocker %s: %v\n", b, err)
			return 1
		}
		blockerIDs[i] = strings.TrimSpace(string(out))
	}
	parent := issueflags.Target{Number: req.Parent}
	if req.Parent != "" {
		if _, err := runGh("api", endpoint(parent), "--jq", ".number"); err != nil {
			fmt.Fprintf(stderr, "bot-sessions issue create: parent %s: %v\n", parent, err)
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
		fmt.Fprintf(stderr, "bot-sessions issue create: gh issue create: %v\n", err)
		return 1
	}
	m := createdURL.FindStringSubmatch(strings.TrimSpace(string(out)))
	if m == nil {
		fmt.Fprintf(stderr, "bot-sessions issue create: gh issue create printed no issue URL, so nothing was linked: %s\n", strings.TrimSpace(string(out)))
		return 1
	}
	created := issueflags.Target{Number: m[1]}
	fmt.Fprintf(stdout, "created #%s %s\n", created.Number, m[0])
	code := 0
	failed := func(link string, err error) {
		fmt.Fprintf(stderr, "bot-sessions issue create: created #%s, but linking %s failed: %v\n", created.Number, link, err)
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
