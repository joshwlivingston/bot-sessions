package ghcopy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
)

// TestMain runs the test binary as gh when GHCOPY_FAKE_GH names an answers
// file. The fake gh logs each request's path and ETag, and prints the
// answer for the path and the ETag it was sent.
func TestMain(m *testing.M) {
	if file := os.Getenv("GHCOPY_FAKE_GH"); file != "" {
		os.Exit(fakeGh(file, os.Args[1:]))
	}
	os.Exit(m.Run())
}

func fakeGh(file string, args []string) int {
	path, etag := args[len(args)-1], ""
	for i, a := range args {
		if a == "-H" {
			etag = strings.TrimPrefix(args[i+1], "If-None-Match: ")
		}
	}
	log, _ := os.OpenFile(file+".log", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	fmt.Fprintf(log, "%s|%s\n", path, etag)
	log.Close()
	var answers map[string]string
	b, _ := os.ReadFile(file)
	_ = json.Unmarshal(b, &answers)
	out, ok := answers[path+"|"+etag]
	if !ok {
		fmt.Fprintf(os.Stderr, "no answer for %s|%s", path, etag)
		return 1
	}
	fmt.Print(out)
	return 0
}

// hub is a fake GitHub: REST answers through the fake gh, and GraphQL
// answers from nodes.
type hub struct {
	t       *testing.T
	file    string
	answers map[string]string
	nodes   map[string]map[int]map[string]any
	failing map[string]bool
	// reads logs each GraphQL read as REPO:N,N or REPO:all.
	reads []string
	f     Refresher
}

func newHub(t *testing.T) *hub {
	h := &hub{t: t, file: filepath.Join(t.TempDir(), "answers.json"), answers: map[string]string{},
		nodes: map[string]map[int]map[string]any{}, failing: map[string]bool{}}
	g := gh.GH{
		Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], args...)
			cmd.Env = append(os.Environ(), "GHCOPY_FAKE_GH="+h.file)
			return cmd
		},
		GraphQL: h.graphQL,
	}
	h.f = Refresher{DB: openTest(t), GH: g, Now: func() time.Time { return t0 }}
	return h
}

func issueNode(n int, state, title string, blockedBy ...Ref) map[string]any {
	refs := []any{}
	for _, r := range blockedBy {
		refs = append(refs, map[string]any{"number": r.Number, "state": r.State, "repository": map[string]any{"nameWithOwner": r.Repository.NameWithOwner}})
	}
	return map[string]any{"__typename": "Issue", "number": n, "state": state, "title": title, "blockedBy": map[string]any{"nodes": refs}}
}

func prNode(n int, state, sha, mergeable string) map[string]any {
	return map[string]any{"__typename": "PullRequest", "number": n, "state": state, "title": "pr", "headRefName": "b", "headRefOid": sha, "mergeable": mergeable}
}

func (h *hub) set(r Repo, nodes ...map[string]any) {
	if h.nodes[r.Name] == nil {
		h.nodes[r.Name] = map[int]map[string]any{}
	}
	for _, n := range nodes {
		h.nodes[r.Name][n["number"].(int)] = n
	}
}

var aliasRE = regexp.MustCompile(`n(\d+): issueOrPullRequest`)

func (h *hub) graphQL(_ context.Context, _, repo, query string, _ map[string]string) ([]byte, error) {
	name := strings.TrimPrefix(repo, "github.com/")
	if h.failing[name] {
		return nil, errors.New("gh api graphql: HTTP 502")
	}
	fields := map[string]any{"nameWithOwner": name}
	if m := aliasRE.FindAllStringSubmatch(query, -1); m != nil {
		var numbers []string
		for _, sub := range m {
			var n int
			_, _ = fmt.Sscan(sub[1], &n)
			numbers = append(numbers, sub[1])
			if node, ok := h.nodes[name][n]; ok {
				fields["n"+sub[1]] = node
			} else {
				fields["n"+sub[1]] = nil
			}
		}
		h.reads = append(h.reads, name+":"+strings.Join(numbers, ","))
	} else {
		field, kind := "issues", "Issue"
		if strings.Contains(query, "pullRequests(first") {
			field, kind = "pullRequests", "PullRequest"
		} else {
			h.reads = append(h.reads, name+":all")
		}
		nodes := []any{}
		for _, n := range slices.Sorted(maps.Keys(h.nodes[name])) {
			if node := h.nodes[name][n]; node["__typename"] == kind {
				nodes = append(nodes, node)
			}
		}
		fields[field] = map[string]any{"pageInfo": map[string]any{"hasNextPage": false}, "nodes": nodes}
	}
	return json.Marshal(map[string]any{"data": map[string]any{"repository": fields}})
}

// feed sets the answer to the feed's request with etag: 304 when body is
// empty, and otherwise 200 with body and the ETag next.
func (h *hub) feed(r Repo, feed, etag, body, next string) {
	answer := "HTTP/2.0 304 Not Modified\r\n\r\n"
	if body != "" {
		answer = fmt.Sprintf("HTTP/2.0 200 OK\r\nEtag: %s\r\n\r\n%s", next, body)
	}
	h.answers[feedURL(r, feed)+"|"+etag] = answer
	h.save()
}

// save writes the answers file that the fake gh reads.
func (h *hub) save() {
	b, err := json.Marshal(h.answers)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.file, b, 0o644); err != nil {
		h.t.Fatal(err)
	}
}

// quiet makes every feed of r answer 304 to the ETag e1.
func (h *hub) quiet(r Repo, tracked bool) {
	h.feed(r, IssuesFeed, "e1", "", "")
	h.feed(r, EventsFeed, "e1", "", "")
	if tracked {
		h.feed(r, RunsFeed, "e1", "", "")
	}
}

func (h *hub) requests() []string {
	b, _ := os.ReadFile(h.file + ".log")
	return strings.Fields(string(b))
}

func (h *hub) pass() {
	h.t.Helper()
	if err := h.f.Pass(context.Background()); err != nil {
		h.t.Fatal(err)
	}
}

// filledHub has app tracked and filled, with lib referenced by app#1, and
// every feed's ETag e1.
func filledHub(t *testing.T) *hub {
	h := newHub(t)
	h.set(app, issueNode(1, "OPEN", "one", gh.Ref("o/lib", 9, "OPEN")), issueNode(2, "OPEN", "two"), prNode(5, "OPEN", "sha5", "MERGEABLE"), prNode(6, "OPEN", "sha6", "MERGEABLE"))
	h.set(lib, issueNode(8, "OPEN", "eight"), issueNode(9, "OPEN", "nine"))
	for _, f := range []string{IssuesFeed, EventsFeed, RunsFeed} {
		h.feed(app, f, "", `[]`, "e1")
		h.feed(lib, f, "", `[]`, "e1")
	}
	h.feed(app, RunsFeed, "", `{"workflow_runs":[]}`, "e1")
	if err := h.f.DB.Track(app); err != nil {
		t.Fatal(err)
	}
	h.pass()
	h.reads = nil
	os.Remove(h.file + ".log")
	return h
}

func (h *hub) state(r Repo, n int) string {
	it, ok, err := h.f.DB.Item(r, n)
	if err != nil || !ok {
		h.t.Fatalf("Item(%s#%d) = %v, %v", r, n, ok, err)
	}
	return it.State
}

func TestFillReadsTrackedAndReferenced(t *testing.T) {
	t.Parallel()
	h := filledHub(t)
	if got := h.state(lib, 9); got != "OPEN" {
		t.Errorf("lib#9 = %s, want OPEN", got)
	}
	if _, ok, _ := h.f.DB.Item(lib, 8); ok {
		t.Error("the fill read lib#8, which nothing references")
	}
}

func TestQuietPassReadsNothing(t *testing.T) {
	t.Parallel()
	h := filledHub(t)
	h.quiet(app, true)
	h.quiet(lib, false)
	before, _ := h.f.DB.Generation()
	h.pass()
	after, _ := h.f.DB.Generation()
	if len(h.reads) != 0 || after != before {
		t.Errorf("quiet pass read %v and moved the generation from %d to %d", h.reads, before, after)
	}
	if got := h.state(app, 1); got != "OPEN" {
		t.Errorf("app#1 = %s, want OPEN", got)
	}
	want := []string{
		feedURL(app, IssuesFeed) + "|e1", feedURL(app, EventsFeed) + "|e1", feedURL(app, RunsFeed) + "|e1",
		feedURL(lib, IssuesFeed) + "|e1", feedURL(lib, EventsFeed) + "|e1",
	}
	if got := h.requests(); !reflect.DeepEqual(got, want) {
		t.Errorf("requests = %v, want %v", got, want)
	}
}

func TestEventsFeedReadsChangedIssues(t *testing.T) {
	t.Parallel()
	h := filledHub(t)
	h.quiet(lib, false)
	h.feed(app, IssuesFeed, "e1", "", "")
	h.feed(app, RunsFeed, "e1", "", "")
	h.feed(app, EventsFeed, "e1", `[{"id":10,"event":"blocked_by_added","issue":{"number":2}}]`, "e2")
	h.set(app, issueNode(2, "OPEN", "two", gh.Ref("o/app", 1, "OPEN")))
	// The first pass sets the events mark, and the second reads past it.
	h.pass()
	h.reads = nil
	h.feed(app, EventsFeed, "e2", `[{"id":11,"event":"blocked_by_added","issue":{"number":2}},{"id":10,"event":"blocked_by_added","issue":{"number":2}}]`, "e3")
	h.pass()
	if want := []string{"o/app:2"}; !reflect.DeepEqual(h.reads, want) {
		t.Errorf("reads = %v, want %v", h.reads, want)
	}
}

func TestMergedEventReadsOpenPullRequests(t *testing.T) {
	t.Parallel()
	h := filledHub(t)
	if err := h.f.DB.Track(other); err != nil {
		t.Fatal(err)
	}
	h.set(other, prNode(7, "OPEN", "sha7", "MERGEABLE"))
	for _, f := range []string{IssuesFeed, EventsFeed, RunsFeed} {
		h.feed(other, f, "", `[]`, "e1")
	}
	h.feed(other, RunsFeed, "", `{"workflow_runs":[]}`, "e1")
	h.quiet(app, true)
	h.quiet(lib, false)
	h.pass()
	h.quiet(other, true)
	h.quiet(lib, false)
	h.feed(app, IssuesFeed, "e1", "", "")
	h.feed(app, RunsFeed, "e1", "", "")
	h.feed(app, EventsFeed, "e1", `[{"id":5,"event":"closed","issue":{"number":2}}]`, "e2")
	h.pass()
	h.reads = nil
	h.set(app, prNode(5, "MERGED", "sha5", "UNKNOWN"), prNode(6, "OPEN", "sha6", "CONFLICTING"))
	h.feed(app, EventsFeed, "e2", `[{"id":6,"event":"merged","issue":{"number":5}}]`, "e3")
	h.pass()
	if want := []string{"o/app:5,6"}; !reflect.DeepEqual(h.reads, want) {
		t.Errorf("reads = %v, want %v", h.reads, want)
	}
	head, err := h.f.DB.PRHead(app, 6)
	if err != nil || head.Mergeable != "CONFLICTING" {
		t.Errorf("app#6 head = %+v, %v, want CONFLICTING", head, err)
	}
}

func TestQuietPassRereadsUnknownMergeable(t *testing.T) {
	t.Parallel()
	h := filledHub(t)
	h.set(app, prNode(6, "OPEN", "sha6", "UNKNOWN"))
	if err := h.f.Update(context.Background(), app, []int{6}); err != nil {
		t.Fatal(err)
	}
	h.set(app, prNode(6, "OPEN", "sha6", "MERGEABLE"))
	h.quiet(app, true)
	h.quiet(lib, false)
	h.reads = nil
	h.pass()
	if want := []string{"o/app:6"}; !reflect.DeepEqual(h.reads, want) {
		t.Errorf("reads = %v, want %v", h.reads, want)
	}
	head, err := h.f.DB.PRHead(app, 6)
	if err != nil || head.Mergeable != "MERGEABLE" {
		t.Errorf("app#6 head = %+v, %v, want MERGEABLE", head, err)
	}
	h.reads = nil
	h.pass()
	if len(h.reads) != 0 {
		t.Errorf("second quiet pass read %v, want nothing", h.reads)
	}
}

func TestRunsFeedReadsPullRequestWithThatHead(t *testing.T) {
	t.Parallel()
	h := filledHub(t)
	h.quiet(lib, false)
	h.feed(app, IssuesFeed, "e1", "", "")
	h.feed(app, EventsFeed, "e1", "", "")
	h.feed(app, RunsFeed, "e1", `{"workflow_runs":[{"head_sha":"sha0","updated_at":"2026-01-01T00:00:00Z"}]}`, "e2")
	h.pass()
	h.reads = nil
	h.feed(app, RunsFeed, "e2", `{"workflow_runs":[{"head_sha":"sha6","updated_at":"2026-01-01T00:05:00Z"},{"head_sha":"sha0","updated_at":"2026-01-01T00:00:00Z"}]}`, "e3")
	h.pass()
	if want := []string{"o/app:6"}; !reflect.DeepEqual(h.reads, want) {
		t.Errorf("reads = %v, want %v", h.reads, want)
	}
}

func TestReferencedRepositoryReadsOnlyReferencedNumbers(t *testing.T) {
	t.Parallel()
	h := filledHub(t)
	h.quiet(app, true)
	h.feed(lib, IssuesFeed, "e1", "", "")
	h.feed(lib, EventsFeed, "e1", `[{"id":3,"event":"labeled","issue":{"number":8}}]`, "e2")
	h.pass()
	h.reads = nil
	os.Remove(h.file + ".log")
	h.quiet(app, true)
	h.set(lib, issueNode(9, "CLOSED", "nine"))
	h.feed(lib, EventsFeed, "e2", `[{"id":5,"event":"closed","issue":{"number":9}},{"id":4,"event":"labeled","issue":{"number":8}}]`, "e3")
	h.pass()
	if want := []string{"o/lib:9"}; !reflect.DeepEqual(h.reads, want) {
		t.Errorf("reads = %v, want %v", h.reads, want)
	}
	if got := h.state(lib, 9); got != "CLOSED" {
		t.Errorf("lib#9 = %s, want CLOSED", got)
	}
	work, err := h.f.DB.OpenWork(app)
	if err != nil || work.Issues[0].BlockedBy.Nodes[0].State != "CLOSED" {
		t.Errorf("app#1's blocker = %+v, %v, want CLOSED", work.Issues, err)
	}
	for _, req := range h.requests() {
		if strings.HasPrefix(req, feedURL(lib, RunsFeed)) {
			t.Errorf("requested %s for a referenced repository", req)
		}
	}
}

func TestFailedRepositoryKeepsRowsAndPassGoesOn(t *testing.T) {
	t.Parallel()
	h := filledHub(t)
	h.feed(app, IssuesFeed, "e1", `[{"number":2,"updated_at":"2026-01-01T00:00:00Z"}]`, "e2")
	h.feed(app, EventsFeed, "e1", "", "")
	h.feed(app, RunsFeed, "e1", "", "")
	h.feed(lib, IssuesFeed, "e1", "", "")
	h.feed(lib, EventsFeed, "e1", `[{"id":5,"event":"closed","issue":{"number":9}}]`, "e2")
	h.set(lib, issueNode(9, "CLOSED", "nine"))
	h.failing["o/app"] = true
	err := h.f.Pass(context.Background())
	if err == nil || !strings.Contains(err.Error(), "refreshing github.com/o/app: gh api graphql: HTTP 502") {
		t.Fatalf("Pass error = %v", err)
	}
	s, _, _ := h.f.DB.State(app)
	if s.Error != "gh api graphql: HTTP 502" {
		t.Errorf("app's error = %q, want the failure without the repository", s.Error)
	}
	if got := h.state(app, 2); got != "OPEN" {
		t.Errorf("app#2 = %s, want kept", got)
	}
	if feeds, _ := h.f.DB.Feeds(app); feeds[IssuesFeed].ETag != "e1" {
		t.Errorf("app's issues ETag = %q, want e1 kept", feeds[IssuesFeed].ETag)
	}
	if got := h.state(lib, 9); got != "CLOSED" {
		t.Errorf("lib#9 = %s, want CLOSED after app failed", got)
	}
}

func TestUpdate(t *testing.T) {
	t.Parallel()
	h := filledHub(t)
	h.set(app, issueNode(2, "CLOSED", "two"))
	delete(h.nodes["o/app"], 1)
	if err := h.f.Update(context.Background(), app, []int{1, 2}); err != nil {
		t.Fatal(err)
	}
	if got := h.state(app, 2); got != "CLOSED" {
		t.Errorf("app#2 = %s, want CLOSED", got)
	}
	if _, ok, _ := h.f.DB.Item(app, 1); ok {
		t.Error("app#1, which names nothing now, kept its row")
	}
}

func TestNewReferenceReadsQuietNumber(t *testing.T) {
	t.Parallel()
	h := filledHub(t)
	h.quiet(lib, false)
	h.feed(app, EventsFeed, "e1", "", "")
	h.feed(app, RunsFeed, "e1", "", "")
	h.feed(app, IssuesFeed, "e1", `[{"number":2,"updated_at":"2026-01-01T00:00:00Z"}]`, "e2")
	h.set(app, issueNode(2, "OPEN", "two", gh.Ref("o/lib", 8, "OPEN")))
	h.pass()
	if want := []string{"o/app:2", "o/lib:8"}; !reflect.DeepEqual(h.reads, want) {
		t.Errorf("reads = %v, want %v", h.reads, want)
	}
	if got := h.state(lib, 8); got != "OPEN" {
		t.Errorf("lib#8 = %s, want OPEN", got)
	}
}

func TestTrackingReferencedRepositoryFillsIt(t *testing.T) {
	t.Parallel()
	h := filledHub(t)
	if err := h.f.DB.Track(lib); err != nil {
		t.Fatal(err)
	}
	if ok, err := h.f.DB.Filled(lib); err != nil || ok {
		t.Errorf("Filled(lib) after Track = %v, %v, want false", ok, err)
	}
	h.quiet(app, true)
	h.feed(lib, RunsFeed, "", `{"workflow_runs":[]}`, "e1")
	h.pass()
	if want := []string{"o/lib:all"}; !reflect.DeepEqual(h.reads, want) {
		t.Errorf("reads = %v, want %v", h.reads, want)
	}
	if got := h.state(lib, 8); got != "OPEN" {
		t.Errorf("lib#8 = %s, want OPEN after the fill", got)
	}
}

func TestTruncatedFeedFillsRepository(t *testing.T) {
	t.Parallel()
	h := filledHub(t)
	h.quiet(lib, false)
	h.feed(app, EventsFeed, "e1", "", "")
	h.feed(app, RunsFeed, "e1", "", "")
	// The fill saw an empty feed, so it saved no mark, and every entry is
	// new. A second page holds more than one pass reads.
	h.answers[feedURL(app, IssuesFeed)+"|e1"] = "HTTP/2.0 200 OK\r\nEtag: e2\r\nLink: <https://api.github.com/next>; rel=\"next\"\r\n\r\n" + `[{"number":2,"updated_at":"2026-01-01T00:00:00Z"}]`
	h.save()
	h.pass()
	if want := []string{"o/app:all"}; !reflect.DeepEqual(h.reads, want) {
		t.Errorf("reads = %v, want %v", h.reads, want)
	}
}

func TestGoneReferenceStaysUnread(t *testing.T) {
	t.Parallel()
	h := filledHub(t)
	h.quiet(lib, false)
	h.feed(app, EventsFeed, "e1", "", "")
	h.feed(app, RunsFeed, "e1", "", "")
	h.feed(app, IssuesFeed, "e1", `[{"number":2,"updated_at":"2026-01-01T00:00:00Z"}]`, "e2")
	h.set(app, issueNode(2, "OPEN", "two", gh.Ref("o/lib", 77, "OPEN")))
	h.pass()
	if want := []string{"o/app:2", "o/lib:77"}; !reflect.DeepEqual(h.reads, want) {
		t.Errorf("first pass reads = %v, want %v", h.reads, want)
	}
	h.reads = nil
	h.feed(app, IssuesFeed, "e2", "", "")
	before, _ := h.f.DB.Generation()
	h.pass()
	after, _ := h.f.DB.Generation()
	if len(h.reads) != 0 || after != before {
		t.Errorf("second pass read %v and moved the generation from %d to %d", h.reads, before, after)
	}
}

// page sets the answer to url with etag: 200 with body, and a next link
// when next is set.
func (h *hub) page(url, etag, body, next string) {
	answer := "HTTP/2.0 200 OK\r\nEtag: p\r\n"
	if next != "" {
		answer += "Link: <" + next + ">; rel=\"next\"\r\n"
	}
	h.answers[url+"|"+etag] = answer + "\r\n" + body
	h.save()
}

func TestIssuesFeedStopsAtPageWithOldEntries(t *testing.T) {
	t.Parallel()
	h := filledHub(t)
	h.quiet(lib, false)
	h.feed(app, EventsFeed, "e1", "", "")
	h.feed(app, RunsFeed, "e1", "", "")
	h.feed(app, IssuesFeed, "e1", `[{"number":2,"updated_at":"2026-01-01T00:00:00Z"}]`, "e2")
	h.pass()
	h.reads = nil
	os.Remove(h.file + ".log")
	h.page(feedURL(app, IssuesFeed), "e2", `[{"number":1,"updated_at":"2026-01-01T00:05:00Z"},{"number":2,"updated_at":"2025-12-31T00:00:00Z"}]`, "https://api.github.com/issues2")
	h.pass()
	if want := []string{"o/app:1"}; !reflect.DeepEqual(h.reads, want) {
		t.Errorf("reads = %v, want %v", h.reads, want)
	}
	for _, req := range h.requests() {
		if strings.HasPrefix(req, "https://api.github.com/issues2") {
			t.Errorf("requested the second page: %s", req)
		}
	}
}

func TestRunsFeedReadsPageAfterOldEntry(t *testing.T) {
	t.Parallel()
	h := filledHub(t)
	h.quiet(lib, false)
	h.feed(app, IssuesFeed, "e1", "", "")
	h.feed(app, EventsFeed, "e1", "", "")
	h.feed(app, RunsFeed, "e1", `{"workflow_runs":[{"head_sha":"sha0","updated_at":"2026-01-01T00:00:00Z"}]}`, "e2")
	h.pass()
	h.reads = nil
	// The first page's last run is older than the mark, and a rerun of an
	// older run on the second page is newer.
	h.page(feedURL(app, RunsFeed), "e2", `{"workflow_runs":[{"head_sha":"sha0","updated_at":"2026-01-01T00:01:00Z"},{"head_sha":"old","updated_at":"2025-12-01T00:00:00Z"}]}`, "https://api.github.com/runs2")
	h.page("https://api.github.com/runs2", "", `{"workflow_runs":[{"head_sha":"sha6","updated_at":"2026-01-01T00:02:00Z"}]}`, "")
	h.pass()
	if want := []string{"o/app:6"}; !reflect.DeepEqual(h.reads, want) {
		t.Errorf("reads = %v, want %v", h.reads, want)
	}
}

func checkRun(name, conclusion, run, started string) map[string]any {
	return map[string]any{"__typename": "CheckRun", "name": name, "status": "COMPLETED", "conclusion": conclusion, "startedAt": started,
		"detailsUrl": "https://github.com/o/app/actions/runs/" + run + "/job/1",
		"checkSuite": map[string]any{"workflowRun": map[string]any{"workflow": map[string]any{"name": "ci"}}}}
}

// logRequests are the fake gh's requests other than feeds: the runs whose
// logs it was asked for.
func (h *hub) logRequests() []string {
	return slices.DeleteFunc(h.requests(), func(r string) bool { return strings.HasPrefix(r, "repos/") })
}

func (h *hub) log(run string) (string, bool) {
	h.t.Helper()
	log, ok, err := h.f.DB.Log(app, run)
	if err != nil {
		h.t.Fatal(err)
	}
	return log.Text, ok
}

func TestRefreshSavesFailedRunLogs(t *testing.T) {
	t.Parallel()
	h := filledHub(t)
	h.quiet(lib, false)
	h.feed(app, IssuesFeed, "e1", "", "")
	h.feed(app, EventsFeed, "e1", "", "")
	head := func(started string) {
		node := prNode(6, "OPEN", "sha6", "MERGEABLE")
		node["commits"] = map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": map[string]any{
			"contexts": map[string]any{"nodes": []any{checkRun("test", "FAILURE", "77", started), checkRun("vet", "FAILURE", "79", "2026-01-01T00:00:00Z"),
				checkRun("lint", "SUCCESS", "78", "2026-01-01T00:00:00Z")}}}}}}}
		h.set(app, node)
	}
	head("2026-01-01T00:00:00Z")
	h.answers["77|"] = "first attempt\n"
	h.feed(app, RunsFeed, "e1", `{"workflow_runs":[{"head_sha":"sha6","updated_at":"2026-01-01T00:05:00Z"}]}`, "e2")
	if err := h.f.Pass(context.Background()); err == nil || !strings.Contains(err.Error(), "reading the log of run 79") {
		t.Errorf("Pass error = %v, want the failed read of run 79", err)
	}
	if got := h.logRequests(); !reflect.DeepEqual(got, []string{"77|", "79|"}) {
		t.Errorf("log requests = %v, want [77| 79|]", got)
	}
	if log, ok := h.log("77"); !ok || log != "first attempt\n" {
		t.Errorf("Log(77) = %q, %v", log, ok)
	}
	for _, run := range []string{"78", "79"} {
		if _, ok := h.log(run); ok {
			t.Errorf("Log(%s) saved, want none", run)
		}
	}

	os.Remove(h.file + ".log")
	h.answers["79|"] = "vet failed\n"
	h.quiet(app, false)
	h.feed(app, RunsFeed, "e2", "", "")
	h.pass()
	if got := h.logRequests(); !reflect.DeepEqual(got, []string{"79|"}) {
		t.Errorf("second pass log requests = %v, want only the failed read again", got)
	}

	os.Remove(h.file + ".log")
	head("2026-01-01T01:00:00Z")
	h.answers["77|"] = "second attempt\n"
	h.feed(app, RunsFeed, "e2", `{"workflow_runs":[{"head_sha":"sha6","updated_at":"2026-01-01T01:05:00Z"}]}`, "e3")
	h.pass()
	if got := h.logRequests(); !reflect.DeepEqual(got, []string{"77|"}) {
		t.Errorf("rerun log requests = %v, want [77|]", got)
	}
	if log, _ := h.log("77"); log != "second attempt\n" {
		t.Errorf("Log(77) after the rerun = %q, want the second attempt", log)
	}

	h.set(app, prNode(6, "CLOSED", "sha6", "MERGEABLE"))
	h.feed(app, RunsFeed, "e3", "", "")
	h.feed(app, EventsFeed, "e1", `[{"id":9,"event":"closed","issue":{"number":6}}]`, "e2")
	h.pass()
	for _, run := range []string{"77", "79"} {
		if _, ok := h.log(run); ok {
			t.Errorf("Log(%s) after the pull request closed is saved, want it pruned", run)
		}
	}
}
