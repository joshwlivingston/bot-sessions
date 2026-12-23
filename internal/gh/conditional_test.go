package gh

import (
	"context"
	"reflect"
	"testing"
)

func TestConditional(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := stubGh("GH_TEST_STDOUT=HTTP/2.0 304 Not Modified\r\nEtag: W/\"new\"\r\n\r\n")
	a, err := g.Conditional(ctx, "github.com", "repos/o/r/issues", `W/"old"`)
	if want := (Answer{NotModified: true, ETag: `W/"old"`}); err != nil || !reflect.DeepEqual(a, want) {
		t.Errorf("Conditional on 304 = %+v, %v, want %+v", a, err, want)
	}
	g = stubGh("GH_TEST_STDOUT=HTTP/2.0 200 OK\r\nEtag: W/\"new\"\r\nLink: <https://api.github.com/x?page=2>; rel=\"next\", <https://api.github.com/x?page=9>; rel=\"last\"\r\n\r\n[{\"number\":1}]")
	a, err = g.Conditional(ctx, "github.com", "repos/o/r/issues", `W/"old"`)
	want := Answer{Body: []byte(`[{"number":1}]`), ETag: `W/"new"`, Next: "https://api.github.com/x?page=2"}
	if err != nil || !reflect.DeepEqual(a, want) {
		t.Errorf("Conditional on 200 = %+v, %v, want %+v", a, err, want)
	}
	g = stubGh("GH_TEST_STDOUT=HTTP/2.0 502 Bad Gateway\r\n\r\n{\"message\":\"down\"}", "GH_TEST_EXIT=1")
	if _, err := g.Conditional(ctx, "github.com", "repos/o/r/issues", ""); err == nil || err.Error() != `gh api repos/o/r/issues: HTTP 502: {"message":"down"}` {
		t.Errorf("Conditional on 502 error = %v", err)
	}
}

func TestConditionalWithoutStatusLine(t *testing.T) {
	t.Parallel()
	g := stubGh()
	_, err := g.Conditional(context.Background(), "ghe.example.com", "repos/o/r/issues", `W/"e"`)
	// The fake gh prints its arguments, which lack a status line.
	if want := `gh api repos/o/r/issues: the answer lacks an HTTP status line`; err == nil || err.Error() != want {
		t.Errorf("error = %v, want %q", err, want)
	}
}

func TestParseItems(t *testing.T) {
	t.Parallel()
	out := []byte(`{"data":{"repository":{"nameWithOwner":"o/r",
		"n1":{"__typename":"Issue","number":1,"state":"OPEN","title":"t","body":"b","labels":{"nodes":[{"name":"bug"}]},
			"comments":{"nodes":[{"author":null,"body":"c","url":"u","createdAt":"2026-01-01T00:00:00Z"}]},
			"timelineItems":{"updatedAt":"2026-01-02T00:00:00Z","nodes":[{"__typename":"BlockedByAddedEvent","createdAt":"2026-01-02T00:00:00Z","blockingIssue":{"number":3}}]},
			"parent":{"number":2,"state":"OPEN","repository":{"nameWithOwner":"o/r"}},
			"blockedBy":{"nodes":[{"number":3,"state":"CLOSED","repository":{"nameWithOwner":"o/r"}}]},"subIssues":{"nodes":[]}},
		"n2":{"__typename":"PullRequest","number":2,"state":"MERGED","title":"p","body":"","labels":{"nodes":[]},"comments":{"nodes":[]},
			"headRefName":"feat/x","headRefOid":"abc","headRepositoryOwner":{"login":"me"},"headRepository":{"name":"r"},"baseRefName":"main","mergeable":"UNKNOWN",
			"closingIssuesReferences":{"nodes":[{"number":1,"state":"OPEN","repository":{"nameWithOwner":"o/r"}}]},
			"commits":{"nodes":[{"commit":{"statusCheckRollup":{"contexts":{"nodes":[
				{"__typename":"CheckRun","name":"test","startedAt":"2026-01-01T00:00:00Z","status":"COMPLETED","conclusion":"FAILURE","detailsUrl":"d","checkSuite":{"workflowRun":{"workflow":{"name":"ci"}}}},
				{"__typename":"StatusContext","context":"lint","state":"SUCCESS","targetUrl":"s"}]}}}}]}},
		"n9":null}},
		"errors":[{"type":"NOT_FOUND","message":"no #9"}]}`)
	items, gone, err := parseItems(out, []int{1, 2, 9})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gone, []int{9}) || len(items) != 2 {
		t.Fatalf("parseItems = %d items, gone %v, want 2 and [9]", len(items), gone)
	}
	is, pr := items[0], items[1]
	if is.IsPR || is.Title != "t" || !reflect.DeepEqual(is.Labels, []string{"bug"}) || is.Comments[0].Author != "" || is.Parent.Number != 2 || is.BlockedBy[0].State != "CLOSED" {
		t.Errorf("issue = %+v", is)
	}
	if want := []Change{{Kind: "blocker added", At: *is.TimelineUpdatedAt, Subject: "#3"}}; !reflect.DeepEqual(is.Changes, want) {
		t.Errorf("issue changes = %+v, want %+v", is.Changes, want)
	}
	wantHead := Head{Branch: "feat/x", SHA: "abc", Repo: "me/r", Base: "main", Mergeable: "UNKNOWN", Checks: []Check{
		{Name: "test", Workflow: "ci", StartedAt: "2026-01-01T00:00:00Z", Status: "COMPLETED", Conclusion: "FAILURE", URL: "d"},
		{Name: "lint", State: "SUCCESS", URL: "s"},
	}}
	if !pr.IsPR || pr.State != "MERGED" || !reflect.DeepEqual(pr.Head, wantHead) || pr.Closes[0].Number != 1 {
		t.Errorf("pull request = %+v, want head %+v", pr, wantHead)
	}
}

func TestParseItemPage(t *testing.T) {
	t.Parallel()
	out := []byte(`{"data":{"repository":{"nameWithOwner":"o/r","issues":{"pageInfo":{"hasNextPage":true,"endCursor":"c2"},"nodes":[{"__typename":"Issue","number":4,"state":"CLOSED","title":"x"}]}}}}`)
	items, next, err := parseItemPage(out, "issues")
	if err != nil || next != "c2" || len(items) != 1 || items[0].Number != 4 || items[0].State != "CLOSED" {
		t.Errorf("parseItemPage = %+v, %q, %v", items, next, err)
	}
}
