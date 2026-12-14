package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/spf13/cobra"
)

func newPruneCmd() *cobra.Command {
	return &cobra.Command{
		Use:         "prune",
		Short:       "close the sessions of closed issues and remove their worktrees",
		Annotations: toolsAnnotation("git", "gh"),
		RunE:        runE(runPrune),
	}
}

func runPrune(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions prune: unexpected argument %q\n", args[0])
		return 2
	}
	if !preflight("prune", stderr) {
		return 1
	}
	if err := prune(stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions prune: %v\n", err)
		return 1
	}
	return 0
}

// prune closes each recorded session whose issue is closed or whose wrapper
// has ended.
func prune(stdout io.Writer) error {
	worktrees, err := git.WorktreePaths("")
	if err != nil {
		return err
	}
	root := filepath.FromSlash(worktrees[0])
	records, err := loadSessions()
	if err != nil {
		return err
	}
	states, err := issueStates(root, records)
	if err != nil {
		return err
	}
	confirm := newConfirm(stdin, stdout)
	pruned := false
	var errs []error
	for _, r := range records {
		reason := ""
		switch {
		case states[r.Issue] == "CLOSED":
			reason = "the issue is closed"
		case !sessionRunning(r):
			reason = "its process ended"
		default:
			continue
		}
		pruned = true
		fmt.Fprintf(stdout, "closing the %s session for %s: %s\n", r.Mode, r.label(), reason)
		if _, err := closeSession(root, r, true, confirm, stdout); err != nil {
			errs = append(errs, err)
		}
	}
	if !pruned {
		fmt.Fprintln(stdout, "nothing to prune")
	}
	return errors.Join(errs...)
}

// issueStates returns OPEN or CLOSED for each recorded issue that GitHub
// knows, from one query.
func issueStates(root string, records []sessionRecord) (map[int]string, error) {
	var numbers []int
	seen := map[int]bool{}
	for _, r := range records {
		// A draft session's record has issue 0.
		if r.Issue >= 1 && !seen[r.Issue] {
			seen[r.Issue] = true
			numbers = append(numbers, r.Issue)
		}
	}
	if len(numbers) == 0 {
		return map[int]string{}, nil
	}
	return fetchIssueStates(root, upstreamRemote(root), numbers)
}

// fetchIssueStates asks GitHub for the issues' states. Tests replace it.
var fetchIssueStates = func(root, remote string, numbers []int) (map[int]string, error) {
	var fields strings.Builder
	for _, n := range numbers {
		fmt.Fprintf(&fields, " i%d: issue(number: %d) { state }", n, n)
	}
	query := `query($owner: String!, $name: String!) { repository(owner: $owner, name: $name) {` + fields.String() + ` } }`
	cmd, err := ghAPI(context.Background(), root, remote, "graphql", "-F", "owner={owner}", "-F", "name={repo}", "-f", "query="+query)
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, gh.ErrNotInstalled
	}
	// A number that names no issue fails the command, but gh still prints
	// the states of the others.
	states, perr := parseIssueStates(out, numbers)
	if perr == nil {
		return states, nil
	}
	if err != nil {
		return nil, fmt.Errorf("gh api graphql: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil, perr
}

func parseIssueStates(out []byte, numbers []int) (map[int]string, error) {
	var resp struct {
		Data struct {
			Repository map[string]*struct {
				State string `json:"state"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("reading the gh api graphql output: %v", err)
	}
	if resp.Data.Repository == nil {
		return nil, errors.New("the gh api graphql output names no repository")
	}
	states := map[int]string{}
	for _, n := range numbers {
		if is := resp.Data.Repository[fmt.Sprintf("i%d", n)]; is != nil {
			states[n] = is.State
		}
	}
	return states, nil
}
