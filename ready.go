package main

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/spf13/cobra"
)

const readyUsage = "usage: bot-sessions ready N..."

func newReadyCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:         "ready N...",
		Short:       "add the " + gh.ReadyLabel + " label to each issue, and create the label when the repository lacks it",
		Annotations: toolsAnnotation("gh"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runReady(args, stdout, stderr)
		}),
	}
}

// runReady adds gh.ReadyLabel to each issue in the upstream remote's
// repository. gh issue edit refuses a label that the repository lacks, so
// the label is created first when it is missing.
func (e *env) runReady(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintf(stderr, "bot-sessions ready: give at least one issue number\n%s\n", readyUsage)
		return 2
	}
	issues := make([]int, len(args))
	for i, a := range args {
		n, err := strconv.Atoi(a)
		if err != nil || n <= 0 {
			fmt.Fprintf(stderr, "bot-sessions ready: %q is not an issue number\n%s\n", a, readyUsage)
			return 2
		}
		issues[i] = n
	}
	if !e.preflight("ready", stderr) {
		return 1
	}
	root, remote, err := e.endRemote()
	var repo string
	if err == nil {
		_, repo, err = e.ghRepo(e, root, remote)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions ready: %v\n", err)
		return 1
	}
	// gh's --repo reads a repository on github.com as OWNER/NAME.
	repo = strings.TrimPrefix(repo, "github.com/")
	out, err := e.runGh(e, "label", "list", "--repo", repo, "--search", gh.ReadyLabel, "--json", "name", "--jq", ".[].name")
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions ready: gh label list: %v\n", err)
		return 1
	}
	// GitHub matches label names without regard to case.
	if !slices.ContainsFunc(strings.Split(string(out), "\n"), func(l string) bool { return strings.EqualFold(strings.TrimSpace(l), gh.ReadyLabel) }) {
		if _, err := e.runGh(e, "label", "create", gh.ReadyLabel, "--repo", repo, "--description", "Ready for bot-sessions to plan and build"); err != nil {
			fmt.Fprintf(stderr, "bot-sessions ready: gh label create: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "created the %s label in %s\n", gh.ReadyLabel, repo)
	}
	defer e.afterWrite(stderr, "ready", root, []copyTarget{{repo, issues}})
	code := 0
	for _, n := range issues {
		num := strconv.Itoa(n)
		if _, err := e.runGh(e, "issue", "edit", num, "--repo", repo, "--add-label", gh.ReadyLabel); err != nil {
			fmt.Fprintf(stderr, "bot-sessions ready: #%d: %v\n", n, err)
			code = 1
			continue
		}
		fmt.Fprintf(stdout, "added the %s label to #%d\n", gh.ReadyLabel, n)
	}
	return code
}
