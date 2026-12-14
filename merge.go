package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/spf13/cobra"
)

func newMergeCmd() *cobra.Command {
	return &cobra.Command{
		Use:         strings.TrimPrefix(mergeSynopsis, "bot-sessions "),
		Short:       "squash-merge each pull request, or the open pull request that closes each issue",
		Long:        "squash-merge each pull request, or the open pull request that closes each issue\n\n" + mergeNumbersHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev"),
		RunE:        runE(runMerge),
	}
}

const mergeSynopsis = "bot-sessions merge N..."

const mergeUsage = "usage: " + mergeSynopsis + "\n" + mergeNumbersHelp

// mergeNumbersHelp explains the numbers that merge accepts.
const mergeNumbersHelp = "Each N is an issue number or a pull request number. An issue number names the open pull request in this repository that closes the issue."

// mergeTarget is what GitHub knows about one number.
type mergeTarget struct {
	// isPR is true when the number names a pull request, and false when it
	// names an issue.
	isPR bool
	// state is a pull request's state: OPEN, CLOSED or MERGED.
	state string
	// openPRs lists, for an issue, the open pull requests in this repository
	// that close it.
	openPRs []int
}

// runMerge resolves every number before it merges anything, so that a
// mistyped number leaves every pull request open.
func runMerge(args []string, stdout, stderr io.Writer) int {
	numbers, ok := parseNumberArgs("merge", mergeUsage, args, stderr)
	if !ok {
		return 2
	}
	if !preflight("merge", stderr) {
		return 1
	}
	root, remote, err := endRemote()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions merge: %v\n", err)
		return 1
	}
	targets, err := fetchMergeTargets(root, remote, numbers)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions merge: %v\n", err)
		return 1
	}
	var prs []int
	seen := map[int]bool{}
	failed := false
	fail := func(format string, a ...any) {
		fmt.Fprintf(stderr, "bot-sessions merge: "+format+"\n", a...)
		failed = true
	}
	for _, n := range numbers {
		t, found := targets[n]
		pr := n
		switch {
		case !found:
			fail("#%d names no issue or pull request in this repository", n)
			continue
		case t.isPR && t.state != "OPEN":
			fail("PR #%d is %s", n, strings.ToLower(t.state))
			continue
		case t.isPR:
		case len(t.openPRs) == 0:
			fail("#%d has no open pull request that closes it", n)
			continue
		case len(t.openPRs) > 1:
			fail("#%d has several open pull requests that close it: %s", n, refs(t.openPRs))
			continue
		default:
			pr = t.openPRs[0]
			fmt.Fprintf(stdout, "PR #%d closes #%d\n", pr, n)
		}
		if !seen[pr] {
			seen[pr] = true
			prs = append(prs, pr)
		}
	}
	var heads map[int]string
	if !failed {
		var problems []string
		heads, problems = checkBranchReviews(root, remote, prs)
		for _, problem := range problems {
			fail("%s", problem)
		}
	}
	if failed {
		fmt.Fprintln(stderr, "bot-sessions merge: merged nothing")
		return 1
	}
	for i, pr := range prs {
		fmt.Fprintf(stdout, "merging PR #%d\n", pr)
		if err := mergePR(root, remote, pr, heads[pr], stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "bot-sessions merge: PR #%d: %v\n", pr, err)
			fmt.Fprintf(stderr, "bot-sessions merge: left unmerged: %s\n", refs(prs[i:]))
			return 1
		}
	}
	return 0
}

// checkBranchReviews returns each pull request's head commit, and lists each
// pull request whose head lacks a branch review that is done and closed,
// with the command that reviews it.
func checkBranchReviews(root, remote string, prs []int) (heads map[int]string, problems []string) {
	heads = map[int]string{}
	for _, pr := range prs {
		head, err := fetchPRHead(root, remote, pr)
		if err != nil {
			problems = append(problems, fmt.Sprintf("PR #%d: %v", pr, err))
			continue
		}
		out, err := listReviews(root, "--branch", head.branch)
		var jobs []reviewJob
		if err == nil {
			err = json.Unmarshal(out, &jobs)
		}
		if err != nil {
			problems = append(problems, fmt.Sprintf("PR #%d: roborev list: %v", pr, err))
			continue
		}
		var newest *reviewJob
		for i, j := range jobs {
			if j.GitRef == branchReviewRef(head.sha) && (newest == nil || j.ID > newest.ID) {
				newest = &jobs[i]
			}
		}
		heads[pr] = head.sha
		short := head.sha
		if len(short) > 7 {
			short = short[:7]
		}
		var state string
		switch {
		case newest == nil:
			state = "lacks a branch review"
		case newest.Status != "done":
			state = fmt.Sprintf("has branch review job %d with status %s", newest.ID, newest.Status)
		case !newest.Closed:
			state = fmt.Sprintf("has branch review job %d, which is open", newest.ID)
		default:
			continue
		}
		problems = append(problems, fmt.Sprintf("PR #%d at %s %s; run bot-sessions review %d", pr, short, state, pr))
	}
	return heads, problems
}

// refs is each number as #N, joined with commas.
func refs(numbers []int) string {
	names := make([]string, len(numbers))
	for i, n := range numbers {
		names[i] = fmt.Sprintf("#%d", n)
	}
	return strings.Join(names, ", ")
}

// fetchMergeTargets asks GitHub what each number names. A number that names
// nothing is left out. Tests replace it.
var fetchMergeTargets = func(root, remote string, numbers []int) (map[int]mergeTarget, error) {
	var fields strings.Builder
	for _, n := range numbers {
		fmt.Fprintf(&fields, " n%d: issueOrPullRequest(number: %d) { __typename ... on PullRequest { state } ... on Issue { closedByPullRequestsReferences(first: 50, includeClosedPrs: false) { nodes { number state repository { nameWithOwner } } } } }", n, n)
	}
	query := `query($owner: String!, $name: String!) { repository(owner: $owner, name: $name) { nameWithOwner` + fields.String() + ` } }`
	cmd, err := ghAPI(context.Background(), root, remote, "graphql", "-F", "owner={owner}", "-F", "name={repo}", "-f", "query="+query)
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, errors.New("gh is not installed or not on PATH")
	}
	// A number that names nothing fails the command, but gh still prints the
	// results for the others.
	targets, perr := parseMergeTargets(out, numbers)
	if perr == nil {
		return targets, nil
	}
	if err != nil {
		return nil, fmt.Errorf("gh api graphql: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil, perr
}

func parseMergeTargets(out []byte, numbers []int) (map[int]mergeTarget, error) {
	var resp struct {
		Data struct {
			Repository map[string]json.RawMessage `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("reading the gh api graphql output: %v", err)
	}
	for _, e := range resp.Errors {
		if e.Type != "NOT_FOUND" {
			return nil, fmt.Errorf("gh api graphql: %s", e.Message)
		}
	}
	var repo string
	if raw, ok := resp.Data.Repository["nameWithOwner"]; !ok || json.Unmarshal(raw, &repo) != nil || repo == "" {
		return nil, errors.New("the gh api graphql output names no repository")
	}
	targets := map[int]mergeTarget{}
	for _, n := range numbers {
		var item *struct {
			Typename string `json:"__typename"`
			State    string `json:"state"`
			ClosedBy struct {
				Nodes []struct {
					Number     int    `json:"number"`
					State      string `json:"state"`
					Repository struct {
						NameWithOwner string `json:"nameWithOwner"`
					} `json:"repository"`
				} `json:"nodes"`
			} `json:"closedByPullRequestsReferences"`
		}
		raw, ok := resp.Data.Repository[fmt.Sprintf("n%d", n)]
		if !ok {
			continue
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, fmt.Errorf("reading the gh api graphql output for #%d: %v", n, err)
		}
		switch {
		case item == nil:
		case item.Typename == "PullRequest":
			targets[n] = mergeTarget{isPR: true, state: item.State}
		case item.Typename == "Issue":
			t := mergeTarget{}
			for _, pr := range item.ClosedBy.Nodes {
				if pr.State == "OPEN" && strings.EqualFold(pr.Repository.NameWithOwner, repo) {
					t.openPRs = append(t.openPRs, pr.Number)
				}
			}
			targets[n] = t
		}
	}
	return targets, nil
}

// mergePR squash-merges pull request pr in the upstream remote's repository,
// and only while its head is the commit head, which the branch review
// checked. gh's output goes to stdout and stderr. Tests replace it.
var mergePR = func(root, remote string, pr int, head string, stdout, stderr io.Writer) error {
	_, repo, err := ghRepo(root, remote)
	if err != nil {
		return err
	}
	cmd := gh.Command(context.Background(), root, "pr", "merge", fmt.Sprint(pr), "--squash", "--match-head-commit", head)
	cmd.Env = append(os.Environ(), "GH_REPO="+repo)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); errors.Is(err, exec.ErrNotFound) {
		return gh.ErrNotInstalled
	} else if err != nil {
		return fmt.Errorf("gh pr merge: %v", err)
	}
	return nil
}
