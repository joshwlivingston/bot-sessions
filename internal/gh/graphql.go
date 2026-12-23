package gh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// repositoryQuery wraps fields in a query on the repository that $owner and
// $name name.
func repositoryQuery(fields string) string {
	return `query($owner: String!, $name: String!) { repository(owner: $owner, name: $name) {` + fields + ` } }`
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
