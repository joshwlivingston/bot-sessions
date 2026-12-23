package gh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// IssueRef is an issue that another issue or a pull request names.
type IssueRef struct {
	Number     int    `json:"number"`
	State      string `json:"state"`
	Repository struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
}

// RefList is a GraphQL connection of issue references.
type RefList struct {
	Nodes []IssueRef `json:"nodes"`
}

// Issue is an open issue as bot-sessions status reads it.
type Issue struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	Parent    *IssueRef `json:"parent"`
	BlockedBy RefList   `json:"blockedBy"`
	SubIssues RefList   `json:"subIssues"`
	Labels    struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"labels"`
	ChangeTimes
}

// ReadyLabel marks an issue that is ready for bot-sessions.
const ReadyLabel = "bot-sessions"

// HasLabel reports whether the issue has the label name.
func (is Issue) HasLabel(name string) bool {
	for _, l := range is.Labels.Nodes {
		if strings.EqualFold(l.Name, name) {
			return true
		}
	}
	return false
}

// ChangeTimes are the GitHub fields that together tell when an issue last
// changed. Labels, blockers, the parent, sub-issues and the title show up
// only as timeline events. Comments come from their own field, because the
// timeline's updatedAt misses a comment's edits.
type ChangeTimes struct {
	LastEditedAt *time.Time `json:"lastEditedAt"`
	Comments     struct {
		Nodes []CommentTimes `json:"nodes"`
	} `json:"comments"`
	Timeline struct {
		UpdatedAt *time.Time `json:"updatedAt"`
	} `json:"timelineItems"`
}

// CommentTimes are when one of an issue's comments was created and last edited.
type CommentTimes struct {
	CreatedAt    time.Time  `json:"createdAt"`
	LastEditedAt *time.Time `json:"lastEditedAt"`
}

// Changed returns the latest of c's times, which is when the issue last
// changed.
func (c ChangeTimes) Changed() time.Time {
	var latest time.Time
	later := func(t *time.Time) {
		if t != nil && t.After(latest) {
			latest = *t
		}
	}
	later(c.LastEditedAt)
	later(c.Timeline.UpdatedAt)
	for _, cm := range c.Comments.Nodes {
		later(&cm.CreatedAt)
		later(cm.LastEditedAt)
	}
	return latest
}

// PR is an open pull request with the issues it closes.
type PR struct {
	Number                  int     `json:"number"`
	ClosingIssuesReferences RefList `json:"closingIssuesReferences"`
}

// Repo is a repository's open issues and open pull requests.
type Repo struct {
	// Name is the repository as OWNER/NAME.
	Name   string
	Issues []Issue
	PRs    []PR
}

// MergeTarget is what GitHub knows about one number.
type MergeTarget struct {
	// IsPR is true when the number names a pull request, and false when it
	// names an issue.
	IsPR bool
	// State is a pull request's state, OPEN, CLOSED or MERGED, or an
	// issue's state, OPEN or CLOSED.
	State string
	// OpenPRs lists, for an issue, the open pull requests in this repository
	// that close it.
	OpenPRs []int
	// Labels are an issue's labels.
	Labels []string
}

const refFields = `number state repository { nameWithOwner }`

// changeItemTypes are the timeline's item types that change an issue. Every
// change counts, including a mention from another issue, pull request or
// commit, because a plan session checks each one against the plan.
// ISSUE_COMMENT is left out, because comments(last: 100) reads comments.
// Subscriptions are left out, because they change who gets notified and
// leave the issue as it is.
const changeItemTypes = `ADDED_TO_PROJECT_EVENT ADDED_TO_PROJECT_V2_EVENT ASSIGNED_EVENT CLOSED_EVENT COMMENT_DELETED_EVENT CONNECTED_EVENT CONVERTED_FROM_DRAFT_EVENT CONVERTED_NOTE_TO_ISSUE_EVENT CONVERTED_TO_DISCUSSION_EVENT DEMILESTONED_EVENT DISCONNECTED_EVENT LABELED_EVENT LOCKED_EVENT MARKED_AS_DUPLICATE_EVENT MILESTONED_EVENT MOVED_COLUMNS_IN_PROJECT_EVENT PINNED_EVENT PROJECT_V2_ITEM_STATUS_CHANGED_EVENT REMOVED_FROM_PROJECT_EVENT REMOVED_FROM_PROJECT_V2_EVENT RENAMED_TITLE_EVENT REOPENED_EVENT TRANSFERRED_EVENT UNASSIGNED_EVENT UNLABELED_EVENT UNLOCKED_EVENT USER_BLOCKED_EVENT UNMARKED_AS_DUPLICATE_EVENT UNPINNED_EVENT ISSUE_COMMENT_PINNED_EVENT ISSUE_COMMENT_UNPINNED_EVENT ISSUE_TYPE_ADDED_EVENT ISSUE_TYPE_REMOVED_EVENT ISSUE_TYPE_CHANGED_EVENT ISSUE_FIELD_ADDED_EVENT ISSUE_FIELD_REMOVED_EVENT ISSUE_FIELD_CHANGED_EVENT SUB_ISSUE_ADDED_EVENT SUB_ISSUE_REMOVED_EVENT PARENT_ISSUE_ADDED_EVENT PARENT_ISSUE_REMOVED_EVENT BLOCKED_BY_ADDED_EVENT BLOCKING_ADDED_EVENT BLOCKED_BY_REMOVED_EVENT BLOCKING_REMOVED_EVENT CROSS_REFERENCED_EVENT REFERENCED_EVENT`

// changeFields read ChangeTimes. The filtered timeline's updatedAt skips
// comments, which comments(last: 100) reads.
const changeFields = `lastEditedAt comments(last: 100) { nodes { createdAt lastEditedAt } } timelineItems(last: 1, itemTypes: [` + changeItemTypes + `]) { updatedAt }`

const repoQuery = `query($owner: String!, $name: String!, $cursor: String) {
  repository(owner: $owner, name: $name) {
    nameWithOwner
    issues(states: OPEN, first: 100, after: $cursor, orderBy: {field: CREATED_AT, direction: ASC}) {
      pageInfo { hasNextPage endCursor }
      nodes {
        number title ` + changeFields + `
        parent { ` + refFields + ` }
        blockedBy(first: 50) { nodes { ` + refFields + ` } }
        subIssues(first: 100) { nodes { ` + refFields + ` } }
        labels(first: 20, orderBy: {field: NAME, direction: ASC}) { nodes { name } }
      }
    }
    pullRequests(states: OPEN, first: 100) {
      nodes { number closingIssuesReferences(first: 50) { nodes { ` + refFields + ` } } }
    }
  }
}`

type repoResponse struct {
	Data struct {
		Repository struct {
			NameWithOwner string `json:"nameWithOwner"`
			Issues        struct {
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
				Nodes []Issue `json:"nodes"`
			} `json:"issues"`
			PullRequests struct {
				Nodes []PR `json:"nodes"`
			} `json:"pullRequests"`
		} `json:"repository"`
	} `json:"data"`
}

// OpenWork reads repo's open issues, page by page, and its open pull
// requests.
func (g GH) OpenWork(ctx context.Context, host, repo string) (Repo, error) {
	var r Repo
	cursor := ""
	for {
		var vars map[string]string
		if cursor != "" {
			vars = map[string]string{"cursor": cursor}
		}
		out, err := g.Query(ctx, host, repo, repoQuery, vars)
		if err != nil {
			return Repo{}, err
		}
		var resp repoResponse
		if err := json.Unmarshal(out, &resp); err != nil {
			return Repo{}, fmt.Errorf("reading the gh api graphql output: %v", err)
		}
		page := resp.Data.Repository
		if cursor == "" {
			r.Name = page.NameWithOwner
			r.PRs = page.PullRequests.Nodes
		}
		r.Issues = append(r.Issues, page.Issues.Nodes...)
		if !page.Issues.PageInfo.HasNextPage {
			return r, nil
		}
		cursor = page.Issues.PageInfo.EndCursor
	}
}

// repositoryQuery wraps fields in a query on the repository that $owner and
// $name name.
func repositoryQuery(fields string) string {
	return `query($owner: String!, $name: String!) { repository(owner: $owner, name: $name) {` + fields + ` } }`
}

// partial runs query through g and parses its output. A number that names nothing
// fails the command, but gh still prints the results for the others, so
// output that parses wins over the error.
func partial[T any](ctx context.Context, g GH, host, repo, query string, parse func([]byte) (T, error)) (T, error) {
	out, err := g.Query(ctx, host, repo, query, nil)
	if errors.Is(err, ErrNotInstalled) {
		return *new(T), err
	}
	v, perr := parse(out)
	if perr == nil {
		return v, nil
	}
	var zero T
	if err != nil {
		return zero, err
	}
	return zero, perr
}

// IssueStates returns OPEN or CLOSED for each of the numbers that names an
// issue in repo.
func (g GH) IssueStates(ctx context.Context, host, repo string, numbers []int) (map[int]string, error) {
	var fields strings.Builder
	for _, n := range numbers {
		fmt.Fprintf(&fields, " i%d: issue(number: %d) { state }", n, n)
	}
	return partial(ctx, g, host, repo, repositoryQuery(fields.String()), func(out []byte) (map[int]string, error) {
		return parseIssueStates(out, numbers)
	})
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

// ClosedIssues returns each of the numbers that names a closed issue in repo,
// with its title and labels, in the order of numbers.
func (g GH) ClosedIssues(ctx context.Context, host, repo string, numbers []int) ([]Issue, error) {
	var fields strings.Builder
	for _, n := range numbers {
		fmt.Fprintf(&fields, " i%d: issue(number: %d) { number title state labels(first: 20, orderBy: {field: NAME, direction: ASC}) { nodes { name } } }", n, n)
	}
	return partial(ctx, g, host, repo, repositoryQuery(fields.String()), func(out []byte) ([]Issue, error) {
		return parseClosedIssues(out, numbers)
	})
}

func parseClosedIssues(out []byte, numbers []int) ([]Issue, error) {
	var resp struct {
		Data struct {
			Repository map[string]*struct {
				Issue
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
	var closed []Issue
	for _, n := range numbers {
		if is := resp.Data.Repository[fmt.Sprintf("i%d", n)]; is != nil && is.State == "CLOSED" {
			closed = append(closed, is.Issue)
		}
	}
	return closed, nil
}

// PullRequestClosings finds which of the numbers name pull requests in
// repo, and returns each pull request's closing issues in repo. A number
// that names an issue, or nothing, is left out.
func (g GH) PullRequestClosings(ctx context.Context, host, repo string, numbers []int) (map[int][]int, error) {
	var fields strings.Builder
	fields.WriteString(" nameWithOwner")
	for _, n := range numbers {
		fmt.Fprintf(&fields, " n%d: issueOrPullRequest(number: %d) { __typename ... on PullRequest { closingIssuesReferences(first: 50) { nodes { number repository { nameWithOwner } } } } }", n, n)
	}
	return partial(ctx, g, host, repo, repositoryQuery(fields.String()), func(out []byte) (map[int][]int, error) {
		return parseNumbers(out, numbers)
	})
}

// graphQLResponse is a response whose repository fields have aliases, with
// the errors that GitHub reports.
type graphQLResponse struct {
	Data struct {
		Repository map[string]json.RawMessage `json:"repository"`
	} `json:"data"`
	Errors []struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"errors"`
}

// readAliased reads out and returns its repository's fields with the
// repository's OWNER/NAME. A number that names nothing is NOT_FOUND. Any
// other error may hide a pull request, which would then count as an issue.
func readAliased(out []byte) (map[string]json.RawMessage, string, error) {
	var resp graphQLResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, "", fmt.Errorf("reading the gh api graphql output: %v", err)
	}
	for _, e := range resp.Errors {
		if e.Type != "NOT_FOUND" {
			return nil, "", fmt.Errorf("gh api graphql: %s", e.Message)
		}
	}
	var repo string
	if raw, ok := resp.Data.Repository["nameWithOwner"]; !ok || json.Unmarshal(raw, &repo) != nil || repo == "" {
		return nil, "", errors.New("the gh api graphql output names no repository")
	}
	return resp.Data.Repository, repo, nil
}

func parseNumbers(out []byte, numbers []int) (map[int][]int, error) {
	fields, repo, err := readAliased(out)
	if err != nil {
		return nil, err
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
		raw, ok := fields[fmt.Sprintf("n%d", n)]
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

// Changed returns when each issue in repo last changed.
func (g GH) Changed(ctx context.Context, host, repo string, issues []int) (map[int]time.Time, error) {
	var fields strings.Builder
	for _, n := range issues {
		fmt.Fprintf(&fields, " n%d: issue(number: %d) { %s }", n, n, changeFields)
	}
	out, err := g.Query(ctx, host, repo, repositoryQuery(fields.String()), nil)
	if err != nil {
		return nil, err
	}
	return parseChanged(out, issues)
}

func parseChanged(out []byte, issues []int) (map[int]time.Time, error) {
	var resp struct {
		Data struct {
			Repository map[string]*ChangeTimes `json:"repository"`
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
		changed[n] = c.Changed()
	}
	return changed, nil
}

// MergeTargets finds what each number names in repo. A number that names
// nothing is left out.
func (g GH) MergeTargets(ctx context.Context, host, repo string, numbers []int) (map[int]MergeTarget, error) {
	var fields strings.Builder
	fields.WriteString(" nameWithOwner")
	for _, n := range numbers {
		fmt.Fprintf(&fields, " n%d: issueOrPullRequest(number: %d) { __typename ... on PullRequest { state } ... on Issue { state labels(first: 20) { nodes { name } } closedByPullRequestsReferences(first: 50, includeClosedPrs: false) { nodes { number state repository { nameWithOwner } } } } }", n, n)
	}
	return partial(ctx, g, host, repo, repositoryQuery(fields.String()), func(out []byte) (map[int]MergeTarget, error) {
		return parseMergeTargets(out, numbers)
	})
}

func parseMergeTargets(out []byte, numbers []int) (map[int]MergeTarget, error) {
	fields, repo, err := readAliased(out)
	if err != nil {
		return nil, err
	}
	targets := map[int]MergeTarget{}
	for _, n := range numbers {
		var item *struct {
			Typename string `json:"__typename"`
			State    string `json:"state"`
			Labels   struct {
				Nodes []struct {
					Name string `json:"name"`
				} `json:"nodes"`
			} `json:"labels"`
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
		raw, ok := fields[fmt.Sprintf("n%d", n)]
		if !ok {
			continue
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, fmt.Errorf("reading the gh api graphql output for #%d: %v", n, err)
		}
		switch {
		case item == nil:
		case item.Typename == "PullRequest":
			targets[n] = MergeTarget{IsPR: true, State: item.State}
		case item.Typename == "Issue":
			t := MergeTarget{State: item.State}
			for _, l := range item.Labels.Nodes {
				t.Labels = append(t.Labels, l.Name)
			}
			for _, pr := range item.ClosedBy.Nodes {
				if pr.State == "OPEN" && strings.EqualFold(pr.Repository.NameWithOwner, repo) {
					t.OpenPRs = append(t.OpenPRs, pr.Number)
				}
			}
			targets[n] = t
		}
	}
	return targets, nil
}

// ClosedIssue is an issue that a pull request closes, with its labels.
type ClosedIssue struct {
	Number int
	Title  string
	Labels []string
}

// ClosingIssues asks GitHub for repo's URL and the issues that the pull
// requests prs close. repo is in the HOST/OWNER/NAME form, and host is its
// host. An empty host and repo leave the choice of repository to gh, in the
// current folder.
func (g GH) ClosingIssues(host, repo string, prs []int) (string, []ClosedIssue, error) {
	var fields strings.Builder
	fields.WriteString(" url")
	for _, n := range prs {
		fmt.Fprintf(&fields, " p%d: pullRequest(number: %d) { closingIssuesReferences(first: 50) { nodes { number title labels(first: 20) { nodes { name } } } } }", n, n)
	}
	out, err := g.Query(context.Background(), host, repo, repositoryQuery(fields.String()), nil)
	if err != nil {
		return "", nil, err
	}
	return parseClosingIssues(out)
}

func parseClosingIssues(out []byte) (string, []ClosedIssue, error) {
	type labelNodes struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	}
	type pullRequest struct {
		ClosingIssuesReferences struct {
			Nodes []struct {
				Number int        `json:"number"`
				Title  string     `json:"title"`
				Labels labelNodes `json:"labels"`
			} `json:"nodes"`
		} `json:"closingIssuesReferences"`
	}
	var resp struct {
		Data struct {
			Repository map[string]json.RawMessage `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return "", nil, fmt.Errorf("reading the gh api graphql output: %v", err)
	}
	repo := resp.Data.Repository
	var repoURL string
	if raw, ok := repo["url"]; !ok || json.Unmarshal(raw, &repoURL) != nil || repoURL == "" {
		return "", nil, errors.New("the gh api graphql output names no repository")
	}
	keys := make([]string, 0, len(repo))
	for k := range repo {
		if k != "url" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var issues []ClosedIssue
	for _, k := range keys {
		var pr *pullRequest
		if err := json.Unmarshal(repo[k], &pr); err != nil {
			return "", nil, fmt.Errorf("reading pull request %s: %v", strings.TrimPrefix(k, "p"), err)
		}
		if pr == nil {
			continue
		}
		for _, n := range pr.ClosingIssuesReferences.Nodes {
			is := ClosedIssue{Number: n.Number, Title: n.Title}
			for _, l := range n.Labels.Nodes {
				is.Labels = append(is.Labels, l.Name)
			}
			issues = append(issues, is)
		}
	}
	return repoURL, issues, nil
}

const issueNumbersQuery = `query($owner: String!, $name: String!, $cursor: String) {
  repository(owner: $owner, name: $name) {
    issues(states: [OPEN, CLOSED], first: 100, after: $cursor, orderBy: {field: CREATED_AT, direction: DESC}) {
      pageInfo { hasNextPage endCursor }
      nodes { number }
    }
  }
}`

const pullRequestNumbersQuery = `query($owner: String!, $name: String!, $cursor: String) {
  repository(owner: $owner, name: $name) {
    pullRequests(states: [OPEN, CLOSED, MERGED], first: 100, after: $cursor, orderBy: {field: CREATED_AT, direction: DESC}) {
      pageInfo { hasNextPage endCursor }
      nodes { number }
    }
  }
}`

// IssueNumbers lists, sorted, the numbers of repo's issues, open and closed,
// from first to last. Pull requests share the issues' number sequence, so a
// number in between can name a pull request or nothing. Issues come newest
// first, because a range usually names recent issues. The pages stop at the
// first page whose every number is below first, which relies on numbers
// rising with creation time. An issue transferred from another repository
// can break that order.
func (g GH) IssueNumbers(ctx context.Context, host, repo string, first, last int) ([]int, error) {
	return g.numbers(ctx, host, repo, issueNumbersQuery, "issues", first, last)
}

// PullRequestNumbers lists, sorted, the numbers of repo's pull requests, in
// every state, from first to last. It pages as IssueNumbers does.
func (g GH) PullRequestNumbers(ctx context.Context, host, repo string, first, last int) ([]int, error) {
	return g.numbers(ctx, host, repo, pullRequestNumbersQuery, "pullRequests", first, last)
}

// numbers runs query, whose connection is named field, page by page, and
// lists the numbers from first to last.
func (g GH) numbers(ctx context.Context, host, repo, query, field string, first, last int) ([]int, error) {
	var numbers []int
	cursor := ""
	for {
		var vars map[string]string
		if cursor != "" {
			vars = map[string]string{"cursor": cursor}
		}
		out, err := g.Query(ctx, host, repo, query, vars)
		if err != nil {
			return nil, err
		}
		page, next, err := parsePageNumbers(out, field, first, last)
		if err != nil {
			return nil, err
		}
		numbers = append(numbers, page...)
		if next == "" {
			slices.Sort(numbers)
			return numbers, nil
		}
		cursor = next
	}
}

// parsePageNumbers reads one page of issueNumbersQuery or
// pullRequestNumbersQuery, whose connection is named field. It returns the
// page's numbers from first to last, and the cursor of the next page, which
// is empty when the pages stop.
func parsePageNumbers(out []byte, field string, first, last int) (numbers []int, next string, err error) {
	type connection struct {
		PageInfo struct {
			HasNextPage bool   `json:"hasNextPage"`
			EndCursor   string `json:"endCursor"`
		} `json:"pageInfo"`
		Nodes []struct {
			Number int `json:"number"`
		} `json:"nodes"`
	}
	var resp struct {
		Data struct {
			Repository map[string]connection `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, "", fmt.Errorf("reading the gh api graphql output: %v", err)
	}
	if resp.Data.Repository == nil {
		return nil, "", errors.New("the gh api graphql output names no repository")
	}
	issues := resp.Data.Repository[field]
	belowFirst := len(issues.Nodes) > 0
	for _, n := range issues.Nodes {
		if first <= n.Number && n.Number <= last {
			numbers = append(numbers, n.Number)
		}
		if n.Number >= first {
			belowFirst = false
		}
	}
	if !issues.PageInfo.HasNextPage || belowFirst {
		return numbers, "", nil
	}
	return numbers, issues.PageInfo.EndCursor, nil
}

// Change is one change made to an issue: its kind in plain words, when it
// happened, and the comment, label, issue, pull request or commit that it
// involves.
type Change struct {
	Kind    string
	At      time.Time
	Subject string
}

// referenced reads the issue or pull request that a ReferencedSubject names.
const referenced = `source { __typename ... on Issue { number repository { nameWithOwner } } ... on PullRequest { number repository { nameWithOwner } } }`

// changeSubjects are the fields that name what a timeline item involves, by
// the item's type.
var changeSubjects = map[string]string{
	"LabeledEvent":            `label { name }`,
	"UnlabeledEvent":          `label { name }`,
	"RenamedTitleEvent":       `previousTitle currentTitle`,
	"SubIssueAddedEvent":      `subIssue { number }`,
	"SubIssueRemovedEvent":    `subIssue { number }`,
	"ParentIssueAddedEvent":   `parent { number }`,
	"ParentIssueRemovedEvent": `parent { number }`,
	"BlockedByAddedEvent":     `blockingIssue { number }`,
	"BlockedByRemovedEvent":   `blockingIssue { number }`,
	"BlockingAddedEvent":      `blockedIssue { number }`,
	"BlockingRemovedEvent":    `blockedIssue { number }`,
	"CrossReferencedEvent":    referenced,
	"ConnectedEvent":          referenced,
	"DisconnectedEvent":       referenced,
	"ReferencedEvent":         `commit { abbreviatedOid }`,
}

// changeKinds name a timeline item's type in plain words. A type missing
// here gets the words of its name.
var changeKinds = map[string]string{
	"LabeledEvent":            "label added",
	"UnlabeledEvent":          "label removed",
	"RenamedTitleEvent":       "title changed",
	"SubIssueAddedEvent":      "sub-issue added",
	"SubIssueRemovedEvent":    "sub-issue removed",
	"ParentIssueAddedEvent":   "parent added",
	"ParentIssueRemovedEvent": "parent removed",
	"BlockedByAddedEvent":     "blocker added",
	"BlockedByRemovedEvent":   "blocker removed",
	"BlockingAddedEvent":      "now blocks",
	"BlockingRemovedEvent":    "no longer blocks",
	"CrossReferencedEvent":    "mentioned in",
	"ConnectedEvent":          "linked to",
	"DisconnectedEvent":       "unlinked from",
	"ReferencedEvent":         "mentioned in",
}

// timelineTypeName returns the GraphQL type of a timeline item type, such
// as LabeledEvent for LABELED_EVENT.
func timelineTypeName(itemType string) string {
	var b strings.Builder
	for _, w := range strings.Split(itemType, "_") {
		b.WriteString(w[:1] + strings.ToLower(w[1:]))
	}
	return b.String()
}

// changeKind returns typename in plain words.
func changeKind(typename string) string {
	if k, ok := changeKinds[typename]; ok {
		return k
	}
	var words []string
	start := 0
	name := strings.TrimSuffix(typename, "Event")
	for i := 1; i <= len(name); i++ {
		if i == len(name) || 'A' <= name[i] && name[i] <= 'Z' {
			words = append(words, strings.ToLower(name[start:i]))
			start = i
		}
	}
	return strings.Join(words, " ")
}

// timelineFragments read each timeline item type's time and subject.
func timelineFragments() string {
	var fragments strings.Builder
	for _, t := range strings.Fields(changeItemTypes) {
		name := timelineTypeName(t)
		fmt.Fprintf(&fragments, " ... on %s { createdAt %s }", name, changeSubjects[name])
	}
	return fragments.String()
}

// changesQuery reads issue n's changes at or after since.
func changesQuery(n int, since time.Time) string {
	return repositoryQuery(fmt.Sprintf(` nameWithOwner issue(number: %d) { lastEditedAt comments(last: 100) { nodes { url createdAt lastEditedAt } } timelineItems(since: %q, last: 100, itemTypes: [%s]) { nodes { __typename%s } } }`,
		n, since.UTC().Format(time.RFC3339), changeItemTypes, timelineFragments()))
}

// Changes reads the changes made to issue n in repo at or after since,
// oldest first.
func (g GH) Changes(ctx context.Context, host, repo string, n int, since time.Time) ([]Change, error) {
	out, err := g.Query(ctx, host, repo, changesQuery(n, since), nil)
	if err != nil {
		return nil, err
	}
	return parseChanges(out, since)
}

type numberRef struct {
	Number int `json:"number"`
}

type subjectRef struct {
	Typename   string `json:"__typename"`
	Number     int    `json:"number"`
	Repository struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
}

// timelineNode is one timeline item that timelineFragments reads.
type timelineNode struct {
	Typename      string                 `json:"__typename"`
	CreatedAt     time.Time              `json:"createdAt"`
	Label         *struct{ Name string } `json:"label"`
	PreviousTitle string                 `json:"previousTitle"`
	CurrentTitle  string                 `json:"currentTitle"`
	SubIssue      *numberRef             `json:"subIssue"`
	Parent        *numberRef             `json:"parent"`
	BlockingIssue *numberRef             `json:"blockingIssue"`
	BlockedIssue  *numberRef             `json:"blockedIssue"`
	Source        *subjectRef            `json:"source"`
	Commit        *struct {
		AbbreviatedOid string `json:"abbreviatedOid"`
	} `json:"commit"`
}

// change is the item as a Change, for an issue in repo, as OWNER/NAME.
func (it timelineNode) change(repo string) Change {
	var subject string
	issue := func(ref *numberRef) {
		if ref != nil {
			subject = fmt.Sprintf("#%d", ref.Number)
		}
	}
	issue(it.SubIssue)
	issue(it.Parent)
	issue(it.BlockingIssue)
	issue(it.BlockedIssue)
	switch {
	case it.Label != nil:
		subject = it.Label.Name
	case it.Typename == "RenamedTitleEvent":
		subject = fmt.Sprintf("%q to %q", it.PreviousTitle, it.CurrentTitle)
	case it.Source != nil:
		kind := "issue"
		if it.Source.Typename == "PullRequest" {
			kind = "pull request"
		}
		subject = fmt.Sprintf("%s #%d", kind, it.Source.Number)
		if !strings.EqualFold(it.Source.Repository.NameWithOwner, repo) {
			subject = fmt.Sprintf("%s %s#%d", kind, it.Source.Repository.NameWithOwner, it.Source.Number)
		}
	case it.Commit != nil:
		subject = "commit " + it.Commit.AbbreviatedOid
	}
	return Change{Kind: changeKind(it.Typename), At: it.CreatedAt, Subject: subject}
}

func parseChanges(out []byte, since time.Time) ([]Change, error) {
	var resp struct {
		Data struct {
			Repository *struct {
				NameWithOwner string `json:"nameWithOwner"`
				Issue         *struct {
					LastEditedAt *time.Time `json:"lastEditedAt"`
					Comments     struct {
						Nodes []struct {
							URL          string     `json:"url"`
							CreatedAt    time.Time  `json:"createdAt"`
							LastEditedAt *time.Time `json:"lastEditedAt"`
						} `json:"nodes"`
					} `json:"comments"`
					Timeline struct {
						Nodes []timelineNode `json:"nodes"`
					} `json:"timelineItems"`
				} `json:"issue"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("reading the gh api graphql output: %v", err)
	}
	r := resp.Data.Repository
	if r == nil || r.Issue == nil {
		return nil, errors.New("the gh api graphql output lacks the issue")
	}
	var changes []Change
	add := func(kind string, at *time.Time, subject string) {
		if at != nil && !at.Before(since) {
			changes = append(changes, Change{Kind: kind, At: *at, Subject: subject})
		}
	}
	add("body edited", r.Issue.LastEditedAt, "")
	for _, c := range r.Issue.Comments.Nodes {
		add("comment added", &c.CreatedAt, c.URL)
		add("comment edited", c.LastEditedAt, c.URL)
	}
	for _, it := range r.Issue.Timeline.Nodes {
		c := it.change(r.NameWithOwner)
		add(c.Kind, &c.At, c.Subject)
	}
	sort.SliceStable(changes, func(i, j int) bool { return changes[i].At.Before(changes[j].At) })
	return changes, nil
}
