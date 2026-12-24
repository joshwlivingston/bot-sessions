package gh

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gittest"
)

// TestMain runs the test binary as gh when GH_TEST_HELPER is set. The fake
// gh prints GH_TEST_STDOUT when it is set, and exits with GH_TEST_EXIT. Otherwise it prints its
// arguments and GH_REPO, prints a version for --version, prints its tokens
// for "tokens", and fails when its first argument is "fail". A developer's
// own TokenEnv is unset, so it can't change the tests.
func TestMain(m *testing.M) {
	os.Unsetenv(TokenEnv)
	if os.Getenv("GH_TEST_HELPER") == "1" {
		if out := os.Getenv("GH_TEST_STDOUT"); out != "" {
			fmt.Print(out)
			code, _ := strconv.Atoi(os.Getenv("GH_TEST_EXIT"))
			os.Exit(code)
		}
		args := os.Args[1:]
		if len(args) > 0 && args[0] == "fail" {
			fmt.Fprintln(os.Stderr, "HTTP 404: Not Found")
			os.Exit(1)
		}
		if len(args) > 0 && args[0] == "tokens" {
			fmt.Printf("GH_TOKEN=%s GH_ENTERPRISE_TOKEN=%s", os.Getenv("GH_TOKEN"), os.Getenv("GH_ENTERPRISE_TOKEN"))
			os.Exit(0)
		}
		if len(args) > 0 && args[0] == "--version" {
			fmt.Println("gh version 2.40.0 (2023-12-07)")
			os.Exit(0)
		}
		fmt.Printf("%s GH_REPO=%s", strings.Join(args, " "), os.Getenv("GH_REPO"))
		os.Exit(0)
	}
	os.Exit(gittest.Run(m.Run))
}

// stubGh runs the test binary as gh, with env added to its environment.
// GH_REPO starts empty, so the fake gh shows only the GH_REPO that a run
// passes.
func stubGh(env ...string) GH {
	return GH{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), append([]string{"GH_TEST_HELPER=1", "GH_REPO="}, env...)...)
		return cmd
	}}
}

// missingGh is a GH whose program is missing.
var missingGh = GH{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "gh-does-not-exist", args...)
}}

func TestCommandUsesGHPathEnv(t *testing.T) {
	t.Setenv(GHPathEnv, "")
	if got := (GH{}).command(context.Background(), "", "issue", "view").Args; !slices.Equal(got, []string{"gh", "issue", "view"}) {
		t.Errorf("without %s, args = %q, want gh issue view", GHPathEnv, got)
	}
	t.Setenv(GHPathEnv, os.Args[0])
	t.Setenv("GH_TEST_HELPER", "1")
	t.Setenv("GH_REPO", "")
	out, err := (GH{}).Output("", nil, "issue", "view")
	if want := "issue view GH_REPO="; err != nil || string(out) != want {
		t.Errorf("with %s, Output = %q, %v, want %q", GHPathEnv, out, err, want)
	}
}

func TestPass(t *testing.T) {
	t.Parallel()
	var stdout, stderr strings.Builder
	err := stubGh("GH_TOKEN=session").Pass("", strings.NewReader(""), &stdout, &stderr, "tokens")
	if want := "GH_TOKEN=session GH_ENTERPRISE_TOKEN="; err != nil || stdout.String() != want {
		t.Errorf("Pass = %q, %v, want %q without bot-sessions' token", stdout.String(), err, want)
	}
	err = stubGh().Pass("", nil, &stdout, &stderr, "fail")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || stderr.String() != "HTTP 404: Not Found\n" {
		t.Errorf("failing Pass = %v, stderr %q, want exit status 1 and gh's stderr", err, stderr.String())
	}
}

func TestQuery(t *testing.T) {
	t.Parallel()
	g := stubGh()
	out, err := g.Query(context.Background(), "ghe.example.com", "ghe.example.com/o/r", "Q", map[string]string{"cursor": "c1"})
	if want := "api --hostname ghe.example.com graphql -F owner={owner} -F name={repo} -f query=Q -f cursor=c1 GH_REPO=ghe.example.com/o/r"; err != nil || string(out) != want {
		t.Errorf("Query = %q, %v, want %q", out, err, want)
	}
	out, err = g.Query(context.Background(), "", "", "Q", nil)
	if want := "api graphql -F owner={owner} -F name={repo} -f query=Q GH_REPO="; err != nil || string(out) != want {
		t.Errorf("Query without a repository = %q, %v, want %q", out, err, want)
	}
}

func TestQueryQuotesExitStatusAndStderr(t *testing.T) {
	t.Parallel()
	stub := stubGh()
	g := GH{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		return stub.Command(ctx, dir, "fail")
	}}
	_, err := g.Query(context.Background(), "", "", "Q", nil)
	if want := "gh api graphql: exit status 1: HTTP 404: Not Found"; err == nil || err.Error() != want {
		t.Errorf("Query error = %v, want %q", err, want)
	}
}

func TestQueryUsesGraphQL(t *testing.T) {
	t.Parallel()
	g := GH{GraphQL: func(_ context.Context, host, repo, query string, _ map[string]string) ([]byte, error) {
		return []byte(host + " " + repo + " " + query), nil
	}}
	if out, err := g.Query(context.Background(), "h", "h/o/r", "Q", nil); err != nil || string(out) != "h h/o/r Q" {
		t.Errorf("Query with GraphQL set = %q, %v, want GraphQL's answer", out, err)
	}
}

func TestStream(t *testing.T) {
	t.Parallel()
	g := stubGh()
	var stdout, stderr strings.Builder
	if err := g.Stream("", []string{"GH_REPO=o/r"}, &stdout, &stderr, "pr", "merge"); err != nil || stdout.String() != "pr merge GH_REPO=o/r" {
		t.Errorf("Stream(pr merge) = %v, stdout %q, want pr merge GH_REPO=o/r", err, stdout.String())
	}
	stdout.Reset()
	err := g.Stream("", nil, &stdout, &stderr, "fail")
	if stderr.String() != "HTTP 404: Not Found\n" || stdout.String() != "" {
		t.Errorf("Stream(fail) stdout %q, stderr %q, want gh's stderr passed through", stdout.String(), stderr.String())
	}
	if err == nil || err.Error() != "exit status 1" {
		t.Errorf("Stream(fail) error = %v, want exit status 1", err)
	}
}

func TestOutputUsesBotSessionsToken(t *testing.T) {
	g := stubGh("GH_TOKEN=session", "GH_ENTERPRISE_TOKEN=")
	for _, tc := range []struct{ token, want string }{
		{"bot", "GH_TOKEN=bot GH_ENTERPRISE_TOKEN=bot"},
		{"", "GH_TOKEN=session GH_ENTERPRISE_TOKEN="},
	} {
		t.Run(tc.token, func(t *testing.T) {
			t.Setenv(TokenEnv, tc.token)
			if out, err := g.Output("", nil, "tokens"); err != nil || string(out) != tc.want {
				t.Errorf("Output(tokens) with %s=%q = %q, %v, want %q", TokenEnv, tc.token, out, err, tc.want)
			}
		})
	}
}

func TestOutput(t *testing.T) {
	t.Parallel()
	g := stubGh()
	out, err := g.Output("", []string{"GH_REPO=o/r"}, "pr", "list")
	if want := "pr list GH_REPO=o/r"; err != nil || string(out) != want {
		t.Errorf("Output(pr list) = %q, %v, want %q", out, err, want)
	}
	_, err = g.Output("", nil, "fail")
	if err == nil || err.Error() != "HTTP 404: Not Found" {
		t.Errorf("Output(fail) error = %v, want gh's stderr", err)
	}
	var ge *Error
	if !errors.As(err, &ge) || ge.Err.Error() != "exit status 1" {
		t.Errorf("Output(fail) error = %#v, want an *Error with exit status 1", err)
	}
}

func TestVersion(t *testing.T) {
	t.Parallel()
	if info, err := stubGh().Version(); err != nil || info.Line != "gh version 2.40.0 (2023-12-07)" || info.Number != "2.40.0" {
		t.Errorf("Version() = %+v, %v, want gh version 2.40.0", info, err)
	}
	if _, err := missingGh.Version(); err != ErrNotInstalled {
		t.Errorf("Version() without gh = %v, want %v", err, ErrNotInstalled)
	}
}

func TestCommitRuns(t *testing.T) {
	t.Parallel()
	var ran []string
	stub := stubGh(`GH_TEST_STDOUT=[{"databaseId":7,"workflowName":"ci","status":"completed","conclusion":"success","url":"https://x/runs/7","headBranch":"main","attempt":2}]`)
	g := GH{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		ran = args
		return stub.Command(ctx, dir, args...)
	}}
	runs, err := g.CommitRuns("", "github.com/o/r", "abc")
	if want := []Run{{ID: 7, Workflow: "ci", Status: "completed", Conclusion: "success", URL: "https://x/runs/7", HeadBranch: "main", Attempt: 2}}; err != nil || !reflect.DeepEqual(runs, want) {
		t.Errorf("CommitRuns = %+v, %v, want %+v", runs, err, want)
	}
	if want := "run list --commit abc --event push --limit 100 --json databaseId,workflowName,status,conclusion,url,headBranch,attempt"; strings.Join(ran, " ") != want {
		t.Errorf("gh %q, want %q", ran, want)
	}
}

func TestRun(t *testing.T) {
	t.Parallel()
	var cmd *exec.Cmd
	stub := stubGh(`GH_TEST_STDOUT={"databaseId":9,"workflowName":"release","status":"completed","conclusion":"failure","url":"https://x/runs/9","headBranch":"v1.0.0","attempt":1}`)
	g := GH{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		cmd = stub.Command(ctx, dir, args...)
		return cmd
	}}
	run, err := g.Run("", "github.com/o/r", 9)
	if want := (Run{ID: 9, Workflow: "release", Status: "completed", Conclusion: "failure", URL: "https://x/runs/9", HeadBranch: "v1.0.0", Attempt: 1}); err != nil || run != want {
		t.Errorf("Run = %+v, %v, want %+v", run, err, want)
	}
	if want := "run view 9 --json databaseId,workflowName,status,conclusion,url,headBranch,attempt"; strings.Join(cmd.Args[1:], " ") != want {
		t.Errorf("gh %q, want %q", cmd.Args[1:], want)
	}
	if got := cmd.Env[len(cmd.Env)-1]; got != "GH_REPO=github.com/o/r" {
		t.Errorf("last env entry = %q, want GH_REPO=github.com/o/r", got)
	}
	failing := stubGh("GH_TEST_STDOUT=x", "GH_TEST_EXIT=1")
	if _, err := failing.Run("", "github.com/o/r", 9); err == nil || !strings.HasPrefix(err.Error(), "gh run view: ") {
		t.Errorf("Run with a failing gh = %v, want an error naming gh run view", err)
	}
}

func TestRerunRun(t *testing.T) {
	t.Parallel()
	var cmd *exec.Cmd
	stub := stubGh()
	g := GH{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		cmd = stub.Command(ctx, dir, args...)
		return cmd
	}}
	if err := g.RerunRun("", "github.com/o/r", 4); err != nil {
		t.Fatalf("RerunRun = %v", err)
	}
	if got := strings.Join(cmd.Args[1:], " "); got != "run rerun 4" {
		t.Errorf("gh %q, want run rerun 4", got)
	}
	if got := cmd.Env[len(cmd.Env)-1]; got != "GH_REPO=github.com/o/r" {
		t.Errorf("last env entry = %q, want GH_REPO=github.com/o/r", got)
	}
	failing := stubGh("GH_TEST_STDOUT=x", "GH_TEST_EXIT=1")
	if err := failing.RerunRun("", "github.com/o/r", 4); err == nil || !strings.HasPrefix(err.Error(), "gh run rerun: ") {
		t.Errorf("RerunRun with a failing gh = %v, want an error naming gh run rerun", err)
	}
}

func TestOutputMissingGh(t *testing.T) {
	t.Parallel()
	out, err := missingGh.Output("", nil, "pr", "list")
	if !errors.Is(err, ErrNotInstalled) || out != nil {
		t.Errorf("Output without gh = %q, %v, want %v", out, err, ErrNotInstalled)
	}
	if _, err := missingGh.Query(context.Background(), "", "", "Q", nil); err != ErrNotInstalled {
		t.Errorf("Query without gh = %v, want %v", err, ErrNotInstalled)
	}
}

func TestChangeFieldsCountMentions(t *testing.T) {
	t.Parallel()
	types := strings.Fields(changeItemTypes)
	for _, mention := range []string{"CROSS_REFERENCED_EVENT", "REFERENCED_EVENT"} {
		if !slices.Contains(types, mention) {
			t.Errorf("changeItemTypes lacks %s", mention)
		}
	}
	for _, left := range []string{"SUBSCRIBED_EVENT", "UNSUBSCRIBED_EVENT", "ISSUE_COMMENT"} {
		if slices.Contains(types, left) {
			t.Errorf("changeItemTypes has %s", left)
		}
	}
}

func TestItemTimelineChanges(t *testing.T) {
	t.Parallel()
	out := `{"data":{"repository":{"nameWithOwner":"o/r","n7":{"__typename":"Issue","number":7,"fullDatabaseId":"3141592653","state":"OPEN",` +
		`"timelineItems":{"nodes":[` +
		`{"__typename":"LabeledEvent","createdAt":"2026-01-05T00:00:00Z","label":{"name":"bug"}},` +
		`{"__typename":"BlockedByAddedEvent","createdAt":"2026-01-07T00:00:00Z","blockingIssue":{"number":3}},` +
		`{"__typename":"CrossReferencedEvent","createdAt":"2026-01-10T00:00:00Z","source":{"__typename":"PullRequest","number":12,"repository":{"nameWithOwner":"o/r"}}},` +
		`{"__typename":"CrossReferencedEvent","createdAt":"2026-01-11T00:00:00Z","source":{"__typename":"Issue","number":4,"repository":{"nameWithOwner":"x/y"}}},` +
		`{"__typename":"ReferencedEvent","createdAt":"2026-01-12T00:00:00Z","commit":{"abbreviatedOid":"abc1234"}},` +
		`{"__typename":"RenamedTitleEvent","createdAt":"2026-01-13T00:00:00Z","previousTitle":"A","currentTitle":"B"},` +
		`{"__typename":"AddedToProjectV2Event","createdAt":"2026-01-14T00:00:00Z"}` +
		`]}}}}}`
	items, _, err := parseItems([]byte(out), []int{7})
	if err != nil || len(items) != 1 {
		t.Fatalf("parseItems = %+v, %v", items, err)
	}
	if got := items[0].ID; got != "3141592653" {
		t.Errorf("ID = %q, want 3141592653", got)
	}
	day := func(d int) time.Time { return time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC) }
	want := []Change{
		{"label added", day(5), "bug"},
		{"blocker added", day(7), "#3"},
		{"mentioned in", day(10), "pull request #12"},
		{"mentioned in", day(11), "issue x/y#4"},
		{"mentioned in", day(12), "commit abc1234"},
		{"title changed", day(13), `"A" to "B"`},
		{"added to project v2", day(14), ""},
	}
	if got := items[0].Changes; !reflect.DeepEqual(got, want) {
		t.Errorf("changes = %v, want %v", got, want)
	}
}

func TestItemViewFields(t *testing.T) {
	t.Parallel()
	out := `{"data":{"repository":{"nameWithOwner":"o/r","n7":{"__typename":"PullRequest","number":7,"state":"OPEN",` +
		`"author":{"login":"ann"},"url":"https://github.com/o/r/pull/7","createdAt":"2026-01-02T00:00:00Z","updatedAt":"2026-01-03T00:00:00Z",` +
		`"milestone":{"title":"v1"},"labels":{"nodes":[{"name":"zeta"},{"name":"Alpha"}]},` +
		`"assignees":{"nodes":[{"login":"bob"},{"login":"cy"}]},` +
		`"projectItems":{"nodes":[{"project":{"title":"Board"},"status":{"name":"Doing"}},{"project":{"title":"Plain"},"status":null}]},` +
		`"comments":{"totalCount":120,"nodes":[]},` +
		`"isDraft":true,"additions":10,"deletions":3,"autoMergeRequest":{"mergeMethod":"SQUASH","enabledBy":{"login":"ann"}},` +
		`"reviewRequests":{"nodes":[{"requestedReviewer":{"__typename":"User","login":"dee"}},{"requestedReviewer":{"__typename":"Team","organization":{"login":"o"},"slug":"core"}},{"requestedReviewer":null}]},` +
		`"reviews":{"nodes":[{"author":{"login":"eve"},"state":"APPROVED"},{"author":null,"state":"COMMENTED"}]},` +
		`"commits":{"nodes":[{"commit":{"statusCheckRollup":{"contexts":{"nodes":[` +
		`{"__typename":"CheckRun","name":"test","startedAt":"2026-01-02T00:00:00Z","completedAt":"2026-01-02T00:01:00Z","status":"COMPLETED","conclusion":"SUCCESS","detailsUrl":"d","checkSuite":{"workflowRun":{"event":"pull_request","workflow":{"name":"CI"}}}},` +
		`{"__typename":"StatusContext","context":"ext","state":"PENDING","targetUrl":"t","description":"waiting"}` +
		`]}}}}]}}}}}`
	items, _, err := parseItems([]byte(out), []int{7})
	if err != nil || len(items) != 1 {
		t.Fatalf("parseItems = %+v, %v", items, err)
	}
	it := items[0]
	want := Item{Number: 7, IsPR: true, State: "OPEN", Author: "ann", URL: "https://github.com/o/r/pull/7",
		CreatedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC),
		Milestone: "v1", Labels: []string{"zeta", "Alpha"}, Assignees: []string{"bob", "cy"},
		Projects:     []Project{{Title: "Board", Status: "Doing"}, {Title: "Plain"}},
		CommentCount: 120, IsDraft: true, Additions: 10, Deletions: 3,
		AutoMerge:      &AutoMerge{EnabledBy: "ann", Method: "SQUASH"},
		ReviewRequests: []string{"dee", "o/core"},
		Reviews:        []Review{{Author: "eve", State: "APPROVED"}, {State: "COMMENTED"}},
		Head: Head{Checks: []Check{
			{Name: "test", Workflow: "CI", Event: "pull_request", StartedAt: "2026-01-02T00:00:00Z", CompletedAt: "2026-01-02T00:01:00Z", Status: "COMPLETED", Conclusion: "SUCCESS", URL: "d"},
			{Name: "ext", State: "PENDING", URL: "t", Description: "waiting"},
		}}}
	if !reflect.DeepEqual(it, want) {
		t.Errorf("item =\n%+v\nwant\n%+v", it, want)
	}
}

func TestIssueFieldsNameEveryType(t *testing.T) {
	t.Parallel()
	q := issueFragment
	types := map[string]bool{}
	for _, it := range strings.Fields(changeItemTypes) {
		name := timelineTypeName(it)
		types[name] = true
		if !strings.Contains(q, "... on "+name+" { createdAt ") {
			t.Errorf("issueFragment lacks a fragment for %s", name)
		}
	}
	for name := range changeSubjects {
		if !types[name] {
			t.Errorf("changeSubjects names %s, which changeItemTypes lacks", name)
		}
	}
	for name := range changeKinds {
		if !types[name] {
			t.Errorf("changeKinds names %s, which changeItemTypes lacks", name)
		}
	}
	if got := timelineTypeName("ADDED_TO_PROJECT_V2_EVENT"); got != "AddedToProjectV2Event" {
		t.Errorf("timelineTypeName = %q, want AddedToProjectV2Event", got)
	}
}

func TestParseItemsErrors(t *testing.T) {
	t.Parallel()
	noRepo := `{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","path":["repository"],"message":"Could not resolve to a Repository"}]}`
	if got, _, err := parseItems([]byte(noRepo), []int{20}); err == nil || err.Error() != "the gh api graphql output names no repository" {
		t.Errorf("parseItems = %v, %v, want the missing repository error", got, err)
	}
	forbidden := `{"data":{"repository":{"nameWithOwner":"o/app","n20":null}},"errors":[{"type":"FORBIDDEN","path":["repository","n20"],"message":"Resource not accessible by integration"}]}`
	if got, _, err := parseItems([]byte(forbidden), []int{20}); err == nil || err.Error() != "gh api graphql: Resource not accessible by integration" {
		t.Errorf("parseItems = %v, %v, want the FORBIDDEN error", got, err)
	}
}

func TestHeadCI(t *testing.T) {
	t.Parallel()
	h := Head{Checks: []Check{
		{Name: "test (windows)", Status: "COMPLETED", Conclusion: "FAILURE", URL: "https://github.com/o/r/actions/runs/77/job/8"},
		{Name: "lint", Workflow: "CI", Status: "COMPLETED", Conclusion: "FAILURE", StartedAt: "2026-01-01T00:00:00Z"},
		{Name: "lint", Workflow: "CI", Status: "COMPLETED", Conclusion: "SUCCESS", StartedAt: "2026-01-02T00:00:00Z"},
		{Name: "vet", Workflow: "CI", Status: "COMPLETED", Conclusion: "FAILURE", StartedAt: "2026-01-01T00:00:00Z"},
		{Name: "vet", Workflow: "CI", Status: "QUEUED", StartedAt: "0001-01-01T00:00:00Z"},
		{Name: "build", Workflow: "CI", Status: "QUEUED"},
		{Name: "build", Workflow: "CI", Status: "COMPLETED", Conclusion: "FAILURE", StartedAt: "2026-01-01T00:00:00Z"},
		{Name: "docs", Status: "COMPLETED", Conclusion: "SKIPPED"},
		{Name: "test (ubuntu)", Status: "IN_PROGRESS"},
		{Name: "ci/external", State: "ERROR", URL: "https://ci.example/1"},
		{Name: "ci/pending", State: "PENDING"},
	}}
	running, failed := h.CI()
	if got := CheckNames(running); got != "build, ci/pending, test (ubuntu), vet" {
		t.Errorf("running = %q, want \"build, ci/pending, test (ubuntu), vet\"", got)
	}
	if got := CheckNames(failed); got != "ci/external, test (windows)" {
		t.Errorf("failed = %q, want \"ci/external, test (windows)\"", got)
	}
	if len(failed) != 2 {
		t.Fatalf("failed = %v, want two checks", failed)
	}
	if got := []string{failed[0].RunID(), failed[1].RunID()}; !slices.Equal(got, []string{"", "77"}) {
		t.Errorf("run ids = %q, want [\"\" 77]", got)
	}
	passed := Head{Checks: []Check{{Name: "lint", Status: "COMPLETED", Conclusion: "NEUTRAL"}, {Name: "ci", State: "SUCCESS"}}}
	if running, failed := passed.CI(); running != nil || failed != nil {
		t.Errorf("CI() with every check passed = %v, %v, want none", running, failed)
	}
}

func TestReadJSONQuotesExitStatusAndStderr(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	g := GH{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "nosuchref")
		cmd.Dir = dir
		return cmd
	}}
	var v []int
	err := g.readJSON(dir, "github.com/o/r", &v, "pr", "list")
	if want := "gh pr list: exit status 128: fatal: Needed a single revision"; err == nil || err.Error() != want {
		t.Errorf("readJSON = %v, want %q", err, want)
	}
	g.Command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "git", "-c", "x.y=[1]", "config", "x.y")
	}
	if err := g.readJSON(dir, "github.com/o/r", &v, "pr", "list"); err != nil || len(v) != 1 || v[0] != 1 {
		t.Errorf("readJSON on success = %v, %v, want [1]", v, err)
	}
	g.Command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "git", "-c", "x.y=[", "config", "x.y")
	}
	if err := g.readJSON(dir, "github.com/o/r", &v, "pr", "list"); err == nil || err.Error() != "reading the gh pr list output: unexpected end of JSON input" {
		t.Errorf("readJSON on bad output = %v, want the reading error", err)
	}
}

func TestCreatedIssue(t *testing.T) {
	t.Parallel()
	number, url, ok := CreatedIssue([]byte("Creating issue in o/r\n\nhttps://github.com/o/r/issues/42\n"))
	if !ok || number != "42" || url != "https://github.com/o/r/issues/42" {
		t.Errorf("CreatedIssue = %q, %q, %v, want 42 and its URL", number, url, ok)
	}
	if number, _, ok := CreatedIssue([]byte("https://github.com/o/r/pull/43\n")); !ok || number != "43" {
		t.Errorf("CreatedIssue on a pull request URL = %q, %v, want 43", number, ok)
	}
	if number, url, ok := CreatedIssue([]byte("could not create the issue\n")); ok || number != "" || url != "" {
		t.Errorf("CreatedIssue without a URL = %q, %q, %v, want nothing", number, url, ok)
	}
}

func TestIssueID(t *testing.T) {
	t.Parallel()
	if got := IssueID([]byte("1084\n")); got != "1084" {
		t.Errorf("IssueID = %q, want 1084", got)
	}
}

func TestParseHeadPRs(t *testing.T) {
	t.Parallel()
	out := []byte(`[
		{"number":7,"state":"MERGED","url":"https://x/pull/7","headRefOid":"aaa","mergeCommit":{"oid":"bbb"},"headRepositoryOwner":{"login":"O"}},
		{"number":8,"state":"OPEN","url":"https://x/pull/8","headRefOid":"ccc","mergeCommit":null,"headRepositoryOwner":{"login":"o"}},
		{"number":9,"state":"OPEN","url":"https://x/pull/9","headRefOid":"ddd","mergeCommit":null,"headRepositoryOwner":{"login":"someone"}}
	]`)
	got, err := parseHeadPRs(out, "o")
	want := []HeadPR{
		{Number: 7, State: "MERGED", URL: "https://x/pull/7", HeadSHA: "aaa", MergeCommit: "bbb"},
		{Number: 8, State: "OPEN", URL: "https://x/pull/8", HeadSHA: "ccc"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("parseHeadPRs = %+v, %v, want %+v", got, err, want)
	}
}

func TestClosingIssuesNamesTheRepository(t *testing.T) {
	t.Parallel()
	var got []string
	g := GH{GraphQL: func(_ context.Context, host, repo, _ string, _ map[string]string) ([]byte, error) {
		got = []string{host, repo}
		return []byte(`{"data":{"repository":{"url":"https://h/o/r"}}}`), nil
	}}
	if url, _, err := g.ClosingIssues("h", "h/o/r", nil); err != nil || url != "https://h/o/r" || !reflect.DeepEqual(got, []string{"h", "h/o/r"}) {
		t.Errorf("ClosingIssues = %q, %v, queried %q", url, err, got)
	}
}

func TestParseClosingIssues(t *testing.T) {
	t.Parallel()
	out := []byte(`{"data":{"repository":{"url":"https://github.com/o/r",
		"p90":{"closingIssuesReferences":{"nodes":[{"number":81,"title":"Close the session","labels":{"nodes":[{"name":"bug"}]}}]}},
		"p88":{"closingIssuesReferences":{"nodes":[]}},
		"p95":null}}}`)
	url, issues, err := parseClosingIssues(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []ClosedIssue{{Number: 81, Title: "Close the session", Labels: []string{"bug"}}}
	if url != "https://github.com/o/r" || !reflect.DeepEqual(issues, want) {
		t.Errorf("parseClosingIssues = %q, %+v", url, issues)
	}
	if _, _, err := parseClosingIssues([]byte(`{"data":{"repository":null}}`)); err == nil || err.Error() != "the gh api graphql output names no repository" {
		t.Errorf("missing repository: err = %v", err)
	}
}

// probeAnswer is gh api --include's output for an answer, as GitHub sent it
// for a request with the body {}.
func probeAnswer(status, permission, body string) string {
	return "HTTP/2.0 " + status + "\n" +
		"Content-Type: application/json; charset=utf-8\r\n" +
		"X-Accepted-Github-Permissions: " + permission + "\r\n" +
		"\r\n" + body
}

func TestProbe(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, method, stdout string
		status               int
		message              string
	}{
		{"has write", "POST", probeAnswer("422 Unprocessable Entity", "issues=write", `{"message":"Invalid request.\n\n\"title\" wasn't supplied.","documentation_url":"https://docs.github.com/rest/issues/issues#create-an-issue","status":"422"}`), 422, "Invalid request.\n\n\"title\" wasn't supplied."},
		{"lacks write", "PUT", probeAnswer("403 Forbidden", "contents=write; workflows=write", `{"message":"Resource not accessible by personal access token","documentation_url":"https://docs.github.com/rest/repos/contents#create-or-update-file-contents","status":"403"}`), 403, "Resource not accessible by personal access token"},
		{"has read", "GET", probeAnswer("200 OK", "contents=read", `[{"sha":"14648b8"}]`), 200, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var args []string
			stub := stubGh("GH_TEST_STDOUT="+tc.stdout, "GH_TEST_EXIT=1")
			g := GH{Command: func(ctx context.Context, dir string, a ...string) *exec.Cmd {
				args = a
				return stub.Command(ctx, dir, a...)
			}}
			status, message, err := g.Probe(context.Background(), "github.com", tc.method, "repos/o/r/x", true)
			if err != nil || status != tc.status || message != tc.message {
				t.Errorf("Probe = %d, %q, %v, want %d, %q", status, message, err, tc.status, tc.message)
			}
			want := []string{"api", "--include", "--method", tc.method, "--hostname", "github.com", "repos/o/r/x"}
			if tc.method != "GET" {
				want = append(want, "--input", "-")
			}
			if !slices.Equal(args, want) {
				t.Errorf("gh args = %q, want %q", args, want)
			}
		})
	}
}

func TestProbeWithoutStatusLine(t *testing.T) {
	t.Parallel()
	stub := stubGh()
	g := GH{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		return stub.Command(ctx, dir, "fail")
	}}
	_, _, err := g.Probe(context.Background(), "github.com", "GET", "repos/o/r/commits", false)
	if want := "gh api repos/o/r/commits: exit status 1: HTTP 404: Not Found"; err == nil || err.Error() != want {
		t.Errorf("Probe error = %v, want %q", err, want)
	}
}

func TestProbeTokens(t *testing.T) {
	t.Setenv(TokenEnv, "bot")
	for _, tc := range []struct {
		session bool
		want    bool
	}{
		{session: true, want: false},
		{session: false, want: true},
	} {
		var cmd *exec.Cmd
		stub := stubGh("GH_TEST_STDOUT=" + probeAnswer("200 OK", "issues=read", "[]"))
		g := GH{Command: func(ctx context.Context, dir string, args ...string) *exec.Cmd {
			cmd = stub.Command(ctx, dir, args...)
			return cmd
		}}
		if _, _, err := g.Probe(context.Background(), "github.com", "GET", "repos/o/r/issues", tc.session); err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(cmd.Env, "GH_TOKEN=bot"); got != tc.want {
			t.Errorf("session %v: environment holds GH_TOKEN=bot = %v, want %v", tc.session, got, tc.want)
		}
	}
}

func TestLookPathOutsideSkipsShim(t *testing.T) {
	shim, real := t.TempDir(), t.TempDir()
	name := "gh"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, dir := range []string{shim, real} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+real)
	if got, err := LookPathOutside(shim); err != nil || got != filepath.Join(real, name) {
		t.Errorf("LookPathOutside = %q, %v, want the gh in %s", got, err, real)
	}
	t.Setenv("PATH", shim)
	if _, err := LookPathOutside(shim); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("LookPathOutside with only the shim = %v, want %v", err, ErrNotInstalled)
	}
}
