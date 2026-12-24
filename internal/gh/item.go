package gh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Item is one issue or pull request with every field that bot-sessions
// reads from GitHub, as the local copy keeps it.
type Item struct {
	Number int
	// ID is the numeric id that GitHub's REST API names the item by, such as
	// the issue_id of a blocker. It is "" when the copy saved none.
	ID   string
	IsPR bool
	// State is OPEN, CLOSED or MERGED.
	State  string
	Title  string
	Body   string
	Labels []string
	// LastEditedAt is when the body was last edited.
	LastEditedAt *time.Time
	// TimelineUpdatedAt is the updatedAt of the timeline that
	// changeItemTypes filters, as ChangeTimes reads it.
	TimelineUpdatedAt *time.Time
	Parent            *IssueRef
	BlockedBy         []IssueRef
	SubIssues         []IssueRef
	// Closes lists the issues that a pull request closes.
	Closes   []IssueRef
	Comments []ItemComment
	// Changes are the issue's timeline events, oldest first. Body edits and
	// comments come from LastEditedAt and Comments.
	Changes []Change
	// Head is a pull request's head, with its CI checks.
	Head Head
	// Author is the author's login, or "" for a deleted account.
	Author    string
	URL       string
	CreatedAt time.Time
	UpdatedAt time.Time
	// Milestone is the milestone's title, or "" without one.
	Milestone string
	// CommentCount counts every comment, and can pass len(Comments).
	CommentCount int
	Assignees    []string
	// Projects lists each project that holds the item, with its status.
	Projects []Project
	// The fields below are a pull request's.
	IsDraft   bool
	Additions int
	Deletions int
	// AutoMerge is nil while auto-merge is off.
	AutoMerge *AutoMerge
	// ReviewRequests lists the login of each requested user, or the slug
	// of each requested team, as ORG/SLUG.
	ReviewRequests []string
	// Reviews lists the pull request's reviews, oldest first.
	Reviews []Review
}

// Project is a project that holds an item, with the item's status there.
type Project struct {
	Title  string `json:"title"`
	Status string `json:"status"`
}

// AutoMerge is a pull request's auto-merge request.
type AutoMerge struct {
	EnabledBy string `json:"enabledBy"`
	// Method is MERGE, SQUASH or REBASE.
	Method string `json:"method"`
}

// Review is one review of a pull request.
type Review struct {
	Author string `json:"author"`
	// State is APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED or PENDING.
	State string `json:"state"`
}

// ItemComment is one comment on an issue or pull request.
type ItemComment struct {
	Author       string
	Body         string
	URL          string
	CreatedAt    time.Time
	LastEditedAt *time.Time
}

// Ref names an issue in repo, as OWNER/NAME, in state.
func Ref(repo string, number int, state string) IssueRef {
	r := IssueRef{Number: number, State: state}
	r.Repository.NameWithOwner = repo
	return r
}

// itemCommon are the fields that issues and pull requests share, with the
// fields that gh issue view and gh pr view print. Labels come in the order
// that gh's own query reads them.
const itemCommon = `number fullDatabaseId state title body lastEditedAt author { login } url createdAt updatedAt milestone { title }
labels(first: 100) { nodes { name } }
assignees(first: 100) { nodes { login } }
projectItems(first: 100) { nodes { project { title } status: fieldValueByName(name: "Status") { ... on ProjectV2ItemFieldSingleSelectValue { name } } } }
comments(last: 100) { totalCount nodes { author { login } body url createdAt lastEditedAt } }`

// issueFields read an Item from an issue.
var issueFields = itemCommon + `
timelineItems(last: 100, itemTypes: [` + changeItemTypes + `]) { updatedAt nodes { __typename` + timelineFragments() + ` } }
parent { ` + refFields + ` }
blockedBy(first: 50) { nodes { ` + refFields + ` } }
subIssues(first: 100) { nodes { ` + refFields + ` } }`

// issueFragment and prFragment name the fields once, so that a query of
// ItemPage items stays short enough for a command line.
var (
	issueFragment = " fragment IssueItem on Issue { " + issueFields + " }"
	prFragment    = " fragment PullRequestItem on PullRequest { " + prFields + " }"
)

// prFields read an Item from a pull request, with the check fields that gh
// pr view --json statusCheckRollup reads.
const prFields = itemCommon + `
headRefName headRefOid headRepositoryOwner { login } headRepository { name } baseRefName mergeable
isDraft additions deletions autoMergeRequest { mergeMethod enabledBy { login } }
reviewRequests(first: 100) { nodes { requestedReviewer { __typename ... on User { login } ... on Team { organization { login } slug } } } }
reviews(first: 100) { nodes { author { login } state } }
closingIssuesReferences(first: 50) { nodes { ` + refFields + ` } }
commits(last: 1) { nodes { commit { statusCheckRollup { contexts(first: 100) { nodes { __typename
  ... on CheckRun { name startedAt completedAt status conclusion detailsUrl checkSuite { workflowRun { event workflow { name } } } }
  ... on StatusContext { context state targetUrl description } } } } } } }`

// login is a GraphQL actor, which is null for a deleted account.
type login *struct {
	Login string `json:"login"`
}

func loginOf(l login) string {
	if l == nil {
		return ""
	}
	return l.Login
}

// itemNode is one issue or pull request that issueFields or prFields read.
type itemNode struct {
	Typename     string     `json:"__typename"`
	Number       int        `json:"number"`
	ID           string     `json:"fullDatabaseId"`
	State        string     `json:"state"`
	Title        string     `json:"title"`
	Body         string     `json:"body"`
	LastEditedAt *time.Time `json:"lastEditedAt"`
	Author       login      `json:"author"`
	URL          string     `json:"url"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
	Milestone    *struct {
		Title string `json:"title"`
	} `json:"milestone"`
	Labels struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"labels"`
	Assignees struct {
		Nodes []struct {
			Login string `json:"login"`
		} `json:"nodes"`
	} `json:"assignees"`
	ProjectItems struct {
		Nodes []struct {
			Project struct {
				Title string `json:"title"`
			} `json:"project"`
			Status *struct {
				Name string `json:"name"`
			} `json:"status"`
		} `json:"nodes"`
	} `json:"projectItems"`
	Comments struct {
		TotalCount int `json:"totalCount"`
		Nodes      []struct {
			Author *struct {
				Login string `json:"login"`
			} `json:"author"`
			Body         string     `json:"body"`
			URL          string     `json:"url"`
			CreatedAt    time.Time  `json:"createdAt"`
			LastEditedAt *time.Time `json:"lastEditedAt"`
		} `json:"nodes"`
	} `json:"comments"`
	Timeline struct {
		UpdatedAt *time.Time     `json:"updatedAt"`
		Nodes     []timelineNode `json:"nodes"`
	} `json:"timelineItems"`
	Parent      *IssueRef `json:"parent"`
	BlockedBy   RefList   `json:"blockedBy"`
	SubIssues   RefList   `json:"subIssues"`
	HeadRefName string    `json:"headRefName"`
	HeadRefOid  string    `json:"headRefOid"`
	HeadOwner   *struct {
		Login string `json:"login"`
	} `json:"headRepositoryOwner"`
	HeadRepo *struct {
		Name string `json:"name"`
	} `json:"headRepository"`
	BaseRefName string `json:"baseRefName"`
	Mergeable   string `json:"mergeable"`
	IsDraft     bool   `json:"isDraft"`
	Additions   int    `json:"additions"`
	Deletions   int    `json:"deletions"`
	AutoMerge   *struct {
		MergeMethod string `json:"mergeMethod"`
		EnabledBy   login  `json:"enabledBy"`
	} `json:"autoMergeRequest"`
	ReviewRequests struct {
		Nodes []struct {
			Reviewer *struct {
				Typename     string `json:"__typename"`
				Login        string `json:"login"`
				Slug         string `json:"slug"`
				Organization *struct {
					Login string `json:"login"`
				} `json:"organization"`
			} `json:"requestedReviewer"`
		} `json:"nodes"`
	} `json:"reviewRequests"`
	Reviews struct {
		Nodes []struct {
			Author login  `json:"author"`
			State  string `json:"state"`
		} `json:"nodes"`
	} `json:"reviews"`
	Closing RefList `json:"closingIssuesReferences"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				Rollup *struct {
					Contexts struct {
						Nodes []struct {
							Typename    string `json:"__typename"`
							Name        string `json:"name"`
							StartedAt   string `json:"startedAt"`
							CompletedAt string `json:"completedAt"`
							Status      string `json:"status"`
							Conclusion  string `json:"conclusion"`
							DetailsURL  string `json:"detailsUrl"`
							CheckSuite  *struct {
								WorkflowRun *struct {
									Event    string `json:"event"`
									Workflow struct {
										Name string `json:"name"`
									} `json:"workflow"`
								} `json:"workflowRun"`
							} `json:"checkSuite"`
							Context     string `json:"context"`
							State       string `json:"state"`
							TargetURL   string `json:"targetUrl"`
							Description string `json:"description"`
						} `json:"nodes"`
					} `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

// item is the node as an Item, in repo, as OWNER/NAME.
func (n itemNode) item(repo string) Item {
	it := Item{Number: n.Number, ID: n.ID, IsPR: n.Typename == "PullRequest", State: n.State, Title: n.Title, Body: n.Body,
		LastEditedAt: n.LastEditedAt, TimelineUpdatedAt: n.Timeline.UpdatedAt, Parent: n.Parent,
		BlockedBy: n.BlockedBy.Nodes, SubIssues: n.SubIssues.Nodes, Closes: n.Closing.Nodes,
		Author: loginOf(n.Author), URL: n.URL, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt, CommentCount: n.Comments.TotalCount}
	if n.Milestone != nil {
		it.Milestone = n.Milestone.Title
	}
	for _, l := range n.Labels.Nodes {
		it.Labels = append(it.Labels, l.Name)
	}
	for _, a := range n.Assignees.Nodes {
		it.Assignees = append(it.Assignees, a.Login)
	}
	for _, p := range n.ProjectItems.Nodes {
		pr := Project{Title: p.Project.Title}
		if p.Status != nil {
			pr.Status = p.Status.Name
		}
		it.Projects = append(it.Projects, pr)
	}
	for _, c := range n.Comments.Nodes {
		ic := ItemComment{Body: c.Body, URL: c.URL, CreatedAt: c.CreatedAt, LastEditedAt: c.LastEditedAt}
		if c.Author != nil {
			ic.Author = c.Author.Login
		}
		it.Comments = append(it.Comments, ic)
	}
	for _, t := range n.Timeline.Nodes {
		it.Changes = append(it.Changes, t.change(repo))
	}
	if !it.IsPR {
		return it
	}
	it.IsDraft, it.Additions, it.Deletions = n.IsDraft, n.Additions, n.Deletions
	if n.AutoMerge != nil {
		it.AutoMerge = &AutoMerge{EnabledBy: loginOf(n.AutoMerge.EnabledBy), Method: n.AutoMerge.MergeMethod}
	}
	for _, r := range n.ReviewRequests.Nodes {
		switch {
		case r.Reviewer == nil:
		case r.Reviewer.Typename == "Team" && r.Reviewer.Organization != nil:
			it.ReviewRequests = append(it.ReviewRequests, r.Reviewer.Organization.Login+"/"+r.Reviewer.Slug)
		default:
			it.ReviewRequests = append(it.ReviewRequests, r.Reviewer.Login)
		}
	}
	for _, r := range n.Reviews.Nodes {
		it.Reviews = append(it.Reviews, Review{Author: loginOf(r.Author), State: r.State})
	}
	h := Head{Branch: n.HeadRefName, SHA: n.HeadRefOid, Base: n.BaseRefName, Mergeable: n.Mergeable}
	if n.HeadOwner != nil && n.HeadRepo != nil {
		h.Repo = n.HeadOwner.Login + "/" + n.HeadRepo.Name
	}
	for _, cm := range n.Commits.Nodes {
		if cm.Commit.Rollup == nil {
			continue
		}
		for _, c := range cm.Commit.Rollup.Contexts.Nodes {
			if c.Typename == "StatusContext" {
				h.Checks = append(h.Checks, Check{Name: c.Context, State: c.State, URL: c.TargetURL, Description: c.Description})
				continue
			}
			check := Check{Name: c.Name, StartedAt: c.StartedAt, CompletedAt: c.CompletedAt, Status: c.Status, Conclusion: c.Conclusion, URL: c.DetailsURL}
			if c.CheckSuite != nil && c.CheckSuite.WorkflowRun != nil {
				check.Workflow = c.CheckSuite.WorkflowRun.Workflow.Name
				check.Event = c.CheckSuite.WorkflowRun.Event
			}
			h.Checks = append(h.Checks, check)
		}
	}
	it.Head = h
	return it
}

// ItemPage is how many items one query reads.
const ItemPage = 50

// Items reads each of the numbers in repo, ItemPage to a query. gone lists
// the numbers that name nothing.
func (g GH) Items(ctx context.Context, host, repo string, numbers []int) (items []Item, gone []int, err error) {
	for chunk := range slices.Chunk(numbers, ItemPage) {
		var fields strings.Builder
		fields.WriteString(" nameWithOwner")
		for _, n := range chunk {
			fmt.Fprintf(&fields, " n%d: issueOrPullRequest(number: %d) { __typename ...IssueItem ...PullRequestItem }", n, n)
		}
		out, qerr := g.Query(ctx, host, repo, repositoryQuery(fields.String())+issueFragment+prFragment, nil)
		if errors.Is(qerr, ErrNotInstalled) {
			return nil, nil, qerr
		}
		page, pageGone, perr := parseItems(out, chunk)
		if perr != nil {
			if qerr != nil {
				return nil, nil, qerr
			}
			return nil, nil, perr
		}
		items, gone = append(items, page...), append(gone, pageGone...)
	}
	return items, gone, nil
}

func parseItems(out []byte, numbers []int) (items []Item, gone []int, err error) {
	fields, repo, err := readAliased(out)
	if err != nil {
		return nil, nil, err
	}
	for _, n := range numbers {
		var node *itemNode
		if raw, ok := fields[fmt.Sprintf("n%d", n)]; ok {
			if err := json.Unmarshal(raw, &node); err != nil {
				return nil, nil, fmt.Errorf("reading the gh api graphql output for #%d: %v", n, err)
			}
		}
		if node == nil {
			gone = append(gone, n)
			continue
		}
		items = append(items, node.item(repo))
	}
	return items, gone, nil
}

// AllItems reads every issue and pull request in repo, open and closed,
// ItemPage to a query.
func (g GH) AllItems(ctx context.Context, host, repo string) ([]Item, error) {
	var items []Item
	for _, conn := range []struct{ field, fragment, name string }{{"issues", issueFragment, "IssueItem"}, {"pullRequests", prFragment, "PullRequestItem"}} {
		query := fmt.Sprintf(`query($owner: String!, $name: String!, $cursor: String) { repository(owner: $owner, name: $name) { nameWithOwner
  %s(first: %d, after: $cursor, orderBy: {field: CREATED_AT, direction: ASC}) { pageInfo { hasNextPage endCursor } nodes { __typename ...%s } } } }`, conn.field, ItemPage, conn.name) + conn.fragment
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
			page, next, err := parseItemPage(out, conn.field)
			if err != nil {
				return nil, err
			}
			items = append(items, page...)
			if next == "" {
				break
			}
			cursor = next
		}
	}
	return items, nil
}

func parseItemPage(out []byte, field string) (items []Item, next string, err error) {
	var resp struct {
		Data struct {
			Repository map[string]json.RawMessage `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, "", fmt.Errorf("reading the gh api graphql output: %v", err)
	}
	var repo string
	if raw, ok := resp.Data.Repository["nameWithOwner"]; !ok || json.Unmarshal(raw, &repo) != nil || repo == "" {
		return nil, "", errors.New("the gh api graphql output names no repository")
	}
	var conn struct {
		PageInfo struct {
			HasNextPage bool   `json:"hasNextPage"`
			EndCursor   string `json:"endCursor"`
		} `json:"pageInfo"`
		Nodes []itemNode `json:"nodes"`
	}
	if err := json.Unmarshal(resp.Data.Repository[field], &conn); err != nil {
		return nil, "", fmt.Errorf("reading the gh api graphql output: %v", err)
	}
	for _, n := range conn.Nodes {
		items = append(items, n.item(repo))
	}
	if conn.PageInfo.HasNextPage {
		next = conn.PageInfo.EndCursor
	}
	return items, next, nil
}
