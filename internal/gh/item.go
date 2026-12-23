package gh

import "time"

// Item is one issue or pull request with every field that bot-sessions
// reads from GitHub, as the local copy keeps it.
type Item struct {
	Number int
	IsPR   bool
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
