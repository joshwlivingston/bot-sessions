package ghcopy

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
)

var (
	app   = Repo{Host: "github.com", Name: "o/app"}
	lib   = Repo{Host: "github.com", Name: "o/lib"}
	other = Repo{Host: "github.com", Name: "o/other"}
	t0    = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
)

func openTest(t *testing.T) *DB {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestOpenMapsTheDatabase(t *testing.T) {
	t.Parallel()
	d := openTest(t)
	var size int
	if err := d.db.QueryRow("PRAGMA mmap_size").Scan(&size); err != nil || size != mmapSize {
		t.Errorf("mmap_size = %d, %v, want %d", size, err, mmapSize)
	}
}

func save(t *testing.T, d *DB, r Repo, items ...Item) {
	t.Helper()
	if err := d.Save(r, items, nil, &Refresh{At: t0}); err != nil {
		t.Fatal(err)
	}
}

func at(min int) *time.Time {
	v := t0.Add(time.Duration(min) * time.Minute)
	return &v
}

func pr(n int, state, branch, headRepo string, closes ...Ref) Item {
	return Item{Number: n, IsPR: true, State: state, Title: "pr", Closes: closes,
		Head: gh.Head{Branch: branch, SHA: "abc", Repo: headRepo, Base: "main", Mergeable: "MERGEABLE",
			Checks: []gh.Check{{Name: "test", Status: "COMPLETED", Conclusion: "FAILURE", URL: "u"}}}}
}

func filled(t *testing.T) *DB {
	d := openTest(t)
	save(t, d, lib, Item{Number: 9, State: "OPEN", Title: "lib blocker"})
	save(t, d, app,
		Item{Number: 1, ID: "3141592653", State: "OPEN", Title: "first", Body: "b1", Labels: []string{"bot-sessions"},
			LastEditedAt: at(1), TimelineUpdatedAt: at(5),
			Parent:    &Ref{Number: 2},
			BlockedBy: []Ref{gh.Ref("o/app", 3, "OPEN"), gh.Ref("o/lib", 9, "OPEN")},
			Comments:  []gh.ItemComment{{Author: "ann", Body: "hi", URL: "c1", CreatedAt: *at(2), LastEditedAt: at(7)}},
			Changes:   []gh.Change{{Kind: "label added", At: *at(3), Subject: "bot-sessions"}}},
		Item{Number: 2, State: "OPEN", Title: "parent", SubIssues: []Ref{gh.Ref("o/app", 1, "OPEN")}},
		Item{Number: 3, State: "OPEN", Title: "blocker"},
		Item{Number: 4, State: "CLOSED", Title: "done", Labels: []string{"bug"}},
		pr(5, "OPEN", "feat/x", "me/app", gh.Ref("o/app", 1, "OPEN"), gh.Ref("o/lib", 9, "OPEN")),
		pr(6, "MERGED", "feat/y", "o/app"),
	)
	return d
}

func TestReads(t *testing.T) {
	t.Parallel()
	d := filled(t)
	// The blocker closes after #1 was saved.
	save(t, d, app, Item{Number: 3, State: "CLOSED", Title: "blocker"})

	work, err := d.OpenWork(app)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(work.Issues); got != 2 {
		t.Fatalf("OpenWork issues = %d, want 2", got)
	}
	first := work.Issues[0]
	if got := []string{first.BlockedBy.Nodes[0].State, first.BlockedBy.Nodes[1].State}; !reflect.DeepEqual(got, []string{"CLOSED", "OPEN"}) {
		t.Errorf("blocker states = %v, want [CLOSED OPEN]", got)
	}
	if first.Parent == nil || first.Parent.Number != 2 || first.Parent.Repository.NameWithOwner != "o/app" {
		t.Errorf("parent = %+v, want #2 in o/app", first.Parent)
	}
	if !first.HasLabel("bot-sessions") || first.Title != "first" {
		t.Errorf("issue = %+v", first)
	}
	if got := first.Changed(); !got.Equal(*at(7)) {
		t.Errorf("Changed = %v, want %v", got, *at(7))
	}
	if got := work.PRs; len(got) != 1 || got[0].Number != 5 || len(got[0].ClosingIssuesReferences.Nodes) != 2 {
		t.Errorf("PRs = %+v, want #5 closing two issues", got)
	}

	closed, err := d.ClosedIssues(app, []int{4, 1, 3, 99})
	if err != nil {
		t.Fatal(err)
	}
	if len(closed) != 2 || closed[0].Number != 4 || !closed[0].HasLabel("bug") || closed[1].Number != 3 {
		t.Errorf("ClosedIssues = %+v, want #4 then #3", closed)
	}

	states, err := d.IssueStates(app, []int{1, 3, 5, 99})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[int]string{1: "OPEN", 3: "CLOSED"}; !reflect.DeepEqual(states, want) {
		t.Errorf("IssueStates = %v, want %v", states, want)
	}

	targets, err := d.MergeTargets(app, []int{1, 6, 99})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]gh.MergeTarget{
		1: {State: "OPEN", OpenPRs: []int{5}, Labels: []string{"bot-sessions"}},
		6: {IsPR: true, State: "MERGED"},
	}
	if !reflect.DeepEqual(targets, want) {
		t.Errorf("MergeTargets = %+v, want %+v", targets, want)
	}

	closings, err := d.PullRequestClosings(app, []int{1, 5, 6, 99})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[int][]int{5: {1}, 6: {}}; !reflect.DeepEqual(closings, want) {
		t.Errorf("PullRequestClosings = %v, want %v", closings, want)
	}

	changed, err := d.Changed(app, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	if !changed[1].Equal(*at(7)) {
		t.Errorf("Changed = %v, want %v", changed, *at(7))
	}
	if _, err := d.Changed(app, []int{99}); err == nil || err.Error() != "the local copy of github.com/o/app lacks #99" {
		t.Errorf("Changed(#99) error = %v", err)
	}

	changes, err := d.Changes(app, 1, *at(2))
	if err != nil {
		t.Fatal(err)
	}
	wantChanges := []gh.Change{
		{Kind: "comment added", At: *at(2), Subject: "c1"},
		{Kind: "label added", At: *at(3), Subject: "bot-sessions"},
		{Kind: "comment edited", At: *at(7), Subject: "c1"},
	}
	if !reflect.DeepEqual(changes, wantChanges) {
		t.Errorf("Changes = %+v, want %+v", changes, wantChanges)
	}

	threads, err := d.IssueThreads(app, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 1 || threads[0].Body != "b1" || len(threads[0].Comments) != 1 || threads[0].Comments[0].Author.Login != "ann" || threads[0].Comments[0].Body != "hi" {
		t.Errorf("IssueThreads = %+v", threads)
	}

	branch, err := d.BranchPRs(app, "feat/x", "ME")
	if err != nil {
		t.Fatal(err)
	}
	if want := []gh.BranchPR{{Number: 5, Title: "pr", Issues: []int{1}}}; !reflect.DeepEqual(branch, want) {
		t.Errorf("BranchPRs = %+v, want %+v", branch, want)
	}
	if branch, err := d.BranchPRs(app, "feat/x", "o"); err != nil || branch != nil {
		t.Errorf("BranchPRs for another owner = %+v, %v, want none", branch, err)
	}

	for branch, want := range map[string]bool{"feat/y": true, "feat/x": false} {
		if got, err := d.MergedPR(app, branch); err != nil || got != want {
			t.Errorf("MergedPR(%s) = %v, %v, want %v", branch, got, err, want)
		}
	}

	head, err := d.PRHead(app, 5)
	if err != nil {
		t.Fatal(err)
	}
	if head.Branch != "feat/x" || head.Repo != "me/app" || len(head.Checks) != 1 || head.Checks[0].Conclusion != "FAILURE" {
		t.Errorf("PRHead = %+v", head)
	}
	if _, err := d.PRHead(app, 1); err == nil {
		t.Error("PRHead(#1), an issue, succeeded")
	}

	issues, err := d.IssueNumbers(app, 2, 6)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int{2, 3, 4}; !reflect.DeepEqual(issues, want) {
		t.Errorf("IssueNumbers = %v, want %v", issues, want)
	}
	prs, err := d.PullRequestNumbers(app, 1, 5)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int{5}; !reflect.DeepEqual(prs, want) {
		t.Errorf("PullRequestNumbers = %v, want %v", prs, want)
	}
}

func TestItemID(t *testing.T) {
	t.Parallel()
	d := filled(t)
	for n, want := range map[int]string{1: "3141592653", 2: ""} {
		it, ok, err := d.Item(app, n)
		if err != nil || !ok {
			t.Fatalf("Item(%d) = %v, %v", n, ok, err)
		}
		if it.ID != want {
			t.Errorf("Item(%d).ID = %q, want %q", n, it.ID, want)
		}
	}
}

func TestItemKeepsViewFields(t *testing.T) {
	t.Parallel()
	d := openTest(t)
	want := Item{Number: 7, IsPR: true, State: "OPEN", Title: "view", Author: "ann", URL: "https://github.com/o/app/pull/7",
		CreatedAt: *at(1), UpdatedAt: *at(2), Milestone: "v1", Labels: []string{"zeta", "Alpha"}, Assignees: []string{"bob"},
		Projects: []gh.Project{{Title: "Board", Status: "Doing"}}, CommentCount: 120, IsDraft: true, Additions: 10, Deletions: 3,
		AutoMerge: &gh.AutoMerge{EnabledBy: "ann", Method: "SQUASH"}, ReviewRequests: []string{"dee", "o/core"},
		Reviews: []gh.Review{{Author: "eve", State: "APPROVED"}},
		Head: gh.Head{Branch: "b", Checks: []gh.Check{
			{Name: "test", Workflow: "CI", Event: "push", StartedAt: "s", CompletedAt: "c", Status: "COMPLETED", Conclusion: "SUCCESS", URL: "d"},
			{Name: "ext", State: "PENDING", URL: "t", Description: "waiting"},
		}}}
	plain := Item{Number: 8, State: "OPEN", Title: "plain"}
	save(t, d, app, want, plain)
	for _, w := range []Item{want, plain} {
		got, ok, err := d.Item(app, w.Number)
		if err != nil || !ok {
			t.Fatalf("Item(%d) = %v, %v", w.Number, ok, err)
		}
		if !reflect.DeepEqual(got, w) {
			t.Errorf("Item(%d) =\n%+v\nwant\n%+v", w.Number, got, w)
		}
	}
	save(t, d, app, Item{Number: 9, State: "OPEN", Title: "labels", Labels: []string{"zeta", "Alpha", "beta"}})
	work, err := d.OpenWork(app)
	if err != nil || len(work.Issues) != 2 {
		t.Fatalf("OpenWork = %+v, %v", work, err)
	}
	var names []string
	for _, l := range work.Issues[1].Labels.Nodes {
		names = append(names, l.Name)
	}
	if want := []string{"Alpha", "beta", "zeta"}; !reflect.DeepEqual(names, want) {
		t.Errorf("OpenWork labels = %v, want %v", names, want)
	}
}

func TestOpenWorkMatchesItems(t *testing.T) {
	t.Parallel()
	d := filled(t)
	save(t, d, app, Item{Number: 7, State: "OPEN", Title: "two comments", Comments: []gh.ItemComment{
		{Author: "ann", Body: "a", URL: "c2", CreatedAt: *at(4)},
		{Author: "bob", Body: "b", URL: "c3", CreatedAt: *at(6), LastEditedAt: at(8)},
	}})
	work, err := d.OpenWork(app)
	if err != nil {
		t.Fatal(err)
	}
	want := gh.Repo{Name: app.Name}
	for _, n := range []int{1, 2, 3, 5, 7} {
		it, ok, err := d.Item(app, n)
		if err != nil || !ok {
			t.Fatalf("Item(%d) = %v, %v", n, ok, err)
		}
		if it.IsPR {
			want.PRs = append(want.PRs, gh.PR{Number: n, ClosingIssuesReferences: gh.RefList{Nodes: it.Closes}})
		} else {
			want.Issues = append(want.Issues, workIssue(it))
		}
	}
	if !reflect.DeepEqual(work, want) {
		t.Errorf("OpenWork =\n%+v\nwant the items as Item reads them:\n%+v", work, want)
	}
}

func TestBlockerInAnotherRepository(t *testing.T) {
	t.Parallel()
	d := filled(t)
	save(t, d, lib, Item{Number: 9, State: "CLOSED", Title: "lib blocker"})
	work, err := d.OpenWork(app)
	if err != nil {
		t.Fatal(err)
	}
	if got := work.Issues[0].BlockedBy.Nodes[1]; got.Number != 9 || got.State != "CLOSED" {
		t.Errorf("blocker = %+v, want o/lib#9 CLOSED", got)
	}
}

func TestRepositoriesKeepTheirOwnRows(t *testing.T) {
	t.Parallel()
	d := openTest(t)
	save(t, d, app, Item{Number: 1, State: "OPEN", Title: "app one"})
	save(t, d, other, Item{Number: 1, State: "CLOSED", Title: "other one"}, Item{Number: 2, State: "OPEN", Title: "other two"})
	work, err := d.OpenWork(app)
	if err != nil {
		t.Fatal(err)
	}
	if len(work.Issues) != 1 || work.Issues[0].Title != "app one" {
		t.Errorf("OpenWork(app) = %+v, want app one only", work.Issues)
	}
	states, err := d.IssueStates(other, []int{1, 2})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[int]string{1: "CLOSED", 2: "OPEN"}; !reflect.DeepEqual(states, want) {
		t.Errorf("IssueStates(other) = %v, want %v", states, want)
	}
}

func TestSaveAddsReferencedRepository(t *testing.T) {
	t.Parallel()
	d := openTest(t)
	if err := d.Track(app); err != nil {
		t.Fatal(err)
	}
	save(t, d, app, Item{Number: 1, State: "OPEN", BlockedBy: []Ref{gh.Ref("o/lib", 9, "OPEN")}})
	repos, err := d.Repos()
	if err != nil {
		t.Fatal(err)
	}
	want := []RepoState{
		{Repo: app, Tracked: true, Refreshed: t0},
		{Repo: lib},
	}
	if !reflect.DeepEqual(repos, want) {
		t.Errorf("Repos = %+v, want %+v", repos, want)
	}
	refs, err := d.Referenced(lib)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(refs, []int{9}) {
		t.Errorf("Referenced(lib) = %v, want [9]", refs)
	}
}

func TestSaveRaisesGenerationAndRemovesGone(t *testing.T) {
	t.Parallel()
	d := filled(t)
	before, err := d.Generation()
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Save(app, nil, []int{4}, nil); err != nil {
		t.Fatal(err)
	}
	after, err := d.Generation()
	if err != nil {
		t.Fatal(err)
	}
	if after != before+1 {
		t.Errorf("generation = %d, want %d", after, before+1)
	}
	if _, ok, err := d.Item(app, 4); err != nil || ok {
		t.Errorf("Item(#4) after gone = %v, %v, want missing", ok, err)
	}
}

func TestOldVersionEmptiesTables(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), FileName)
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	save(t, d, app, Item{Number: 1, State: "OPEN"})
	d.Close()

	// A current database keeps its rows.
	d, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := d.Item(app, 1); err != nil || !ok {
		t.Fatalf("Item after reopen = %v, %v, want kept", ok, err)
	}
	if _, err := d.db.Exec("PRAGMA user_version = 0"); err != nil {
		t.Fatal(err)
	}
	d.Close()

	d, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, ok, err := d.Item(app, 1); err != nil || ok {
		t.Errorf("Item after an old version = %v, %v, want gone", ok, err)
	}
	if repos, err := d.Repos(); err != nil || len(repos) != 0 {
		t.Errorf("Repos after an old version = %v, %v, want none", repos, err)
	}
}

func TestNewerVersionLeavesTables(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), FileName)
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	save(t, d, app, Item{Number: 1, State: "OPEN"})
	if _, err := d.db.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion+1)); err != nil {
		t.Fatal(err)
	}

	want := fmt.Sprintf("the local copy has schema version %d, and this bot-sessions has schema version %d; restart the process that runs the older bot-sessions", schemaVersion+1, schemaVersion)
	if _, err := Open(path); err == nil || err.Error() != path+": "+want {
		t.Fatalf("Open = %v, want %q", err, path+": "+want)
	} else if ne := (*NewerError)(nil); !errors.As(err, &ne) || ne.Copy != schemaVersion+1 || ne.Binary != schemaVersion {
		t.Errorf("Open's error = %#v, want a *NewerError with both versions", err)
	}
	if err := d.CheckVersion(); err == nil || err.Error() != want {
		t.Errorf("CheckVersion = %v, want %q", err, want)
	}
	if _, ok, err := d.Item(app, 1); err != nil || !ok {
		t.Errorf("Item after a newer version = %v, %v, want kept", ok, err)
	}
	var v int
	if err := d.db.QueryRow("PRAGMA user_version").Scan(&v); err != nil || v != schemaVersion+1 {
		t.Errorf("user_version = %d, %v, want %d", v, err, schemaVersion+1)
	}
}

func TestMissingRepository(t *testing.T) {
	t.Parallel()
	d := filled(t)
	if err := d.Track(other); err != nil {
		t.Fatal(err)
	}
	for name, read := range map[string]func() error{
		"never saved":       func() error { _, err := d.OpenWork(Repo{Host: "github.com", Name: "o/none"}); return err },
		"tracked, unfilled": func() error { _, err := d.IssueStates(other, []int{1}); return err },
	} {
		if err := read(); !errors.Is(err, ErrMissing) {
			t.Errorf("%s: error = %v, want ErrMissing", name, err)
		}
	}
	if _, err := d.OpenWork(app); err != nil {
		t.Errorf("OpenWork(filled) error = %v", err)
	}
}

func TestPullRequestClosingsInUnfilledRepository(t *testing.T) {
	t.Parallel()
	d := openTest(t)
	items := []Item{{Number: 9, State: "OPEN"}, pr(7, "OPEN", "feat/x", "o/lib", gh.Ref("o/lib", 9, "OPEN"))}
	if err := d.Save(lib, items, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, err := d.PullRequestClosings(lib, []int{7, 9, 10})
	if want := map[int][]int{7: {9}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("PullRequestClosings = %v, %v, want %v", got, err, want)
	}
	if _, err := d.IssueStates(lib, []int{9}); !errors.Is(err, ErrMissing) {
		t.Errorf("IssueStates error = %v, want ErrMissing", err)
	}
}

func TestMeta(t *testing.T) {
	t.Parallel()
	d := openTest(t)
	if err := d.SetRefresher(42, t0); err != nil {
		t.Fatal(err)
	}
	if err := d.SetInterval(3 * time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := d.ClearRefresher(7); err != nil {
		t.Fatal(err)
	}
	m, err := d.Meta()
	if err != nil {
		t.Fatal(err)
	}
	if m.PID != 42 || !m.Started.Equal(t0) || m.Interval != 3*time.Minute {
		t.Errorf("Meta = %+v, want process 42 and 3m", m)
	}
	if err := d.ClearRefresher(42); err != nil {
		t.Fatal(err)
	}
	if m, _ := d.Meta(); m.PID != 0 {
		t.Errorf("Meta after clear = %+v, want no process", m)
	}
}

func TestRefreshClearsErrorAndSavesFeeds(t *testing.T) {
	t.Parallel()
	d := filled(t)
	if err := d.SetError(app, "HTTP 502"); err != nil {
		t.Fatal(err)
	}
	if s, ok, err := d.State(app); err != nil || !ok || s.Error != "HTTP 502" {
		t.Fatalf("State after SetError = %+v, %v, %v", s, ok, err)
	}
	if _, ok, err := d.Item(app, 1); err != nil || !ok {
		t.Fatalf("Item after SetError = %v, %v, want kept", ok, err)
	}
	feed := Feed{Name: "issues", URL: "repos/o/app/issues", ETag: `W/"e1"`, Mark: "2026-01-02T03:04:05Z"}
	if err := d.Save(app, nil, nil, &Refresh{Feeds: []Feed{feed}, At: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	s, _, err := d.State(app)
	if err != nil || s.Error != "" || !s.Refreshed.Equal(t0.Add(time.Hour)) {
		t.Errorf("State after a refresh = %+v, %v, want no error", s, err)
	}
	feeds, err := d.Feeds(app)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]Feed{"issues": feed}; !reflect.DeepEqual(feeds, want) {
		t.Errorf("Feeds = %+v, want %+v", feeds, want)
	}
	prs, err := d.OpenPRs(app)
	if err != nil {
		t.Fatal(err)
	}
	if len(prs) != 1 || prs[0].Number != 5 || prs[0].Head.SHA != "abc" || len(prs[0].Head.Checks) != 1 {
		t.Errorf("OpenPRs = %+v, want #5 with its head", prs)
	}
}

func TestSearch(t *testing.T) {
	t.Parallel()
	d := filled(t)
	save(t, d, app,
		Item{Number: 7, State: "OPEN", Title: "100% done", Labels: []string{"bot-sessions"}},
		Item{Number: 8, State: "OPEN", Title: "100 done", Labels: []string{"bug"}, Comments: []gh.ItemComment{{Body: "A WIDGET broke"}}},
	)
	numbers := func(items []Item) []int {
		var ns []int
		for _, it := range items {
			ns = append(ns, it.Number)
		}
		return ns
	}
	for _, tc := range []struct {
		keywords []string
		state    string
		prs      bool
		noLabels []string
		want     []int
	}{
		{[]string{"100%"}, "all", false, nil, []int{7}},
		{[]string{"100"}, "all", false, nil, []int{8, 7}},
		{[]string{"widget"}, "all", false, nil, []int{8}},
		{[]string{"100", "widget"}, "all", false, nil, []int{8}},
		{[]string{"o"}, "closed", false, nil, []int{4}},
		{nil, "open", true, nil, []int{5}},
		{nil, "closed", true, nil, []int{6}},
		{[]string{"100"}, "all", false, []string{"BOT-SESSIONS"}, []int{8}},
		{[]string{"100"}, "all", false, []string{"bot-sessions", "bug"}, nil},
		{[]string{"100"}, "all", false, []string{"docs"}, []int{8, 7}},
	} {
		items, err := d.Search(app, tc.keywords, tc.state, tc.prs, tc.noLabels)
		if err != nil {
			t.Fatal(err)
		}
		if got := numbers(items); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Search(%q, %s, prs %v, no labels %q) = %v, want %v", tc.keywords, tc.state, tc.prs, tc.noLabels, got, tc.want)
		}
	}
	items, err := d.Search(app, []string{"first"}, "all", false, nil)
	if err != nil || len(items) != 1 || len(items[0].BlockedBy) != 2 || items[0].Parent == nil {
		t.Errorf("Search(first) = %+v, %v, want #1 with its parent and blockers", items, err)
	}
}
