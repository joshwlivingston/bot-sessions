package ghcopy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
)

// Item is one issue or pull request as the copy saves it.
type Item = gh.Item

// snap reads one snapshot of the copy: a read transaction sees no write
// that commits after its first read.
type snap struct{ tx *sql.Tx }

// view runs f on one snapshot.
func view[T any](d *DB, f func(s snap) (T, error)) (T, error) {
	// The driver starts a read-only transaction deferred, despite
	// _txlock=immediate, so a read waits on no writer.
	tx, err := d.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return *new(T), err
	}
	defer func() { _ = tx.Rollback() }()
	return f(snap{tx})
}

// Item reads item n of r, with its references, comments, changes and
// checks. ok is false when the copy lacks n.
func (d *DB) Item(r Repo, n int) (Item, bool, error) {
	type found struct {
		it Item
		ok bool
	}
	f, err := view(d, func(s snap) (found, error) {
		it, ok, err := s.item(r, n)
		return found{it, ok}, err
	})
	return f.it, f.ok, err
}

// Ref is an issue that an item names.
type Ref = gh.IssueRef

// need fails with ErrMissing when no refresh has filled r.
func (s snap) need(r Repo) error {
	var refreshed string
	err := s.tx.QueryRow("SELECT refreshed FROM repos WHERE host = ? AND repo = ?", r.Host, r.Name).Scan(&refreshed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if refreshed == "" {
		return fmt.Errorf("%w %s", ErrMissing, r)
	}
	return nil
}

func (s snap) item(r Repo, n int) (it Item, ok bool, err error) {
	var labels, lastEdited, timeline, created, updated, assignees, autoMerge, requests, reviews string
	h := &it.Head
	err = s.tx.QueryRow(`SELECT id, is_pr, state, title, body, labels, last_edited, timeline_updated, head_ref, head_repo, head_sha, base, mergeable,
		author, url, created, updated, milestone, comment_count, assignees, is_draft, additions, deletions, auto_merge, review_requests, reviews
		FROM items WHERE host = ? AND repo = ? AND number = ?`, r.Host, r.Name, n).
		Scan(&it.ID, &it.IsPR, &it.State, &it.Title, &it.Body, &labels, &lastEdited, &timeline, &h.Branch, &h.Repo, &h.SHA, &h.Base, &h.Mergeable,
			&it.Author, &it.URL, &created, &updated, &it.Milestone, &it.CommentCount, &assignees, &it.IsDraft, &it.Additions, &it.Deletions, &autoMerge, &requests, &reviews)
	if errors.Is(err, sql.ErrNoRows) {
		return Item{}, false, nil
	}
	if err != nil {
		return Item{}, false, err
	}
	it.Number = n
	if it.Labels, err = unmarshalLabels(labels); err != nil {
		return Item{}, false, err
	}
	for _, f := range []struct {
		from string
		to   any
	}{{assignees, &it.Assignees}, {requests, &it.ReviewRequests}, {reviews, &it.Reviews}} {
		if err := unmarshalList(f.from, f.to); err != nil {
			return Item{}, false, err
		}
	}
	if autoMerge != "" {
		it.AutoMerge = &gh.AutoMerge{}
		if err := json.Unmarshal([]byte(autoMerge), it.AutoMerge); err != nil {
			return Item{}, false, err
		}
	}
	it.LastEditedAt, it.TimelineUpdatedAt = timePtr(lastEdited), timePtr(timeline)
	it.CreatedAt, it.UpdatedAt = parseTime(created), parseTime(updated)
	if err := s.readRefs(r, &it); err != nil {
		return Item{}, false, err
	}
	if err := s.readComments(r, &it); err != nil {
		return Item{}, false, err
	}
	if err := s.readChanges(r, &it); err != nil {
		return Item{}, false, err
	}
	if err := s.readChecks(r, &it); err != nil {
		return Item{}, false, err
	}
	return it, true, nil
}

// readRefs reads it's references. A referenced issue's own row, in any
// repository, gives its state, so a blocker that closed shows as closed
// before the issues that it blocks are read again.
func (s snap) readRefs(r Repo, it *Item) error {
	rows, err := s.tx.Query(`SELECT f.kind, f.ref_repo, f.ref_number, COALESCE(t.state, f.ref_state)
		FROM refs f LEFT JOIN items t ON t.host = f.host AND t.repo = f.ref_repo AND t.number = f.ref_number
		WHERE f.host = ? AND f.repo = ? AND f.number = ? ORDER BY f.kind, f.position`, r.Host, r.Name, it.Number)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, repo, state string
		var n int
		if err := rows.Scan(&kind, &repo, &n, &state); err != nil {
			return err
		}
		addRef(it, kind, gh.Ref(repo, n, state))
	}
	return rows.Err()
}

// addRef adds ref to it under kind.
func addRef(it *Item, kind string, ref gh.IssueRef) {
	switch kind {
	case "parent":
		it.Parent = &ref
	case "blocked_by":
		it.BlockedBy = append(it.BlockedBy, ref)
	case "sub_issue":
		it.SubIssues = append(it.SubIssues, ref)
	case "closes":
		it.Closes = append(it.Closes, ref)
	}
}

func (s snap) readComments(r Repo, it *Item) error {
	rows, err := s.tx.Query("SELECT author, body, url, created, last_edited FROM comments WHERE host = ? AND repo = ? AND number = ? ORDER BY position", r.Host, r.Name, it.Number)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var c gh.ItemComment
		var created, edited string
		if err := rows.Scan(&c.Author, &c.Body, &c.URL, &created, &edited); err != nil {
			return err
		}
		c.CreatedAt, c.LastEditedAt = parseTime(created), timePtr(edited)
		it.Comments = append(it.Comments, c)
	}
	return rows.Err()
}

func (s snap) readChanges(r Repo, it *Item) error {
	rows, err := s.tx.Query("SELECT kind, at, subject FROM changes WHERE host = ? AND repo = ? AND number = ? ORDER BY position", r.Host, r.Name, it.Number)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var c gh.Change
		var at string
		if err := rows.Scan(&c.Kind, &at, &c.Subject); err != nil {
			return err
		}
		c.At = parseTime(at)
		it.Changes = append(it.Changes, c)
	}
	return rows.Err()
}

func (s snap) readChecks(r Repo, it *Item) error {
	rows, err := s.tx.Query("SELECT name, workflow, event, started_at, completed_at, status, conclusion, state, url, description FROM checks WHERE host = ? AND repo = ? AND number = ? ORDER BY position", r.Host, r.Name, it.Number)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var c gh.Check
		if err := rows.Scan(&c.Name, &c.Workflow, &c.Event, &c.StartedAt, &c.CompletedAt, &c.Status, &c.Conclusion, &c.State, &c.URL, &c.Description); err != nil {
			return err
		}
		it.Head.Checks = append(it.Head.Checks, c)
	}
	return rows.Err()
}

// numbers lists r's numbers that cond selects, sorted. cond is a condition
// on the items table, and args fill its placeholders.
func (s snap) numbers(r Repo, cond string, args ...any) ([]int, error) {
	rows, err := s.tx.Query("SELECT number FROM items WHERE host = ? AND repo = ? AND ("+cond+") ORDER BY number", append([]any{r.Host, r.Name}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var numbers []int
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		numbers = append(numbers, n)
	}
	return numbers, rows.Err()
}

// items reads each of the numbers that the copy holds, in the order of
// numbers.
func (s snap) items(r Repo, numbers []int) ([]Item, error) {
	var items []Item
	for _, n := range numbers {
		it, ok, err := s.item(r, n)
		if err != nil {
			return nil, err
		}
		if ok {
			items = append(items, it)
		}
	}
	return items, nil
}

// openWork reads r's open items with three queries, one for each table,
// instead of several queries for each item. A clone with many open issues
// would otherwise wait on hundreds of queries before status prints.
func (s snap) openWork(r Repo) (gh.Repo, error) {
	if err := s.need(r); err != nil {
		return gh.Repo{}, err
	}
	items, err := s.openItems(r)
	if err != nil {
		return gh.Repo{}, err
	}
	repo := gh.Repo{Name: r.Name}
	for _, it := range items {
		if it.IsPR {
			repo.PRs = append(repo.PRs, gh.PR{Number: it.Number, ClosingIssuesReferences: gh.RefList{Nodes: it.Closes}})
			continue
		}
		repo.Issues = append(repo.Issues, workIssue(it))
	}
	return repo, nil
}

// workIssue is it as OpenWork returns an open issue.
func workIssue(it Item) gh.Issue {
	is := issue(it)
	is.Parent = it.Parent
	is.BlockedBy.Nodes = it.BlockedBy
	is.SubIssues.Nodes = it.SubIssues
	is.LastEditedAt = it.LastEditedAt
	is.Timeline.UpdatedAt = it.TimelineUpdatedAt
	for _, c := range it.Comments {
		is.Comments.Nodes = append(is.Comments.Nodes, gh.CommentTimes{CreatedAt: c.CreatedAt, LastEditedAt: c.LastEditedAt})
	}
	return is
}

// openItems reads r's open items by number, with the fields that workIssue
// and OpenWork's pull requests use: references and the times of comments.
func (s snap) openItems(r Repo) ([]Item, error) {
	rows, err := s.tx.Query(`SELECT number, is_pr, title, labels, last_edited, timeline_updated
		FROM items WHERE host = ? AND repo = ? AND state = 'OPEN' ORDER BY number`, r.Host, r.Name)
	if err != nil {
		return nil, err
	}
	var items []Item
	for rows.Next() {
		it := Item{State: "OPEN"}
		var labels, lastEdited, timeline string
		if err := rows.Scan(&it.Number, &it.IsPR, &it.Title, &labels, &lastEdited, &timeline); err != nil {
			rows.Close()
			return nil, err
		}
		if it.Labels, err = unmarshalLabels(labels); err != nil {
			rows.Close()
			return nil, err
		}
		it.LastEditedAt, it.TimelineUpdatedAt = timePtr(lastEdited), timePtr(timeline)
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	byNumber := map[int]*Item{}
	for i := range items {
		byNumber[items[i].Number] = &items[i]
	}
	rows, err = s.tx.Query(`SELECT f.number, f.kind, f.ref_repo, f.ref_number, COALESCE(t.state, f.ref_state)
		FROM refs f JOIN items i ON i.host = f.host AND i.repo = f.repo AND i.number = f.number
		LEFT JOIN items t ON t.host = f.host AND t.repo = f.ref_repo AND t.number = f.ref_number
		WHERE f.host = ? AND f.repo = ? AND i.state = 'OPEN' ORDER BY f.number, f.kind, f.position`, r.Host, r.Name)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var kind, repo, state string
		var number, n int
		if err := rows.Scan(&number, &kind, &repo, &n, &state); err != nil {
			rows.Close()
			return nil, err
		}
		if it := byNumber[number]; it != nil {
			addRef(it, kind, gh.Ref(repo, n, state))
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = s.tx.Query(`SELECT c.number, c.created, c.last_edited
		FROM comments c JOIN items i ON i.host = c.host AND i.repo = c.repo AND i.number = c.number
		WHERE c.host = ? AND c.repo = ? AND i.state = 'OPEN' ORDER BY c.number, c.position`, r.Host, r.Name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var number int
		var created, edited string
		if err := rows.Scan(&number, &created, &edited); err != nil {
			return nil, err
		}
		if it := byNumber[number]; it != nil {
			it.Comments = append(it.Comments, gh.ItemComment{CreatedAt: parseTime(created), LastEditedAt: timePtr(edited)})
		}
	}
	return items, rows.Err()
}

// issue is it's number, title and labels as a gh.Issue, with the labels in
// name order.
func issue(it Item) gh.Issue {
	is := gh.Issue{Number: it.Number, Title: it.Title}
	for _, l := range SortedLabels(it.Labels) {
		is.Labels.Nodes = append(is.Labels.Nodes, struct {
			Name string `json:"name"`
		}{l})
	}
	return is
}

func (s snap) closedIssues(r Repo, numbers []int) ([]gh.Issue, error) {
	if err := s.need(r); err != nil {
		return nil, err
	}
	items, err := s.items(r, numbers)
	if err != nil {
		return nil, err
	}
	var closed []gh.Issue
	for _, it := range items {
		if !it.IsPR && it.State == "CLOSED" {
			closed = append(closed, issue(it))
		}
	}
	return closed, nil
}

func (s snap) issueStates(r Repo, numbers []int) (map[int]string, error) {
	if err := s.need(r); err != nil {
		return nil, err
	}
	states := map[int]string{}
	for _, n := range numbers {
		var isPR bool
		var state string
		err := s.tx.QueryRow("SELECT is_pr, state FROM items WHERE host = ? AND repo = ? AND number = ?", r.Host, r.Name, n).Scan(&isPR, &state)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !isPR {
			states[n] = state
		}
	}
	return states, nil
}

func (s snap) mergeTargets(r Repo, numbers []int) (map[int]gh.MergeTarget, error) {
	if err := s.need(r); err != nil {
		return nil, err
	}
	items, err := s.items(r, numbers)
	if err != nil {
		return nil, err
	}
	targets := map[int]gh.MergeTarget{}
	for _, it := range items {
		if it.IsPR {
			targets[it.Number] = gh.MergeTarget{IsPR: true, State: it.State}
			continue
		}
		t := gh.MergeTarget{State: it.State, Labels: it.Labels}
		if t.OpenPRs, err = s.openClosers(r, it.Number); err != nil {
			return nil, err
		}
		targets[it.Number] = t
	}
	return targets, nil
}

// openClosers lists the open pull requests in r that close issue n of r.
func (s snap) openClosers(r Repo, n int) ([]int, error) {
	return s.numbers(r, `is_pr = 1 AND state = 'OPEN' AND EXISTS (SELECT 1 FROM refs f
		WHERE f.host = items.host AND f.repo = items.repo AND f.number = items.number AND f.kind = 'closes' AND f.ref_repo = ? AND f.ref_number = ?)`, r.Name, n)
}

func (s snap) pullRequestClosings(r Repo, numbers []int) (map[int][]int, error) {
	items, err := s.items(r, numbers)
	if err != nil {
		return nil, err
	}
	prs := map[int][]int{}
	for _, it := range items {
		if it.IsPR {
			prs[it.Number] = closesIn(it, r.Name)
		}
	}
	return prs, nil
}

// closesIn lists the issues in repo that pull request it closes.
func closesIn(it Item, repo string) []int {
	closes := []int{}
	for _, c := range it.Closes {
		if strings.EqualFold(c.Repository.NameWithOwner, repo) {
			closes = append(closes, c.Number)
		}
	}
	return closes
}

// lacks is the error for number n that the copy of r lacks.
func lacks(r Repo, n int) error {
	return fmt.Errorf("the local copy of %s lacks #%d", r, n)
}

func (s snap) changed(r Repo, issues []int) (map[int]time.Time, error) {
	if err := s.need(r); err != nil {
		return nil, err
	}
	changed := map[int]time.Time{}
	for _, n := range issues {
		it, ok, err := s.item(r, n)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, lacks(r, n)
		}
		var c gh.ChangeTimes
		c.LastEditedAt = it.LastEditedAt
		c.Timeline.UpdatedAt = it.TimelineUpdatedAt
		for _, cm := range it.Comments {
			c.Comments.Nodes = append(c.Comments.Nodes, gh.CommentTimes{CreatedAt: cm.CreatedAt, LastEditedAt: cm.LastEditedAt})
		}
		changed[n] = c.Changed()
	}
	return changed, nil
}

func (s snap) changes(r Repo, n int, since time.Time) ([]gh.Change, error) {
	if err := s.need(r); err != nil {
		return nil, err
	}
	it, ok, err := s.item(r, n)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, lacks(r, n)
	}
	var changes []gh.Change
	add := func(kind string, at *time.Time, subject string) {
		if at != nil && !at.Before(since) {
			changes = append(changes, gh.Change{Kind: kind, At: *at, Subject: subject})
		}
	}
	add("body edited", it.LastEditedAt, "")
	for _, c := range it.Comments {
		add("comment added", &c.CreatedAt, c.URL)
		add("comment edited", c.LastEditedAt, c.URL)
	}
	for _, c := range it.Changes {
		add(c.Kind, &c.At, c.Subject)
	}
	sort.SliceStable(changes, func(i, j int) bool { return changes[i].At.Before(changes[j].At) })
	return changes, nil
}

func (s snap) issueThreads(r Repo, issues []int) ([]gh.IssueThread, error) {
	if err := s.need(r); err != nil {
		return nil, err
	}
	var threads []gh.IssueThread
	for _, n := range issues {
		it, ok, err := s.item(r, n)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, lacks(r, n)
		}
		t := gh.IssueThread{Number: n, Title: it.Title, Body: it.Body}
		for _, c := range it.Comments {
			var cm gh.Comment
			cm.Author.Login, cm.Body = c.Author, c.Body
			t.Comments = append(t.Comments, cm)
		}
		threads = append(threads, t)
	}
	return threads, nil
}

func (s snap) branchPRs(r Repo, branch, headOwner string) ([]gh.BranchPR, error) {
	if err := s.need(r); err != nil {
		return nil, err
	}
	numbers, err := s.numbers(r, "is_pr = 1 AND state = 'OPEN' AND head_ref = ?", branch)
	if err != nil {
		return nil, err
	}
	items, err := s.items(r, numbers)
	if err != nil {
		return nil, err
	}
	var prs []gh.BranchPR
	for _, it := range slices.Backward(items) {
		owner, _, _ := strings.Cut(it.Head.Repo, "/")
		if !strings.EqualFold(owner, headOwner) {
			continue
		}
		pr := gh.BranchPR{Number: it.Number, Title: it.Title, Body: it.Body}
		if closes := closesIn(it, r.Name); len(closes) > 0 {
			pr.Issues = closes
		}
		prs = append(prs, pr)
	}
	return prs, nil
}

func (s snap) mergedPR(r Repo, branch string) (bool, error) {
	if err := s.need(r); err != nil {
		return false, err
	}
	numbers, err := s.numbers(r, "is_pr = 1 AND state = 'MERGED' AND head_ref = ?", branch)
	return len(numbers) > 0, err
}

func (s snap) prHead(r Repo, pr int) (gh.Head, error) {
	if err := s.need(r); err != nil {
		return gh.Head{}, err
	}
	it, ok, err := s.item(r, pr)
	if err != nil {
		return gh.Head{}, err
	}
	if !ok || !it.IsPR {
		return gh.Head{}, fmt.Errorf("the local copy of %s lacks pull request #%d", r, pr)
	}
	return it.Head, nil
}

func (s snap) issueNumbers(r Repo, first, last int) ([]int, error) {
	if err := s.need(r); err != nil {
		return nil, err
	}
	return s.numbers(r, "is_pr = 0 AND number BETWEEN ? AND ?", first, last)
}

func (s snap) pullRequestNumbers(r Repo, first, last int) ([]int, error) {
	if err := s.need(r); err != nil {
		return nil, err
	}
	return s.numbers(r, "is_pr = 1 AND number BETWEEN ? AND ?", first, last)
}

func (s snap) openPRs(r Repo) ([]Item, error) {
	numbers, err := s.numbers(r, "is_pr = 1 AND state = 'OPEN'")
	if err != nil {
		return nil, err
	}
	return s.items(r, numbers)
}

func (s snap) referenced(r Repo) ([]int, error) {
	return s.refNumbers(r, "")
}

// unread lists the numbers in r that an item in another repository names
// and that the copy lacks, leaving out each number that names nothing.
func (s snap) unread(r Repo) ([]int, error) {
	return s.refNumbers(r, ` AND NOT EXISTS (SELECT 1 FROM items t WHERE t.host = refs.host AND t.repo = refs.ref_repo AND t.number = refs.ref_number)
		AND NOT EXISTS (SELECT 1 FROM gone g WHERE g.host = refs.host AND g.repo = refs.ref_repo AND g.number = refs.ref_number)`)
}

// refNumbers lists the numbers in r that an item in another repository
// names, and that cond selects.
func (s snap) refNumbers(r Repo, cond string) ([]int, error) {
	rows, err := s.tx.Query("SELECT DISTINCT ref_number FROM refs WHERE host = ? AND ref_repo = ? AND repo <> ?"+cond+" ORDER BY ref_number", r.Host, r.Name, r.Name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var numbers []int
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		numbers = append(numbers, n)
	}
	return numbers, rows.Err()
}

func marshalLabels(labels []string) (string, error) { return marshalList(labels) }

// marshalList is the slice v as a JSON array, and [] for a nil slice.
func marshalList(v any) (string, error) {
	b, err := json.Marshal(v)
	if string(b) == "null" {
		return "[]", err
	}
	return string(b), err
}

// unmarshalList reads the JSON array s into the slice that to points at,
// and leaves it nil for an empty array.
func unmarshalList(s string, to any) error {
	if s == "[]" {
		return nil
	}
	return json.Unmarshal([]byte(s), to)
}

// SortedLabels is labels sorted by name, without case.
func SortedLabels(labels []string) []string {
	return slices.SortedStableFunc(slices.Values(labels), func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
}

func unmarshalLabels(s string) ([]string, error) {
	var labels []string
	if err := json.Unmarshal([]byte(s), &labels); err != nil {
		return nil, err
	}
	if len(labels) == 0 {
		return nil, nil
	}
	return labels, nil
}

// BranchPullRequests reads r's pull requests whose head is branch, in any
// repository and state, newest first.
func (d *DB) BranchPullRequests(r Repo, branch string) ([]Item, error) {
	return view(d, func(s snap) ([]Item, error) {
		if err := s.need(r); err != nil {
			return nil, err
		}
		numbers, err := s.numbers(r, "is_pr = 1 AND head_ref = ?", branch)
		if err != nil {
			return nil, err
		}
		slices.Reverse(numbers)
		return s.items(r, numbers)
	})
}

// List reads up to limit of r's issues, or its pull requests with prs, in
// one of states, newest first. Each item holds only the fields that gh
// issue list and gh pr list print, which one query reads.
func (d *DB) List(r Repo, prs bool, states []string, limit int) ([]Item, error) {
	return view(d, func(s snap) ([]Item, error) {
		if err := s.need(r); err != nil {
			return nil, err
		}
		marks := strings.TrimSuffix(strings.Repeat("?, ", len(states)), ", ")
		args := []any{r.Host, r.Name, prs}
		for _, st := range states {
			args = append(args, st)
		}
		rows, err := s.tx.Query(`SELECT number, state, title, labels, created, updated, is_draft, head_ref, head_repo FROM items
			WHERE host = ? AND repo = ? AND is_pr = ? AND state IN (`+marks+`) ORDER BY number DESC LIMIT ?`, append(args, limit)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var items []Item
		for rows.Next() {
			it := Item{IsPR: prs}
			var labels, created, updated string
			if err := rows.Scan(&it.Number, &it.State, &it.Title, &labels, &created, &updated, &it.IsDraft, &it.Head.Branch, &it.Head.Repo); err != nil {
				return nil, err
			}
			if it.Labels, err = unmarshalLabels(labels); err != nil {
				return nil, err
			}
			it.CreatedAt, it.UpdatedAt = parseTime(created), parseTime(updated)
			items = append(items, it)
		}
		return items, rows.Err()
	})
}

// OpenWork reads r's open issues and open pull requests, by number.
func (d *DB) OpenWork(r Repo) (gh.Repo, error) {
	return view(d, func(s snap) (gh.Repo, error) { return s.openWork(r) })
}

// ClosedIssues returns each of the numbers that names a closed issue in r,
// with its title and labels, in the order of numbers.
func (d *DB) ClosedIssues(r Repo, numbers []int) ([]gh.Issue, error) {
	return view(d, func(s snap) ([]gh.Issue, error) { return s.closedIssues(r, numbers) })
}

// IssueStates returns OPEN or CLOSED for each of the numbers that names an
// issue in r.
func (d *DB) IssueStates(r Repo, numbers []int) (map[int]string, error) {
	return view(d, func(s snap) (map[int]string, error) { return s.issueStates(r, numbers) })
}

// MergeTargets finds what each number names in r. A number that names
// nothing is left out.
func (d *DB) MergeTargets(r Repo, numbers []int) (map[int]gh.MergeTarget, error) {
	return view(d, func(s snap) (map[int]gh.MergeTarget, error) { return s.mergeTargets(r, numbers) })
}

// PullRequestClosings finds which of the numbers name pull requests in r,
// and returns each pull request's closing issues in r. A number that names
// an issue, or nothing, is left out. It reads only the numbers it names, so
// it answers for a repository that no refresh has filled.
func (d *DB) PullRequestClosings(r Repo, numbers []int) (map[int][]int, error) {
	return view(d, func(s snap) (map[int][]int, error) { return s.pullRequestClosings(r, numbers) })
}

// Changed returns when each issue in r last changed.
func (d *DB) Changed(r Repo, issues []int) (map[int]time.Time, error) {
	return view(d, func(s snap) (map[int]time.Time, error) { return s.changed(r, issues) })
}

// Changes reads the changes made to issue n in r at or after since, oldest
// first.
func (d *DB) Changes(r Repo, n int, since time.Time) ([]gh.Change, error) {
	return view(d, func(s snap) ([]gh.Change, error) { return s.changes(r, n, since) })
}

// IssueThreads reads each issue's title, body and comments from r.
func (d *DB) IssueThreads(r Repo, issues []int) ([]gh.IssueThread, error) {
	return view(d, func(s snap) ([]gh.IssueThread, error) { return s.issueThreads(r, issues) })
}

// BranchPRs lists the open pull requests in r whose head is branch in a
// repository that headOwner owns, newest first, with the issues in r that
// each one closes.
func (d *DB) BranchPRs(r Repo, branch, headOwner string) ([]gh.BranchPR, error) {
	return view(d, func(s snap) ([]gh.BranchPR, error) { return s.branchPRs(r, branch, headOwner) })
}

// MergedPR reports whether a merged pull request in r has branch as its
// head.
func (d *DB) MergedPR(r Repo, branch string) (bool, error) {
	return view(d, func(s snap) (bool, error) { return s.mergedPR(r, branch) })
}

// PRHead reads pull request pr's head, with its CI checks.
func (d *DB) PRHead(r Repo, pr int) (gh.Head, error) {
	return view(d, func(s snap) (gh.Head, error) { return s.prHead(r, pr) })
}

// IssueNumbers lists, sorted, the numbers of r's issues from first to last.
func (d *DB) IssueNumbers(r Repo, first, last int) ([]int, error) {
	return view(d, func(s snap) ([]int, error) { return s.issueNumbers(r, first, last) })
}

// PullRequestNumbers lists, sorted, the numbers of r's pull requests from
// first to last.
func (d *DB) PullRequestNumbers(r Repo, first, last int) ([]int, error) {
	return view(d, func(s snap) ([]int, error) { return s.pullRequestNumbers(r, first, last) })
}

// OpenPRs lists r's open pull requests with their heads.
func (d *DB) OpenPRs(r Repo) ([]Item, error) {
	return view(d, func(s snap) ([]Item, error) { return s.openPRs(r) })
}

// Referenced lists the numbers in r that an item in another repository
// names.
func (d *DB) Referenced(r Repo) ([]int, error) {
	return view(d, func(s snap) ([]int, error) { return s.referenced(r) })
}

// Missing lists the numbers that name neither an item in r's copy nor a
// number that GitHub reported as naming nothing.
func (d *DB) Missing(r Repo, numbers []int) ([]int, error) {
	return view(d, func(s snap) ([]int, error) {
		var missing []int
		for _, n := range numbers {
			var found int
			err := s.tx.QueryRow(`SELECT (SELECT COUNT(*) FROM items WHERE host = ? AND repo = ? AND number = ?) + (SELECT COUNT(*) FROM gone WHERE host = ? AND repo = ? AND number = ?)`,
				r.Host, r.Name, n, r.Host, r.Name, n).Scan(&found)
			if err != nil {
				return nil, err
			}
			if found == 0 && !slices.Contains(missing, n) {
				missing = append(missing, n)
			}
		}
		return missing, nil
	})
}

// Unread lists the numbers in r that an item in another repository names
// and that the copy lacks.
func (d *DB) Unread(r Repo) ([]int, error) {
	return view(d, func(s snap) ([]int, error) { return s.unread(r) })
}

// likeEscape escapes LIKE's wildcards in s, for a pattern with ESCAPE '\'.
var likeEscape = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func (s snap) search(r Repo, keywords []string, state string, prs bool, noLabels []string) ([]Item, error) {
	if err := s.need(r); err != nil {
		return nil, err
	}
	query := "SELECT number FROM items WHERE host = ? AND repo = ? AND is_pr = ?"
	args := []any{r.Host, r.Name, prs}
	switch state {
	case "open":
		query += " AND state = 'OPEN'"
	case "closed":
		query += " AND state <> 'OPEN'"
	}
	for _, k := range keywords {
		query += ` AND (title LIKE ? ESCAPE '\' OR body LIKE ? ESCAPE '\' OR EXISTS (SELECT 1 FROM comments c
			WHERE c.host = items.host AND c.repo = items.repo AND c.number = items.number AND c.body LIKE ? ESCAPE '\'))`
		pattern := "%" + likeEscape.Replace(k) + "%"
		args = append(args, pattern, pattern, pattern)
	}
	for _, l := range noLabels {
		query += " AND NOT EXISTS (SELECT 1 FROM json_each(items.labels) WHERE lower(value) = lower(?))"
		args = append(args, l)
	}
	rows, err := s.tx.Query(query+" ORDER BY number DESC", args...)
	if err != nil {
		return nil, err
	}
	var numbers []int
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		numbers = append(numbers, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return s.items(r, numbers)
}

// Search lists r's issues, or its pull requests with prs, newest first, in
// state: open, closed or all. Each keyword appears, ignoring case, in the
// title, the body or a comment of each item listed. Each item listed lacks
// every label in noLabels, ignoring case.
func (d *DB) Search(r Repo, keywords []string, state string, prs bool, noLabels []string) ([]Item, error) {
	return view(d, func(s snap) ([]Item, error) { return s.search(r, keywords, state, prs, noLabels) })
}
