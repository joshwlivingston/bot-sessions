package ghcopy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
)

// The feeds that a refresh asks GitHub for. The issues feed shows new
// items, comments, edits and pushes. The events feed shows labels,
// blockers, parents, sub-issues, renames, closes, reopens and merges, which
// leave an item's updated_at as it is. The runs feed shows CI.
const (
	IssuesFeed = "issues"
	EventsFeed = "events"
	RunsFeed   = "runs"
)

// feedURL is the feed's first page. Each request names the same URL, so
// that the saved ETag matches.
func feedURL(r Repo, feed string) string {
	switch feed {
	case IssuesFeed:
		return "repos/" + r.Name + "/issues?state=all&sort=updated&direction=desc&per_page=100"
	case EventsFeed:
		return "repos/" + r.Name + "/issues/events?per_page=100"
	}
	return "repos/" + r.Name + "/actions/runs?per_page=100"
}

// maxPages caps the pages of one feed that one pass reads.
const maxPages = 10

// Refresher refreshes the copy from GitHub.
type Refresher struct {
	DB  *DB
	GH  gh.GH
	Now func() time.Time
}

// Pass refreshes every repository in the copy, tracked ones first, and
// then each repository that the tracked ones added as referenced. A
// failure saves that repository's error and goes on to the next one. Pass
// returns every failure, joined.
func (f Refresher) Pass(ctx context.Context) error {
	var errs []error
	done := map[string]bool{}
	for range 2 {
		repos, err := f.DB.Repos()
		if err != nil {
			return err
		}
		for _, s := range repos {
			if key := strings.ToLower(s.String()); !done[key] {
				done[key] = true
				errs = append(errs, f.Repo(ctx, s.Repo))
			}
		}
	}
	return errors.Join(errs...)
}

// Repo refreshes r. A failure saves r's error, keeps its rows and ETags,
// and returns the error named with r. The saved error leaves out r, which
// its row already names.
func (f Refresher) Repo(ctx context.Context, r Repo) error {
	err := f.refresh(ctx, r)
	if err == nil {
		return nil
	}
	named := fmt.Errorf("refreshing %s: %v", r, err)
	if serr := f.DB.SetError(r, err.Error()); serr != nil {
		return errors.Join(named, serr)
	}
	return named
}

// FetchError is GitHub's failure to answer a read, as opposed to the copy's
// failure to save the answer.
type FetchError struct{ Err error }

func (e *FetchError) Error() string { return e.Err.Error() }

func (e *FetchError) Unwrap() error { return e.Err }

// Update reads the numbers in r from GitHub and saves them. A failed read
// is a *FetchError.
func (f Refresher) Update(ctx context.Context, r Repo, numbers []int) error {
	if len(numbers) == 0 {
		return nil
	}
	items, gone, err := f.GH.Items(ctx, r.Host, r.String(), numbers)
	if err != nil {
		return &FetchError{err}
	}
	return f.DB.Save(r, items, gone, nil)
}

// changes is what the feeds of one repository showed since the last pass.
type changes struct {
	numbers map[int]bool
	// merged is true when a pull request merged, which changes whether
	// each other open pull request merges without conflicts.
	merged bool
	// shas are the head commits of the CI runs that changed.
	shas map[string]bool
	// truncated is true when a feed held more new entries than one pass
	// reads, so that the repository needs a full fill.
	truncated bool
}

// refresh reads r's changed items, and then, for a tracked repository, the
// logs of the failed CI runs on its open pull requests' heads.
func (f Refresher) refresh(ctx context.Context, r Repo) error {
	s, _, err := f.DB.State(r)
	if err != nil {
		return err
	}
	if err := f.items(ctx, r, s); err != nil {
		return err
	}
	if !s.Tracked {
		return nil
	}
	return f.logs(ctx, r)
}

// FailedRun is a failed Actions run on a pull request's head.
type FailedRun struct {
	ID string
	// Attempt is the latest start of the run's failed checks. A rerun of
	// failed jobs keeps the run id and starts the checks again.
	Attempt string
}

// FailedRuns lists the Actions runs of h's failed checks, each once. A run
// with a check still running is left out, because gh run view --log-failed
// refuses a run in progress.
func FailedRuns(h gh.Head) []FailedRun {
	running := map[string]bool{}
	for _, c := range h.Checks {
		if c.Status != "" && c.Status != "COMPLETED" {
			running[c.RunID()] = true
		}
	}
	var runs []FailedRun
	_, failed := h.CI()
	for _, c := range failed {
		id := c.RunID()
		if id == "" || running[id] {
			continue
		}
		i := slices.IndexFunc(runs, func(r FailedRun) bool { return r.ID == id })
		if i < 0 {
			runs = append(runs, FailedRun{ID: id})
			i = len(runs) - 1
		}
		if c.StartedAt > runs[i].Attempt {
			runs[i].Attempt = c.StartedAt
		}
	}
	return runs
}

// logs saves the failed steps' log of each failed run on an open pull
// request's head, unless the copy holds the log of the same attempt, and
// deletes the logs of runs that no open pull request's head has. A failed
// fetch leaves that run for the next pass, and the other runs go on.
func (f Refresher) logs(ctx context.Context, r Repo) error {
	prs, err := f.DB.OpenPRs(r)
	if err != nil {
		return err
	}
	var runs []FailedRun
	var keep []string
	for _, pr := range prs {
		for _, run := range FailedRuns(pr.Head) {
			if !slices.Contains(keep, run.ID) {
				keep = append(keep, run.ID)
				runs = append(runs, run)
			}
		}
	}
	var errs []error
	for _, run := range runs {
		saved, ok, err := f.DB.Log(r, run.ID)
		if err != nil {
			return err
		}
		if ok && saved.Attempt == run.Attempt {
			continue
		}
		text, err := f.GH.FailedLog(ctx, r.Host, r.String(), run.ID)
		if err != nil {
			errs = append(errs, fmt.Errorf("reading the log of run %s: %v", run.ID, err))
			continue
		}
		if err := f.DB.SaveLog(r, run.ID, RunLog{Attempt: run.Attempt, Text: string(text)}); err != nil {
			return err
		}
	}
	if err := f.DB.PruneLogs(r, keep); err != nil {
		return err
	}
	return errors.Join(errs...)
}

// items reads r's changed items from the feeds, and fills r when the copy
// lacks it.
func (f Refresher) items(ctx context.Context, r Repo, s RepoState) error {
	old, err := f.DB.Feeds(r)
	if err != nil {
		return err
	}
	filled := !s.Refreshed.IsZero()
	names := []string{IssuesFeed, EventsFeed}
	if s.Tracked {
		names = append(names, RunsFeed)
	}
	c := changes{numbers: map[int]bool{}, shas: map[string]bool{}}
	var feeds []Feed
	for _, name := range names {
		feed := old[name]
		etag := feed.ETag
		if !filled {
			etag = ""
		}
		a, err := f.GH.Conditional(ctx, r.Host, feedURL(r, name), etag)
		if err != nil {
			return err
		}
		if a.NotModified {
			continue
		}
		mark, err := f.scan(ctx, r, name, a, feed.Mark, filled, &c)
		if err != nil {
			return err
		}
		feeds = append(feeds, Feed{Name: name, URL: feedURL(r, name), ETag: a.ETag, Mark: mark})
	}
	done := &Refresh{Feeds: feeds, At: f.Now()}
	switch {
	case !filled, c.truncated:
		return f.fill(ctx, r, s.Tracked, done)
	}
	// GitHub computes a pull request's mergeable state after its last
	// update, and that leaves the feeds quiet. Each pass reads an UNKNOWN
	// state again until GitHub reports MERGEABLE or CONFLICTING.
	prs, err := f.DB.OpenPRs(r)
	if err != nil {
		return err
	}
	for _, pr := range prs {
		if c.merged || c.shas[pr.Head.SHA] || pr.Head.Mergeable == "UNKNOWN" {
			c.numbers[pr.Number] = true
		}
	}
	if !s.Tracked {
		refs, err := f.DB.Referenced(r)
		if err != nil {
			return err
		}
		maps.DeleteFunc(c.numbers, func(n int, _ bool) bool { return !slices.Contains(refs, n) })
		// A new reference can name a number whose own feeds stay quiet.
		unread, err := f.DB.Unread(r)
		if err != nil {
			return err
		}
		for _, n := range unread {
			c.numbers[n] = true
		}
	}
	if len(feeds) == 0 && len(c.numbers) == 0 {
		return f.DB.Checked(r, done.At)
	}
	var items []Item
	var gone []int
	if len(c.numbers) > 0 {
		if items, gone, err = f.GH.Items(ctx, r.Host, r.String(), slices.Sorted(maps.Keys(c.numbers))); err != nil {
			return err
		}
	}
	return f.DB.Save(r, items, gone, done)
}

// fill reads every item of a tracked repository, or each number that
// another repository references in a referenced one.
func (f Refresher) fill(ctx context.Context, r Repo, tracked bool, done *Refresh) error {
	if tracked {
		items, err := f.GH.AllItems(ctx, r.Host, r.String())
		if err != nil {
			return err
		}
		return f.DB.Save(r, items, nil, done)
	}
	refs, err := f.DB.Referenced(r)
	if err != nil {
		return err
	}
	var items []Item
	var gone []int
	if len(refs) > 0 {
		if items, gone, err = f.GH.Items(ctx, r.Host, r.String(), refs); err != nil {
			return err
		}
	}
	return f.DB.Save(r, items, gone, done)
}

// entry is one entry of a feed. key orders the entries: an updated_at time
// or an event id.
type entry struct {
	key    string
	number int
	merged bool
	sha    string
}

// compareKeys orders feed keys. A longer key is larger, which orders event
// ids, and every time has the same length.
func compareKeys(a, b string) int {
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(a, b)
}

// pastMark reports whether key is new since mark. A time has one second's
// precision, so an entry in the mark's second counts again: GitHub may have
// changed it after the answer that set the mark. An event id is unique.
func pastMark(feed, key, mark string) bool {
	if feed == EventsFeed {
		return compareKeys(key, mark) > 0
	}
	return compareKeys(key, mark) >= 0
}

// scan reads the feed's entries past mark into c, page by page, and
// returns the new mark. Without collect, as in a fill, it reads only the
// first page for its mark. The issues and events feeds are sorted by their
// key, so a page whose last entry is still new leads to the next page. The
// runs feed is sorted by creation and keyed by update, so any new entry on
// a page leads to the next one. Without a mark, every entry is new, so a
// second page sets c.truncated, as does a page past maxPages.
func (f Refresher) scan(ctx context.Context, r Repo, feed string, a gh.Answer, mark string, collect bool, c *changes) (string, error) {
	newMark := mark
	for page := 1; ; page++ {
		entries, err := parseFeed(feed, a.Body)
		if err != nil {
			return "", fmt.Errorf("reading the %s feed: %v", feed, err)
		}
		lastPast, anyPast := false, false
		for _, e := range entries {
			if compareKeys(e.key, newMark) > 0 {
				newMark = e.key
			}
			lastPast = mark == "" || pastMark(feed, e.key, mark)
			anyPast = anyPast || lastPast
			if !lastPast || !collect {
				continue
			}
			if e.number > 0 {
				c.numbers[e.number] = true
			}
			c.merged = c.merged || e.merged
			if e.sha != "" {
				c.shas[e.sha] = true
			}
		}
		more := lastPast
		if feed == RunsFeed {
			more = anyPast
		}
		if !collect || !more || a.Next == "" {
			return newMark, nil
		}
		if mark == "" || page >= maxPages {
			c.truncated = true
			return newMark, nil
		}
		if a, err = f.GH.Conditional(ctx, r.Host, a.Next, ""); err != nil {
			return "", err
		}
	}
}

func parseFeed(feed string, body []byte) ([]entry, error) {
	var entries []entry
	switch feed {
	case IssuesFeed:
		var list []struct {
			Number    int    `json:"number"`
			UpdatedAt string `json:"updated_at"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			return nil, err
		}
		for _, it := range list {
			entries = append(entries, entry{key: it.UpdatedAt, number: it.Number})
		}
	case EventsFeed:
		var list []struct {
			ID    int64  `json:"id"`
			Event string `json:"event"`
			Issue *struct {
				Number int `json:"number"`
			} `json:"issue"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			return nil, err
		}
		for _, ev := range list {
			e := entry{key: strconv.FormatInt(ev.ID, 10), merged: ev.Event == "merged"}
			if ev.Issue != nil {
				e.number = ev.Issue.Number
			}
			entries = append(entries, e)
		}
	case RunsFeed:
		var runs struct {
			Runs []struct {
				HeadSHA   string `json:"head_sha"`
				UpdatedAt string `json:"updated_at"`
			} `json:"workflow_runs"`
		}
		if err := json.Unmarshal(body, &runs); err != nil {
			return nil, err
		}
		for _, run := range runs.Runs {
			entries = append(entries, entry{key: run.UpdatedAt, sha: run.HeadSHA})
		}
	}
	return entries, nil
}
