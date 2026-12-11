package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

// fetchNumbers asks GitHub which of the numbers name pull requests, and
// returns each pull request's closing issues in this repository. A number
// that names an issue, or nothing, is left out. Tests replace it.
var fetchNumbers = func(root, remote string, numbers []int) (map[int][]int, error) {
	var fields strings.Builder
	for _, n := range numbers {
		fmt.Fprintf(&fields, " n%d: issueOrPullRequest(number: %d) { __typename ... on PullRequest { closingIssuesReferences(first: 50) { nodes { number repository { nameWithOwner } } } } }", n, n)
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
	prs, perr := parseNumbers(out, numbers)
	if perr == nil {
		return prs, nil
	}
	if err != nil {
		return nil, fmt.Errorf("gh api graphql: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil, perr
}

// fetchChanged asks GitHub when each issue last changed. Tests replace it.
var fetchChanged = func(root, remote string, issues []int) (map[int]time.Time, error) {
	var fields strings.Builder
	for _, n := range issues {
		fmt.Fprintf(&fields, " n%d: issue(number: %d) { %s }", n, n, changeFields)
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
		return nil, errors.New("gh is not installed or not on PATH")
	}
	if err != nil {
		return nil, fmt.Errorf("gh api graphql: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parseChanged(out, issues)
}

func parseChanged(out []byte, issues []int) (map[int]time.Time, error) {
	var resp struct {
		Data struct {
			Repository map[string]*changeTimes `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("reading the gh api graphql output: %v", err)
	}
	changed := map[int]time.Time{}
	for _, n := range issues {
		c := resp.Data.Repository[fmt.Sprintf("n%d", n)]
		if c == nil {
			return nil, fmt.Errorf("the gh api graphql output lacks #%d", n)
		}
		changed[n] = c.changed()
	}
	return changed, nil
}

func parseNumbers(out []byte, numbers []int) (map[int][]int, error) {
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
	// A number that names nothing is NOT_FOUND. Any other error may hide a
	// pull request, which would then count as an issue.
	for _, e := range resp.Errors {
		if e.Type != "NOT_FOUND" {
			return nil, fmt.Errorf("gh api graphql: %s", e.Message)
		}
	}
	var repo string
	if raw, ok := resp.Data.Repository["nameWithOwner"]; !ok || json.Unmarshal(raw, &repo) != nil || repo == "" {
		return nil, errors.New("the gh api graphql output names no repository")
	}
	prs := map[int][]int{}
	for _, n := range numbers {
		var item *struct {
			Typename string `json:"__typename"`
			Closing  struct {
				Nodes []struct {
					Number     int `json:"number"`
					Repository struct {
						NameWithOwner string `json:"nameWithOwner"`
					} `json:"repository"`
				} `json:"nodes"`
			} `json:"closingIssuesReferences"`
		}
		raw, ok := resp.Data.Repository[fmt.Sprintf("n%d", n)]
		if !ok {
			continue
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, fmt.Errorf("reading the gh api graphql output for #%d: %v", n, err)
		}
		if item == nil || item.Typename != "PullRequest" {
			continue
		}
		closes := []int{}
		for _, c := range item.Closing.Nodes {
			if strings.EqualFold(c.Repository.NameWithOwner, repo) {
				closes = append(closes, c.Number)
			}
		}
		prs[n] = closes
	}
	return prs, nil
}

// expandPRs replaces each pull request number in args with the issues it
// closes, and keeps each issue once, in order. Only the numbers in lookup go
// to GitHub. The others are issues.
func expandPRs(root, remote string, args, lookup []int, stdout io.Writer) ([]int, error) {
	prs := map[int][]int{}
	if len(lookup) > 0 {
		var err error
		if prs, err = fetchNumbers(root, remote, lookup); err != nil {
			return nil, err
		}
	}
	var issues []int
	seen := map[int]bool{}
	add := func(n int) {
		if !seen[n] {
			seen[n] = true
			issues = append(issues, n)
		}
	}
	for _, n := range args {
		closes, ok := prs[n]
		if !ok {
			add(n)
			continue
		}
		if len(closes) == 0 {
			fmt.Fprintf(stdout, "PR #%d closes no issue in this repository\n", n)
			continue
		}
		names := make([]string, len(closes))
		for i, c := range closes {
			names[i] = fmt.Sprintf("#%d", c)
			add(c)
		}
		fmt.Fprintf(stdout, "PR #%d closes %s\n", n, strings.Join(names, ", "))
	}
	return issues, nil
}
