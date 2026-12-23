package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
	"github.com/joshwlivingston/bot-sessions/internal/keys"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// fakeStatusTools makes every tool look installed and gh signed in.
func fakeStatusTools(t *testing.T, e *env) {
	t.Helper()
	e.lookPath = func(file string) (string, error) { return file, nil }
	e.toolVersion, e.ghAuth = fakeVersions, ghSignedIn
}

// setPages makes e's loadRepo return one page per call, in order. Each page
// is a repoResponse.
func setPages(t *testing.T, e *env, pages ...[]byte) {
	t.Helper()
	fakeStatusTools(t, e)
	stubGhRepo(t, e)
	calls := 0
	e.loadRepo = func(*env, context.Context, string, string) (gh.Repo, error) {
		calls++
		if calls > len(pages) {
			t.Fatalf("loadRepo called %d times, want %d", calls, len(pages))
		}
		var resp repoResponse
		if err := json.Unmarshal(pages[calls-1], &resp); err != nil {
			return gh.Repo{}, err
		}
		r := resp.Data.Repository
		return gh.Repo{Name: r.NameWithOwner, Issues: r.Issues.Nodes, PRs: r.PullRequests.Nodes}, nil
	}
	setProjects(t, e, t.TempDir())
}

// stubGhRepo makes every remote name github.com/o/r, because a test remote
// is a local folder or missing.
func stubGhRepo(t *testing.T, e *env) {
	t.Helper()
	e.ghRepo = func(_ *env, root, remote string) (string, string, error) { return "github.com", "github.com/o/r", nil }
}

// repoResponse is one page of open issues and pull requests, as setPages
// reads it.
type repoResponse struct {
	Data struct {
		Repository struct {
			NameWithOwner string `json:"nameWithOwner"`
			Issues        struct {
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
				Nodes []gh.Issue `json:"nodes"`
			} `json:"issues"`
			PullRequests struct {
				Nodes []gh.PR `json:"nodes"`
			} `json:"pullRequests"`
		} `json:"repository"`
	} `json:"data"`
}

func setProjects(t *testing.T, e *env, dir string) {
	t.Helper()
	e.claude.ProjectsDir = func() string { return dir }
}

// writeTranscript writes a Claude Code transcript with one line per message.
func writeTranscript(t *testing.T, projects, folder string, messages ...map[string]any) {
	t.Helper()
	var lines []string
	for _, m := range messages {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	writeNested(t, filepath.Join(projects, folder, "session.jsonl"), strings.Join(lines, "\n")+"\n")
}

func userMessage(cwd string, content any) map[string]any {
	return map[string]any{
		"type":    "user",
		"cwd":     filepath.FromSlash(cwd),
		"message": map[string]any{"role": "user", "content": content},
	}
}

func TestStatusRecordedSessions(t *testing.T) {
	t.Parallel()
	for _, agent := range []string{"", "codex"} {
		for _, tc := range []struct {
			name, mode, group, note string
			change                  func(*session.Session)
		}{
			{"plan", "plan", "Planning", "session", nil},
			{"build", "build", "Building", "session", nil},
			{"review", "review", "Reviewing", "session", nil},
			{"blocked plan", "plan", "Planning", "session, blocked by #4", nil},
			{"pull request", "build", "Building", "PR #30", nil},
			{"starting", "plan", "Ready to plan", "unplanned", func(r *session.Session) { r.WrapperPID = 0 }},
			{"claimed", "plan", "Ready to plan", "unplanned", func(r *session.Session) { r.AgentPID = 0 }},
			{"failed", "plan", "Ready to plan", "unplanned, session failed", func(r *session.Session) { r.Error = "boom" }},
			{"stopped", "plan", "Ready to plan", "unplanned", func(r *session.Session) { r.WrapperPID = 1 << 30 }},
			{"child exited", "plan", "Ready to plan", "unplanned", func(r *session.Session) { r.AgentPID = 1 << 30 }},
			{"closing", "plan", "Ready to plan", "unplanned", func(r *session.Session) { r.ClosingPID, r.ClosingStarted = os.Getpid(), r.Started }},
			{"elsewhere", "plan", "Ready to plan", "unplanned", func(r *session.Session) { r.Worktree += "-other" }},
		} {
			t.Run(recordedAgent(agent)+" "+tc.name, func(t *testing.T) {
				e := testEnv(t, newRepo(t))
				setProjects(t, e, t.TempDir())
				var prs []gh.PR
				if tc.name == "pull request" {
					prs = []gh.PR{{Number: 30, ClosingIssuesReferences: gh.RefList{Nodes: []gh.IssueRef{ref(9, "OPEN")}}}}
				}
				nine := issue(9)
				if tc.name == "blocked plan" {
					nine = issue(9, blockedBy(ref(4, "OPEN")))
				}
				setRepo(t, e, []gh.Issue{nine}, prs)
				r := session.Session{Agent: agent, Issue: 9, Mode: tc.mode, Worktree: e.dir, WrapperPID: os.Getpid(), AgentPID: os.Getpid(), Started: time.Now()}
				if tc.change != nil {
					tc.change(&r)
				}
				addRecord(t, e, r)
				md := runStatusOK(t, e, "--md")
				want := "## " + tc.group + "\n\n- #9 Issue 9 (" + tc.note + ")\n"
				if !strings.Contains(md, want) {
					t.Errorf("markdown = %q, want it to hold %q", md, want)
				}
			})
		}
	}
}

func TestStatusClosedIssueSession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		record func(e *env, projects, root string)
		listed bool
	}{
		{"running build", func(e *env, _, _ string) {
			addRecord(t, e, session.Session{Issue: 6, Mode: "build", Worktree: e.dir, WrapperPID: os.Getpid(), AgentPID: os.Getpid(), Started: time.Now()})
		}, true},
		{"stopped build", func(e *env, _, _ string) {
			addRecord(t, e, session.Session{Issue: 6, Mode: "build", Worktree: e.dir, WrapperPID: 1 << 30, AgentPID: 1 << 30, Started: time.Now()})
		}, false},
		{"build transcript", func(e *env, projects, root string) {
			writeTranscript(t, projects, claude.ProjectSlug(root), userMessage(root, "build 6"))
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := testEnv(t, newRepo(t))
			worktrees, err := e.git.WorktreePaths(e.dir)
			if err != nil {
				t.Fatal(err)
			}
			// Each status run loads the repository.
			fakeStatusTools(t, e)
			stubGhRepo(t, e)
			e.loadRepo = func(*env, context.Context, string, string) (gh.Repo, error) {
				return gh.Repo{Name: "o/r", Issues: []gh.Issue{issue(9)}}, nil
			}
			closedCalls := 0
			e.fetchClosedIssues = func(_ *env, _, _ string, numbers []int) ([]gh.Issue, error) {
				closedCalls++
				if !slices.Equal(numbers, []int{6}) {
					t.Errorf("closed issues asked for %v, want [6]", numbers)
				}
				return []gh.Issue{{Number: 6, Title: "Issue 6"}}, nil
			}
			projects := t.TempDir()
			setProjects(t, e, projects)
			tc.record(e, projects, worktrees[0])
			md := runStatusOK(t, e, "--md")
			text := runStatusOK(t, e)
			wantMD := "## Building\n\n- #6 Issue 6 (issue closed, run bot-sessions end 6)\n"
			if got := strings.Contains(md, wantMD); got != tc.listed {
				t.Errorf("markdown = %q, holds %q: %v, want %v", md, wantMD, got, tc.listed)
			}
			if !tc.listed {
				if closedCalls != 0 {
					t.Errorf("closed-issue queries = %d, want 0", closedCalls)
				}
				return
			}
			if got, want := statusLine(t, text, 6), "#6 issue closed, run bot-sessions end 6 Issue 6"; got != want {
				t.Errorf("row = %q, want %q", got, want)
			}
			if i, j := strings.Index(text, "Building"), strings.Index(text, "#6"); i < 0 || j < i {
				t.Errorf("text view = %q, want #6 under Building", text)
			}
			statusLine(t, runStatusOK(t, e, "6"), 6)
		})
	}
}

func TestStatusBuildSessions(t *testing.T) {
	t.Parallel()
	meta := userMessage("", "<command-name>/clear</command-name>")
	meta["isMeta"] = true
	tests := []struct {
		name string
		// write adds transcripts for the repository at root with the
		// worktree at wt.
		write func(t *testing.T, e *env, projects, root, wt string)
		want  string
	}{
		{"build prompt", func(t *testing.T, e *env, p, root, wt string) {
			writeTranscript(t, p, claude.ProjectSlug(root), userMessage(root, "build 9"))
		}, "session"},
		{"execute prompt", func(t *testing.T, e *env, p, root, wt string) {
			writeTranscript(t, p, claude.ProjectSlug(root), userMessage(root, "execute 9"))
		}, "unplanned"},
		{"plan prompt", func(t *testing.T, e *env, p, root, wt string) {
			writeTranscript(t, p, claude.ProjectSlug(root), userMessage(root, "plan 9"))
		}, "unplanned"},
		{"meta message first", func(t *testing.T, e *env, p, root, wt string) {
			writeTranscript(t, p, claude.ProjectSlug(root), meta, userMessage(root, []any{map[string]any{"type": "text", "text": "build 9"}}))
		}, "session"},
		{"other repository", func(t *testing.T, e *env, p, root, wt string) {
			writeTranscript(t, p, claude.ProjectSlug(root)+"-other", userMessage(root+"-other", "build 9"))
		}, "unplanned"},
		{"worktree", func(t *testing.T, e *env, p, root, wt string) {
			writeTranscript(t, p, claude.ProjectSlug(wt), userMessage(wt, "build 9"))
		}, "session"},
		{"worktree outside the main folder", func(t *testing.T, e *env, p, root, wt string) {
			mustGit(t, root, "worktree", "add", "-q", filepath.Join(t.TempDir(), "outside"))
			worktrees, err := e.git.WorktreePaths(e.dir)
			if err != nil || len(worktrees) != 3 {
				t.Fatalf("git.WorktreePaths = %v, %v", worktrees, err)
			}
			for _, w := range worktrees {
				if strings.HasSuffix(w, "/outside") {
					writeTranscript(t, p, claude.ProjectSlug(w), userMessage(w, "build 9"))
				}
			}
		}, "session"},
		{"other prompt", func(t *testing.T, e *env, p, root, wt string) {
			writeTranscript(t, p, claude.ProjectSlug(root), userMessage(root, "go 9"))
		}, "unplanned"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := newRepo(t)
			e := testEnv(t, dir)
			mustGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--allow-empty", "-qm", "x")
			mustGit(t, dir, "worktree", "add", "-q", filepath.Join(dir, "wt"))
			worktrees, err := e.git.WorktreePaths(e.dir)
			if err != nil || len(worktrees) != 2 {
				t.Fatalf("git.WorktreePaths = %v, %v", worktrees, err)
			}
			setRepo(t, e, []gh.Issue{issue(9)}, nil)
			projects := t.TempDir()
			setProjects(t, e, projects)
			tt.write(t, e, projects, worktrees[0], worktrees[1])
			if got, want := statusLine(t, runStatusOK(t, e), 9), "#9 "+tt.want+" Issue 9"; got != want {
				t.Errorf("row = %q, want %q", got, want)
			}
		})
	}
}

func TestStatusRecordOverridesBuildTranscript(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, want string
		record     func(e *env) *session.Session
	}{
		{"no record", "## Building\n\n- #9 Issue 9 (PR #30)\n", func(*env) *session.Session { return nil }},
		{"ended build", "## Ready to review\n\n- #9 Issue 9 (PR #30)\n", func(e *env) *session.Session {
			return &session.Session{Issue: 9, Mode: "build", Worktree: e.dir, WrapperPID: 1 << 30, AgentPID: 1 << 30, Started: time.Now()}
		}},
		{"running plan", "## Planning\n\n- #9 Issue 9 (PR #30)\n", func(e *env) *session.Session {
			return &session.Session{Issue: 9, Mode: "plan", Worktree: e.dir, WrapperPID: os.Getpid(), AgentPID: os.Getpid(), Started: time.Now()}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := testEnv(t, newRepo(t))
			worktrees, err := e.git.WorktreePaths(e.dir)
			if err != nil {
				t.Fatal(err)
			}
			setRepo(t, e, []gh.Issue{issue(9)}, []gh.PR{{Number: 30, ClosingIssuesReferences: gh.RefList{Nodes: []gh.IssueRef{ref(9, "OPEN")}}}})
			projects := t.TempDir()
			setProjects(t, e, projects)
			writeTranscript(t, projects, claude.ProjectSlug(worktrees[0]), userMessage(worktrees[0], "build 9"))
			if r := tc.record(e); r != nil {
				addRecord(t, e, *r)
			}
			if md := runStatusOK(t, e, "--md"); md != tc.want {
				t.Errorf("markdown = %q, want %q", md, tc.want)
			}
		})
	}
}

// setRepo makes e's loadRepo return the issues and pull requests of repository o/r.
func setRepo(t *testing.T, e *env, issues []gh.Issue, prs []gh.PR) {
	t.Helper()
	var resp repoResponse
	resp.Data.Repository.NameWithOwner = "o/r"
	resp.Data.Repository.Issues.Nodes = issues
	resp.Data.Repository.PullRequests.Nodes = prs
	b, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	setPages(t, e, b)
}

func ref(n int, state string) gh.IssueRef {
	return refIn("o/r", n, state)
}

func refIn(repo string, n int, state string) gh.IssueRef {
	r := gh.IssueRef{Number: n, State: state}
	r.Repository.NameWithOwner = repo
	return r
}

// issue returns open issue n with gh.ReadyLabel, after refs change it.
func issue(n int, refs ...func(*gh.Issue)) gh.Issue {
	is := gh.Issue{Number: n, Title: "Issue " + strconv.Itoa(n)}
	labeled(gh.ReadyLabel)(&is)
	for _, f := range refs {
		f(&is)
	}
	return is
}

// unlabeled removes gh.ReadyLabel.
func unlabeled(is *gh.Issue) {
	is.Labels.Nodes = slices.DeleteFunc(is.Labels.Nodes, func(l struct {
		Name string `json:"name"`
	}) bool {
		return l.Name == gh.ReadyLabel
	})
}

func blockedBy(rs ...gh.IssueRef) func(*gh.Issue) {
	return func(is *gh.Issue) { is.BlockedBy.Nodes = append(is.BlockedBy.Nodes, rs...) }
}

func parentOf(n int) func(*gh.Issue) {
	return func(is *gh.Issue) { p := ref(n, "OPEN"); is.Parent = &p }
}

func labeled(names ...string) func(*gh.Issue) {
	return func(is *gh.Issue) {
		for _, n := range names {
			is.Labels.Nodes = append(is.Labels.Nodes, struct {
				Name string `json:"name"`
			}{n})
		}
	}
}

func titled(title string) func(*gh.Issue) {
	return func(is *gh.Issue) { is.Title = title }
}

func subIssues(rs ...gh.IssueRef) func(*gh.Issue) {
	return func(is *gh.Issue) { is.SubIssues.Nodes = append(is.SubIssues.Nodes, rs...) }
}

// writeNested writes a file and creates its folders.
func writeNested(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, data)
}

func runStatusOK(t *testing.T, e *env, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := e.run(append([]string{"status"}, args...), &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr.String())
	}
	return stdout.String()
}

// statusLine returns the row for issue n with its spacing collapsed.
func statusLine(t *testing.T, out string, n int) string {
	t.Helper()
	var found []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) > 0 && f[0] == "#"+strconv.Itoa(n) {
			found = append(found, strings.Join(f, " "))
		}
	}
	if len(found) != 1 {
		t.Fatalf("output has %d rows for #%d, want 1:\n%s", len(found), n, out)
	}
	return found[0]
}

func TestStatusStates(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	writeNested(t, filepath.Join(dir, "plans", "4.md"), "plan\n")
	planSavedAt(t, dir, 7, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	fixture, err := os.ReadFile(filepath.Join(testdataDir, "status-states.json"))
	if err != nil {
		t.Fatal(err)
	}
	setPages(t, e, fixture)
	out := runStatusOK(t, e)
	assertGolden(t, "status-states", out)
	for _, n := range []int{2, 3, 4, 5, 7} {
		statusLine(t, out, n)
	}
}

func TestStatusMarksFailedSessions(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	writeNested(t, filepath.Join(dir, "plans", "4.md"), "plan\n")
	fixture, err := os.ReadFile(filepath.Join(testdataDir, "status-states.json"))
	if err != nil {
		t.Fatal(err)
	}
	setPages(t, e, fixture)
	for _, n := range []int{2, 4} {
		addRecord(t, e, session.Session{Issue: n, Mode: "build", Worktree: worktreeOf(t, e, n), Started: time.Now(), Error: "boom"})
	}
	out := runStatusOK(t, e)
	for n, want := range map[int]string{
		2: "#2 PR #6, session failed Show what is planned, building and ready next in a repository",
		4: "#4 planned, session failed Read the convention file",
		5: "#5 unplanned Release binaries",
	} {
		if got := statusLine(t, out, n); got != want {
			t.Errorf("#%d's row = %q, want %q", n, got, want)
		}
	}
}

func TestStatusMarksQueuedIssues(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	fixture, err := os.ReadFile(filepath.Join(testdataDir, "status-states.json"))
	if err != nil {
		t.Fatal(err)
	}
	setPages(t, e, fixture)
	setQueue(t, e, 3)
	out := runStatusOK(t, e)
	for n, want := range map[int]string{
		3: "#3 #4, queued Open sessions",
		5: "#5 unplanned Release binaries",
	} {
		if got := statusLine(t, out, n); got != want {
			t.Errorf("#%d's row = %q, want %q", n, got, want)
		}
	}
}

func TestStatusMarksQueuedParent(t *testing.T) {
	t.Parallel()
	newEnv := func() *env {
		e := testEnv(t, newRepo(t))
		setRepo(t, e, []gh.Issue{
			issue(1, subIssues(ref(2, "OPEN"))),
			issue(2, parentOf(1)),
			issue(3, subIssues(ref(4, "OPEN"))),
			issue(4, parentOf(3)),
		}, nil)
		setQueue(t, e, 1)
		return e
	}
	out := runStatusOK(t, newEnv())
	if got, want := statusLine(t, out, 1), "#1 queued Issue 1"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	if got, want := statusLine(t, out, 3), "#3 Issue 3"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	md := runStatusOK(t, newEnv(), "--md")
	for _, want := range []string{"- #1 Issue 1 (queued)\n", "- #3 Issue 3\n"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown = %q, want it to hold %q", md, want)
		}
	}
}

func TestStatusStalePlan(t *testing.T) {
	t.Parallel()
	saved := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	before, after := saved.Add(-time.Hour), saved.Add(time.Hour)
	tests := []struct {
		name    string
		changes gh.ChangeTimes
		want    string
	}{
		{"every change before the plan", changed(&before, &before), "#2 planned Issue 2"},
		{"lastEditedAt after the plan", changed(&after, &before), "#2 stale Issue 2"},
		{"timeline after the plan", changed(&before, &after), "#2 stale Issue 2"},
		{"no change", changed(nil, nil), "#2 planned Issue 2"},
		{"comment after the plan", changed(nil, nil, gh.CommentTimes{CreatedAt: after}), "#2 stale Issue 2"},
		{"comment edited after the plan", changed(nil, nil, gh.CommentTimes{CreatedAt: before, LastEditedAt: &after}), "#2 stale Issue 2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := newRepo(t)
			e := testEnv(t, dir)
			planSavedAt(t, dir, 2, saved)
			setRepo(t, e, []gh.Issue{issue(2, func(is *gh.Issue) { is.ChangeTimes = tt.changes })}, nil)
			if got := statusLine(t, runStatusOK(t, e), 2); got != tt.want {
				t.Errorf("row = %q, want %q", got, tt.want)
			}
		})
	}
}

func changed(edited, timeline *time.Time, comments ...gh.CommentTimes) gh.ChangeTimes {
	c := gh.ChangeTimes{LastEditedAt: edited}
	c.Timeline.UpdatedAt = timeline
	c.Comments.Nodes = comments
	return c
}

// planSavedAt writes the plan file for issue n in dir and sets its time.
func planSavedAt(t *testing.T, dir string, n int, saved time.Time) {
	t.Helper()
	path := filepath.Join(dir, "plans", strconv.Itoa(n)+".md")
	writeNested(t, path, "plan\n")
	if err := os.Chtimes(path, saved, saved); err != nil {
		t.Fatal(err)
	}
}

func TestStatusClosedBlockerLeavesIssueReady(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setRepo(t, e, []gh.Issue{
		issue(2, blockedBy(ref(1, "CLOSED"))),
		issue(3, blockedBy(ref(2, "OPEN"))),
	}, nil)
	out := runStatusOK(t, e)
	if got, want := statusLine(t, out, 2), "#2 unplanned Issue 2"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	if got, want := statusLine(t, out, 3), "#3 #2 Issue 3"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

func TestStatusParentBlockerBlocksChild(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setRepo(t, e, []gh.Issue{
		issue(1, blockedBy(ref(4, "OPEN")), subIssues(ref(2, "OPEN"))),
		issue(2, parentOf(1)),
		issue(4),
	}, nil)
	out := runStatusOK(t, e)
	if got, want := statusLine(t, out, 2), "#2 #4 Issue 2"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	if got, want := statusLine(t, out, 4), "#4 unplanned Issue 4"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

func TestStatusIgnoresParentsInOtherRepositories(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	foreign := refIn("x/y", 1, "OPEN")
	setRepo(t, e, []gh.Issue{
		issue(1, blockedBy(ref(4, "OPEN"))),
		issue(2, func(is *gh.Issue) { is.Parent = &foreign }),
		issue(3, subIssues(refIn("x/y", 7, "OPEN"))),
		issue(4),
	}, nil)
	out := runStatusOK(t, e)
	if got, want := statusLine(t, out, 2), "#2 unplanned Issue 2"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	if got, want := statusLine(t, out, 3), "#3 unplanned Issue 3"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

func TestStatusIgnoresBodyReference(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, []byte(`{"data":{"repository":{"nameWithOwner":"o/r","issues":{"nodes":[
		{"number":2,"title":"Issue 2"},
		{"number":3,"title":"Issue 3","body":"Depends on #2."},
		{"number":4,"title":"Issue 4","blockedBy":{"nodes":[{"number":2,"state":"OPEN","repository":{"nameWithOwner":"o/r"}}]}}
	]}}}}`))
	out := runStatusOK(t, e)
	if got, want := statusLine(t, out, 3), "#3 unplanned Issue 3"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	if got, want := statusLine(t, out, 4), "#4 #2 Issue 4"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

func TestStatusBareRepository(t *testing.T) {
	t.Parallel()
	e, mainWT, _, _ := newBareLayout(t)
	writeNested(t, filepath.Join(mainWT, "plans", "2.md"), "plan\n")
	setRepo(t, e, []gh.Issue{issue(2), issue(3)}, nil)
	out := runStatusOK(t, e)
	if got, want := statusLine(t, out, 2), "#2 planned Issue 2"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	if got, want := statusLine(t, out, 3), "#3 unplanned Issue 3"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

func TestStatusGroups(t *testing.T) {
	t.Parallel()
	e := setGroupsRepo(t)
	assertGolden(t, "status-groups", runStatusOK(t, e))
}

func TestStatusReadyLabel(t *testing.T) {
	t.Parallel()
	newEnv := func() *env {
		e := testEnv(t, newRepo(t))
		setRepo(t, e, []gh.Issue{
			issue(1, unlabeled),
			issue(2),
			issue(6, unlabeled, labeled("bug"), blockedBy(ref(2, "OPEN"))),
			issue(7),
			issue(8, subIssues(ref(9, "OPEN"))),
			issue(9, parentOf(8)),
		}, []gh.PR{{Number: 30, ClosingIssuesReferences: gh.RefList{Nodes: []gh.IssueRef{ref(7, "OPEN")}}}})
		return e
	}
	assertGolden(t, "status-ready-label", runStatusOK(t, newEnv()))
	assertGolden(t, "status-ready-label.md", runStatusOK(t, newEnv(), "--md"))
}

func TestStatusMarkdown(t *testing.T) {
	t.Parallel()
	e := setGroupsRepo(t)
	assertGolden(t, "status-groups.md", runStatusOK(t, e, "--md"))
}

func setSearchRepo(t *testing.T) *env {
	e := testEnv(t, newRepo(t))
	setRepo(t, e, []gh.Issue{
		issue(1, titled("Prune old worktrees")),
		// #2 matches, and its blocker #3 doesn't.
		issue(2, titled("prune asks first"), blockedBy(ref(3, "OPEN"))),
		issue(3, titled("Fix the approval hook")),
		// #6 is the only issue with an open pull request, and it doesn't match.
		issue(6, titled("Other work")),
		// The parent doesn't match, and only one of its sub-issues does.
		issue(10, titled("Filter status"), subIssues(ref(11, "OPEN"), ref(12, "OPEN"))),
		issue(11, titled("PRUNE closed sessions"), parentOf(10)),
		issue(12, titled("Label filter"), parentOf(10)),
		// The parent matches, and none of its sub-issues do.
		issue(20, titled("Prune tooling"), subIssues(ref(21, "OPEN"), ref(22, "OPEN"))),
		issue(21, titled("Delete branches"), parentOf(20)),
		issue(22, titled("Remove folders"), parentOf(20)),
		// The parent and its sub-issue both match.
		issue(25, titled("Prune docs"), subIssues(ref(26, "OPEN"))),
		issue(26, titled("Prune the README"), parentOf(25)),
	}, []gh.PR{{Number: 30, ClosingIssuesReferences: gh.RefList{Nodes: []gh.IssueRef{ref(6, "OPEN")}}}})
	return e
}

func TestStatusSearch(t *testing.T) {
	t.Parallel()
	e := setSearchRepo(t)
	assertGolden(t, "status-search", runStatusOK(t, e, "--search", "prune"))
}

func TestStatusSearchMarkdown(t *testing.T) {
	t.Parallel()
	e := setSearchRepo(t)
	assertGolden(t, "status-search.md", runStatusOK(t, e, "--search", "prune", "--md"))
}

func TestStatusSearchWatch(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e,
		repoPage(t, issue(1, titled("Prune old worktrees")), issue(2, titled("Fix the approval hook"))),
		repoPage(t, issue(1, titled("Prune old worktrees")), issue(2, titled("Prune the approval hook")), issue(3, titled("Other work"))))
	setWatchClock(t, e, 1)
	assertGolden(t, "status-search-watch", runStatusOK(t, e, "--watch", "--search", "prune"))
}

func TestStatusSearchNoMatch(t *testing.T) {
	t.Parallel()
	const want = "No open issue has a title that contains \"zzz\".\n"
	for _, args := range [][]string{nil, {"--md"}, {"--watch"}} {
		e := testEnv(t, newRepo(t))
		setPages(t, e, repoPage(t, issue(1, titled("Prune old worktrees"))))
		setWatchClock(t, e, 0)
		if got := strings.TrimSuffix(runStatusOK(t, e, append(args, "--search", "zzz")...), leaveAltScreen); !strings.HasSuffix(got, want) {
			t.Errorf("status %v output = %q, want it to end with %q", args, got, want)
		}
	}
}

func setLabelRepo(t *testing.T) *env {
	e := testEnv(t, newRepo(t))
	setRepo(t, e, []gh.Issue{
		issue(1, labeled("bug")),
		// #2 matches, and its blocker #3 doesn't.
		issue(2, labeled("Bug"), blockedBy(ref(3, "OPEN"))),
		issue(3, labeled("feat")),
		// A label that only contains the name doesn't match.
		issue(4, labeled("bugfix")),
		// #6 is the only issue with an open pull request, and it doesn't match.
		issue(6, labeled("docs")),
		// The parent doesn't match, and only one of its sub-issues does.
		issue(10, labeled("feat"), subIssues(ref(11, "OPEN"), ref(12, "OPEN"))),
		issue(11, labeled("docs", "BUG"), parentOf(10)),
		issue(12, parentOf(10)),
		// The parent matches, and none of its sub-issues do.
		issue(20, labeled("bug"), subIssues(ref(21, "OPEN"), ref(22, "OPEN"))),
		issue(21, parentOf(20)),
		issue(22, labeled("feat"), parentOf(20)),
	}, []gh.PR{{Number: 30, ClosingIssuesReferences: gh.RefList{Nodes: []gh.IssueRef{ref(6, "OPEN")}}}})
	return e
}

func TestStatusLabel(t *testing.T) {
	t.Parallel()
	e := setLabelRepo(t)
	assertGolden(t, "status-label", runStatusOK(t, e, "--label", "bug"))
}

func TestStatusLabelMarkdown(t *testing.T) {
	t.Parallel()
	e := setLabelRepo(t)
	assertGolden(t, "status-label.md", runStatusOK(t, e, "--label", "bug", "--md"))
}

func TestStatusLabelWatch(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e,
		repoPage(t, issue(1, labeled("bug")), issue(2, labeled("feat"))),
		repoPage(t, issue(1, labeled("bug")), issue(2, labeled("feat", "bug")), issue(3, labeled("docs"))))
	setWatchClock(t, e, 1)
	assertGolden(t, "status-label-watch", runStatusOK(t, e, "--watch", "--label", "bug"))
}

func TestStatusLabelAndSearch(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"--label", "bug", "--search", "prune"},
		{"-l", "bug", "-S", "prune"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			e := testEnv(t, newRepo(t))
			setRepo(t, e, []gh.Issue{
				issue(1, titled("Prune old worktrees"), labeled("bug")),
				// #2 has only the label, and #3 has only the title.
				issue(2, titled("Fix the approval hook"), labeled("bug")),
				issue(3, titled("Prune closed sessions"), labeled("feat")),
				issue(4, titled("PRUNE asks first"), labeled("BUG")),
			}, nil)
			assertGolden(t, "status-label-search", runStatusOK(t, e, args...))
		})
	}
}

func TestStatusLabelNoMatch(t *testing.T) {
	t.Parallel()
	cases := []struct {
		flags []string
		want  string
	}{
		{[]string{"--label", "zzz"}, "No open issue has the label \"zzz\".\n"},
		{[]string{"--label", "bug", "--search", "zzz"}, "No open issue has the label \"bug\" and a title that contains \"zzz\".\n"},
	}
	for _, c := range cases {
		for _, args := range [][]string{nil, {"--md"}, {"--watch"}} {
			e := testEnv(t, newRepo(t))
			setPages(t, e, repoPage(t, issue(1, titled("Prune old worktrees"), labeled("bug"))))
			setWatchClock(t, e, 0)
			if got := strings.TrimSuffix(runStatusOK(t, e, append(args, c.flags...)...), leaveAltScreen); !strings.HasSuffix(got, c.want) {
				t.Errorf("status %v %v output = %q, want it to end with %q", args, c.flags, got, c.want)
			}
		}
	}
}

func TestStatusNoOpenIssues(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, repoPage(t))
	if got, want := runStatusOK(t, e), "This repository has no open issues.\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestStatusMarkdownNoOpenIssues(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, repoPage(t))
	if got, want := runStatusOK(t, e, "--md"), "This repository has no open issues.\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestTermWidthWithoutTerminal(t *testing.T) {
	t.Parallel()
	r, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer pw.Close()
	file, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for name, w := range map[string]io.Writer{"pipe": pw, "file": file, "buffer": &bytes.Buffer{}} {
		if got := terminalWidth(w); got != 0 {
			t.Errorf("terminalWidth(%s) = %d, want 0", name, got)
		}
	}
}

func TestIsTerminalWithoutTerminal(t *testing.T) {
	t.Parallel()
	r, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer pw.Close()
	file, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for name, w := range map[string]io.Writer{"pipe": pw, "file": file, "buffer": &bytes.Buffer{}} {
		if writesToTerminal(w) {
			t.Errorf("writesToTerminal(%s) = true, want false", name)
		}
	}
}

func setTerminal(t *testing.T, e *env, terminal bool) {
	t.Helper()
	e.isTerminal = func(io.Writer) bool { return terminal }
}

func setTermWidth(t *testing.T, e *env, width int) {
	t.Helper()
	e.termWidth = func(io.Writer) int { return width }
}

// setWrapRepo leaves a 20-column title column at width 40.
func setWrapRepo(t *testing.T) *env {
	t.Helper()
	e := testEnv(t, newRepo(t))
	long := issue(1)
	long.Title = "Wrap titles at words in https://example.com/a-very-long-link for status"
	parent := issue(2, subIssues(ref(3, "OPEN")))
	parent.Title = "Parent heading with a long title"
	child := issue(3, parentOf(2))
	child.Title = "Nested sub-issue with a title that wraps"
	setRepo(t, e, []gh.Issue{long, parent, child}, nil)
	return e
}

func TestStatusWrapsLongTitles(t *testing.T) {
	t.Parallel()
	e := setWrapRepo(t)
	setTermWidth(t, e, 40)
	assertGolden(t, "status-wrapped", runStatusOK(t, e))
}

func TestStatusWideTerminalKeepsRowsWhole(t *testing.T) {
	t.Parallel()
	e := setWrapRepo(t)
	setTermWidth(t, e, 200)
	assertGolden(t, "status-wrapped-wide", runStatusOK(t, e))
}

// setLongStateRepo gives #9 a 29-column state, 29 columns of labels and an
// 82-column title.
func setLongStateRepo(t *testing.T) *env {
	t.Helper()
	e := testEnv(t, newRepo(t))
	blocked := issue(9, blockedBy(ref(1, "OPEN"), ref(2, "OPEN"), ref(3, "OPEN"), ref(4, "OPEN"), ref(5, "OPEN")), labeled("enhancement", "good first issue"))
	blocked.Title = "Run each session detached in a terminal multiplexer and read session state from it"
	setRepo(t, e, []gh.Issue{issue(1), issue(2), issue(3), issue(4), issue(5), blocked}, nil)
	return e
}

func TestStatusWrapsLongStates(t *testing.T) {
	t.Parallel()
	e := setLongStateRepo(t)
	setTermWidth(t, e, 100)
	assertGolden(t, "status-wrapped-state", runStatusOK(t, e))
}

func TestStatusWrapsCrossRepositoryBlockerWhole(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	blocked := issue(9, blockedBy(ref(1, "OPEN"), refIn("joshwlivingston/revserv-books", 60, "OPEN")))
	blocked.Title = "Show each blocker in another repository on one line"
	setRepo(t, e, []gh.Issue{issue(1), blocked}, nil)
	setTermWidth(t, e, 70)
	assertGolden(t, "status-wrapped-cross-repo", runStatusOK(t, e))
}

func TestStatusKeepsLongStateWholeWhenRowsFit(t *testing.T) {
	t.Parallel()
	e := setLongStateRepo(t)
	setTermWidth(t, e, 152)
	out := runStatusOK(t, e)
	if got, want := statusLine(t, out, 9), "#9 #1, #2, #3, #4, #5 enhancement, good first issue Run each session detached in a terminal multiplexer and read session state from it"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	if got, want := strings.Count(out, "\n"), 8; got != want {
		t.Errorf("output has %d lines, want %d:\n%s", got, want, out)
	}
}

func TestStatusWithoutLabelsLeavesColumnOut(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setRepo(t, e, []gh.Issue{issue(1)}, nil)
	out := runStatusOK(t, e)
	if want := "  #1  unplanned  Issue 1\n"; !strings.Contains(out, want) {
		t.Errorf("output = %q, want it to contain %q", out, want)
	}
}

func TestStatusNarrowTerminalKeepsTitleOnOneRow(t *testing.T) {
	t.Parallel()
	e := setWrapRepo(t)
	setTermWidth(t, e, 39)
	out := runStatusOK(t, e)
	if got, want := statusLine(t, out, 1), "#1 unplanned Wrap titles at words in https://example.com/a-very-long-link for status"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	if got, want := strings.Count(out, "\n"), 4; got != want {
		t.Errorf("output has %d lines, want %d:\n%s", got, want, out)
	}
}

func TestStatusMarkdownShowsFullTitles(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	is := issue(2)
	is.Title = "Show what is planned, building and ready next in a repository"
	setRepo(t, e, []gh.Issue{is, issue(3), issue(4, labeled("bug", "good first issue"))}, nil)
	out := runStatusOK(t, e, "--md")
	if want := "- #4 Issue 4 `bug` `good first issue` (unplanned)\n"; !strings.Contains(out, want) {
		t.Errorf("output = %q, want it to contain %q", out, want)
	}
	if want := "- #2 Show what is planned, building and ready next in a repository (unplanned)\n"; !strings.Contains(out, want) {
		t.Errorf("output = %q, want it to contain %q", out, want)
	}
	if want := "- #3 Issue 3 (unplanned)\n"; !strings.Contains(out, want) {
		t.Errorf("output = %q, want it to contain %q", out, want)
	}
}

func TestStatusMarkdownEscapesTitles(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	is := issue(2)
	is.Title = "Fix *glob* <details> in [docs] for `run_all`"
	setRepo(t, e, []gh.Issue{is, issue(3)}, nil)
	out := runStatusOK(t, e, "--md")
	if want := "- #2 Fix \\*glob\\* \\<details\\> in \\[docs\\] for `run_all` (unplanned)\n"; !strings.Contains(out, want) {
		t.Errorf("output = %q, want it to contain %q", out, want)
	}
	if want := "- #3 Issue 3 (unplanned)\n"; !strings.Contains(out, want) {
		t.Errorf("output = %q, want it to contain %q", out, want)
	}
}

func TestStatusMarkdownEscapesUnpairedBacktick(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	is := issue(2, labeled("bug"))
	is.Title = "Fix ` parsing"
	setRepo(t, e, []gh.Issue{is, issue(3, labeled("bug"))}, nil)
	out := runStatusOK(t, e, "--md")
	if want := "- #2 Fix \\` parsing `bug` (unplanned)\n"; !strings.Contains(out, want) {
		t.Errorf("output = %q, want it to contain %q", out, want)
	}
	if want := "- #3 Issue 3 `bug` (unplanned)\n"; !strings.Contains(out, want) {
		t.Errorf("output = %q, want it to contain %q", out, want)
	}
}

func TestStatusUnknownFlag(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"status", "--x"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if got := stderr.String(); !strings.HasPrefix(got, "bot-sessions status: unknown flag: --x\n") {
		t.Errorf("stderr = %q", got)
	}
}

func setGroupsRepo(t *testing.T) *env {
	dir := newRepo(t)
	e := testEnv(t, dir)
	saved := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	planSavedAt(t, dir, 7, saved)
	planSavedAt(t, dir, 9, saved)
	setRepo(t, e, []gh.Issue{
		// A chain: #1, then #2, then #3.
		issue(1, labeled("bug", "docs")),
		issue(2, blockedBy(ref(1, "OPEN"))),
		issue(3, blockedBy(ref(2, "OPEN"))),
		// #4 is blocked by #1, like #2.
		issue(4, blockedBy(ref(1, "OPEN"))),
		// #5 is blocked only by #6, which has an open pull request.
		issue(5, blockedBy(ref(6, "OPEN"))),
		issue(6, labeled("bug")),
		// #7 changed after its plan was saved.
		issue(7, func(is *gh.Issue) { edited := saved.Add(time.Hour); is.LastEditedAt = &edited }),
		// #8 has an open pull request and is blocked by #1.
		issue(8, blockedBy(ref(1, "OPEN"))),
		// #9 has a plan saved after its last change.
		issue(9),
		// The parent's blocker #1 blocks both sub-issues.
		issue(10, blockedBy(ref(1, "OPEN")), subIssues(ref(11, "OPEN"), ref(12, "OPEN"), ref(13, "CLOSED"), ref(18, "OPEN"))),
		issue(11, parentOf(10)),
		issue(12, parentOf(10), blockedBy(ref(11, "OPEN"))),
		// #18 has an open pull request and gets the blocker of its parent #10.
		issue(18, parentOf(10)),
		// #14 is blocked by the parent issue #10.
		issue(14, blockedBy(ref(10, "OPEN"))),
		// #17 is blocked by #15, whose sub-issue x/y#1 is in another repository.
		issue(15, labeled("feat"), subIssues(ref(16, "OPEN"), refIn("x/y", 1, "OPEN"))),
		issue(16, parentOf(15)),
		issue(17, blockedBy(ref(15, "OPEN"))),
		// A cycle, an issue after it, and a blocker in another repository.
		issue(20, blockedBy(ref(21, "OPEN"))),
		issue(21, blockedBy(ref(20, "OPEN"))),
		issue(22, blockedBy(ref(21, "OPEN"))),
		issue(23, labeled("good first issue"), blockedBy(refIn("x/y", 3, "OPEN"))),
	}, []gh.PR{
		{Number: 30, ClosingIssuesReferences: gh.RefList{Nodes: []gh.IssueRef{ref(6, "OPEN")}}},
		{Number: 31, ClosingIssuesReferences: gh.RefList{Nodes: []gh.IssueRef{ref(8, "OPEN")}}},
		{Number: 32, ClosingIssuesReferences: gh.RefList{Nodes: []gh.IssueRef{ref(18, "OPEN")}}},
	})
	return e
}

func TestStatusBuildingNote(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		it   item
		want string
	}{
		{item{mode: "build", blockers: []string{"#4", "x/y#3"}}, "session, blocked by #4, x/y#3"},
		{item{mode: "build"}, "session"},
		{item{mode: "build", failed: true}, "session failed"},
		{item{mode: "build", failed: true, blockers: []string{"#4"}}, "session failed, blocked by #4"},
		{item{pr: 12, failed: true}, "PR #12, session failed"},
		{item{pr: 12, failed: true, blockers: []string{"#4"}}, "PR #12, session failed, blocked by #4"},
		{item{state: statePlanned, failed: true}, "planned, session failed"},
		{item{state: stateBlocked, blockers: []string{"#7"}, failed: true}, "#7, session failed"},
		{item{state: stateBlocked, blockers: []string{"#7"}, queued: true}, "#7, queued"},
		{item{mode: "build", failed: true, queued: true}, "session failed, queued"},
	} {
		if got := (entry{item: &tc.it}).note(); got != tc.want {
			t.Errorf("note() = %q, want %q", got, tc.want)
		}
	}
}

// setNumbersRepo names #1, #6, #10 and #21 in the tests that use it.
func setNumbersRepo(t *testing.T) *env {
	e := testEnv(t, newRepo(t))
	setRepo(t, e, []gh.Issue{
		// Named #1 is blocked by #2, which isn't named.
		issue(1, titled("Prune old worktrees"), labeled("bug"), blockedBy(ref(2, "OPEN"))),
		issue(2),
		issue(3, blockedBy(ref(2, "OPEN"))),
		// Named #6 has an open pull request, and so does #7.
		issue(6, labeled("bug")),
		issue(7),
		// Named parent #10 has two sub-issues, and #12 has its own sub-issue.
		issue(10, subIssues(ref(11, "OPEN"), ref(12, "OPEN"))),
		issue(11, labeled("bug"), parentOf(10)),
		issue(12, parentOf(10), subIssues(ref(13, "OPEN"))),
		issue(13, titled("Prune the README"), labeled("bug"), parentOf(12)),
		// Named #21 has a parent that isn't named.
		issue(20, subIssues(ref(21, "OPEN"), ref(22, "OPEN"))),
		issue(21, titled("Prune closed sessions"), labeled("bug"), parentOf(20)),
		issue(22, parentOf(20)),
	}, []gh.PR{
		{Number: 30, ClosingIssuesReferences: gh.RefList{Nodes: []gh.IssueRef{ref(6, "OPEN")}}},
		{Number: 31, ClosingIssuesReferences: gh.RefList{Nodes: []gh.IssueRef{ref(7, "OPEN")}}},
	})
	return e
}

func TestStatusNumbers(t *testing.T) {
	t.Parallel()
	e := setNumbersRepo(t)
	assertGolden(t, "status-numbers", runStatusOK(t, e, "21", "10", "1", "6", "1"))
}

func TestStatusAuto(t *testing.T) {
	t.Parallel()
	e := setNumbersRepo(t)
	// Each run of status reads the fake's one page again.
	first, page := e.loadRepo, (*gh.Repo)(nil)
	e.loadRepo = func(le *env, ctx context.Context, root, remote string) (gh.Repo, error) {
		if page == nil {
			r, err := first(le, ctx, root, remote)
			if err != nil {
				return gh.Repo{}, err
			}
			page = &r
		}
		return *page, nil
	}
	args := [][]string{{}, {"3"}, {"21"}, {"--md", "21"}}
	var without []string
	for _, a := range args {
		without = append(without, runStatusOK(t, e, a...))
	}
	if got, want := statusLine(t, without[0], 1), "#1 #2 bug Prune old worktrees"; got != want {
		t.Errorf("without any file: %q, want %q", got, want)
	}
	user := filepath.Join(t.TempDir(), "auto")
	e.userAutoFile = func() (string, error) { return user, nil }
	writeAuto(t, user, "end")
	writeAuto(t, filepath.Join(e.dir, ".bot-sessions", "auto"), "submit", "merge")
	writeAuto(t, filepath.Join(e.dir, filepath.FromSlash(autoFile(21))), "review")
	writeAuto(t, filepath.Join(e.dir, filepath.FromSlash(autoFile(3))), "bad")
	for i, a := range args {
		if got := runStatusOK(t, e, a...); got != without[i] {
			t.Errorf("status %v with auto files:\n%s\nwant the rows without them:\n%s", a, got, without[i])
		}
	}
}

func TestStatusNumbersMarkdown(t *testing.T) {
	t.Parallel()
	e := setNumbersRepo(t)
	assertGolden(t, "status-numbers.md", runStatusOK(t, e, "--md", "1", "6", "10", "21"))
}

func TestStatusNumbersLabelAndSearch(t *testing.T) {
	t.Parallel()
	e := setNumbersRepo(t)
	assertGolden(t, "status-numbers-label-search", runStatusOK(t, e, "--label", "bug", "--search", "prune", "1", "6", "10", "21"))
}

func TestStatusNumbersExpand(t *testing.T) {
	t.Parallel()
	e := setNumbersRepo(t)
	assertGolden(t, "status-numbers-expand", runStatusOK(t, e, "--expand", "1", "6", "10", "21"))
}

func TestStatusNumbersExpandMarkdown(t *testing.T) {
	t.Parallel()
	e := setNumbersRepo(t)
	assertGolden(t, "status-numbers-expand.md", runStatusOK(t, e, "--md", "--expand", "1", "6", "10", "21"))
}

func TestStatusNumbersExpandSearch(t *testing.T) {
	t.Parallel()
	e := setNumbersRepo(t)
	assertGolden(t, "status-numbers-expand-search", runStatusOK(t, e, "--expand", "--search", "issue 10", "10"))
}

func setChainRepo(t *testing.T) *env {
	e := testEnv(t, newRepo(t))
	setRepo(t, e, []gh.Issue{
		// Three levels: #1 waits on #2, #2 on #3, and #3 on another repository.
		issue(1, blockedBy(ref(2, "OPEN"))),
		issue(2, parentOf(20), blockedBy(ref(3, "OPEN"))),
		issue(3, titled("Prune old worktrees"), blockedBy(refIn("other/repo", 9, "OPEN"))),
		// #2's parent #20 is blocked by #21.
		issue(20, subIssues(ref(2, "OPEN")), blockedBy(ref(21, "OPEN"))),
		issue(21, titled("Prune closed sessions")),
		// #4 waits on parent #30, whose sub-issue #32 waits on #33.
		issue(4, blockedBy(ref(30, "OPEN"))),
		issue(30, subIssues(ref(31, "OPEN"), ref(32, "OPEN"))),
		issue(31, parentOf(30)),
		issue(32, parentOf(30), blockedBy(ref(33, "OPEN"))),
		issue(33),
		issue(5),
	}, nil)
	return e
}

func TestStatusChain(t *testing.T) {
	t.Parallel()
	e := setChainRepo(t)
	assertGolden(t, "status-chain", runStatusOK(t, e, "--chain", "1", "4"))
}

func TestStatusChainMarkdown(t *testing.T) {
	t.Parallel()
	e := setChainRepo(t)
	assertGolden(t, "status-chain.md", runStatusOK(t, e, "--md", "--chain", "1", "4"))
}

func TestStatusChainSearch(t *testing.T) {
	t.Parallel()
	e := setChainRepo(t)
	assertGolden(t, "status-chain-search", runStatusOK(t, e, "--chain", "--search", "prune", "1"))
}

func TestStatusChainWatch(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e,
		repoPage(t, issue(1, blockedBy(ref(2, "OPEN"))), issue(2, blockedBy(ref(3, "OPEN"))), issue(3), issue(5)),
		repoPage(t, issue(1, blockedBy(ref(2, "OPEN"))), issue(2), issue(5)))
	setWatchClock(t, e, 1)
	assertGolden(t, "status-chain-watch", runStatusOK(t, e, "--watch", "--chain", "1"))
}

func setAroundRepo(t *testing.T) *env {
	e := testEnv(t, newRepo(t))
	setRepo(t, e, []gh.Issue{
		issue(2, blockedBy(ref(3, "OPEN"))),
		issue(3, blockedBy(ref(4, "OPEN"))),
		issue(4),
		issue(5, blockedBy(ref(2, "OPEN"))),
		// #6 is blocked by an issue that #2 blocks.
		issue(6, blockedBy(ref(5, "OPEN"))),
		// #7 keeps its whole blocker note and its place under #10.
		issue(7, parentOf(10), blockedBy(ref(2, "OPEN"), ref(8, "OPEN"))),
		issue(8),
		issue(9),
		issue(10, subIssues(ref(7, "OPEN"))),
	}, nil)
	return e
}

func TestStatusAround(t *testing.T) {
	t.Parallel()
	for _, flag := range []string{"--around", "-A"} {
		t.Run(flag, func(t *testing.T) {
			e := setAroundRepo(t)
			assertGolden(t, "status-around", runStatusOK(t, e, flag, "2"))
		})
	}
}

func TestStatusAroundOnlyBlocks(t *testing.T) {
	t.Parallel()
	e := setAroundRepo(t)
	got := runStatusOK(t, e, "--around", "4")
	if want := "Ready to plan\n  #4  unplanned  Issue 4\nBlocked\n  #3  #4         Issue 3\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestStatusAroundMarkdown(t *testing.T) {
	t.Parallel()
	e := setAroundRepo(t)
	assertGolden(t, "status-around.md", runStatusOK(t, e, "--md", "--around", "2"))
}

func TestStatusAroundWatch(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e,
		repoPage(t, issue(1, blockedBy(ref(2, "OPEN"))), issue(2), issue(3), issue(4)),
		repoPage(t, issue(1, blockedBy(ref(2, "OPEN"))), issue(2), issue(3, blockedBy(ref(1, "OPEN"))), issue(4)))
	setWatchClock(t, e, 1)
	assertGolden(t, "status-around-watch", runStatusOK(t, e, "--watch", "--around", "1"))
}

func setBlockedByRepo(t *testing.T) *env {
	e := testEnv(t, newRepo(t))
	setRepo(t, e, []gh.Issue{
		issue(1),
		issue(2, blockedBy(ref(1, "OPEN"))),
		// #3 keeps its whole blocker note.
		issue(3, blockedBy(ref(1, "OPEN"), ref(4, "OPEN"))),
		issue(4),
		issue(5, blockedBy(ref(4, "OPEN"))),
		issue(6, blockedBy(ref(1, "OPEN"))),
		// #1 in another repository is a different issue.
		issue(7, blockedBy(refIn("o/x", 1, "OPEN"))),
		// The parent stays unblocked, and only one of its sub-issues is blocked.
		issue(10, subIssues(ref(11, "OPEN"), ref(12, "OPEN"))),
		issue(11, parentOf(10), blockedBy(ref(1, "OPEN"))),
		issue(12, parentOf(10)),
		// The parent is blocked, and its sub-issues only through the parent.
		issue(20, blockedBy(ref(1, "OPEN")), subIssues(ref(21, "OPEN"), ref(22, "OPEN"))),
		issue(21, parentOf(20)),
		issue(22, parentOf(20)),
	}, []gh.PR{{Number: 30, ClosingIssuesReferences: gh.RefList{Nodes: []gh.IssueRef{ref(6, "OPEN")}}}})
	return e
}

func TestStatusBlockedBy(t *testing.T) {
	t.Parallel()
	for _, flag := range []string{"--blocked-by", "-B"} {
		t.Run(flag, func(t *testing.T) {
			e := setBlockedByRepo(t)
			assertGolden(t, "status-blocked-by", runStatusOK(t, e, flag, "1"))
		})
	}
}

func TestStatusBlockedByMarkdown(t *testing.T) {
	t.Parallel()
	e := setBlockedByRepo(t)
	assertGolden(t, "status-blocked-by.md", runStatusOK(t, e, "--blocked-by", "1", "--md"))
}

func TestStatusBlockedByWatch(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e,
		repoPage(t, issue(1), issue(2, blockedBy(ref(1, "OPEN"))), issue(3)),
		repoPage(t, issue(1), issue(2, blockedBy(ref(1, "OPEN"))), issue(3, blockedBy(ref(1, "OPEN")))))
	setWatchClock(t, e, 1)
	assertGolden(t, "status-blocked-by-watch", runStatusOK(t, e, "--watch", "--blocked-by", "1"))
}

func setBlockedBySearchRepo(t *testing.T) *env {
	e := testEnv(t, newRepo(t))
	setRepo(t, e, []gh.Issue{
		issue(1),
		issue(2, titled("Prune old worktrees"), labeled("bug"), blockedBy(ref(1, "OPEN"))),
		// #3 lacks the label, #4 the title and #5 the blocker.
		issue(3, titled("Prune closed sessions"), labeled("feat"), blockedBy(ref(1, "OPEN"))),
		issue(4, titled("Fix the approval hook"), labeled("bug"), blockedBy(ref(1, "OPEN"))),
		issue(5, titled("Prune plans"), labeled("bug"), blockedBy(ref(9, "OPEN"))),
		issue(6, titled("Prune branches"), labeled("bug"), blockedBy(ref(1, "OPEN"))),
		issue(9),
	}, nil)
	return e
}

func TestStatusBlockedByLabelAndSearch(t *testing.T) {
	t.Parallel()
	e := setBlockedBySearchRepo(t)
	assertGolden(t, "status-blocked-by-label-search", runStatusOK(t, e, "--blocked-by", "1", "--label", "bug", "--search", "prune"))
	e = setBlockedBySearchRepo(t)
	got := runStatusOK(t, e, "--blocked-by", "1", "--label", "bug", "--search", "prune", "2", "5")
	if want := "Blocked\n  #2  #1  bug  Prune old worktrees\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestStatusBlockedByNoMatch(t *testing.T) {
	t.Parallel()
	cases := []struct {
		flags []string
		want  string
	}{
		{[]string{"--blocked-by", "3"}, "No open issue is blocked by #3.\n"},
		// #3's blocker #4 is closed.
		{[]string{"--blocked-by", "4"}, "No open issue is blocked by #4.\n"},
		{[]string{"--blocked-by", "1", "--label", "zzz"}, "No open issue has the label \"zzz\" and is blocked by #1.\n"},
		{[]string{"--blocked-by", "1", "--search", "zzz"}, "No open issue has a title that contains \"zzz\" and is blocked by #1.\n"},
	}
	for _, c := range cases {
		for _, args := range [][]string{nil, {"--md"}, {"--watch"}} {
			e := testEnv(t, newRepo(t))
			setPages(t, e, repoPage(t,
				issue(1),
				issue(2, titled("Prune old worktrees"), labeled("bug"), blockedBy(ref(1, "OPEN"))),
				issue(3, blockedBy(ref(4, "CLOSED")))))
			setWatchClock(t, e, 0)
			if got := strings.TrimSuffix(runStatusOK(t, e, append(args, c.flags...)...), leaveAltScreen); !strings.HasSuffix(got, c.want) {
				t.Errorf("status %v %v output = %q, want it to end with %q", args, c.flags, got, c.want)
			}
		}
	}
}

func TestStatusNumbersWatch(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e,
		repoPage(t, issue(1), issue(2)),
		repoPage(t, issue(1), issue(2), issue(3)))
	setWatchClock(t, e, 1)
	assertGolden(t, "status-numbers-watch", runStatusOK(t, e, "--watch", "1"))
}

func TestStatusNumbersNoMatch(t *testing.T) {
	t.Parallel()
	cases := []struct {
		flags []string
		want  string
	}{
		{[]string{"--search", "zzz"}, "No named issue has a title that contains \"zzz\".\n"},
		{[]string{"--label", "zzz"}, "No named issue has the label \"zzz\".\n"},
		{[]string{"--label", "bug", "--search", "zzz"}, "No named issue has the label \"bug\" and a title that contains \"zzz\".\n"},
	}
	for _, c := range cases {
		for _, args := range [][]string{nil, {"--md"}, {"--watch"}} {
			e := testEnv(t, newRepo(t))
			setPages(t, e, repoPage(t, issue(1, titled("Prune old worktrees"), labeled("bug")), issue(2, titled("zzz"), labeled("zzz"))))
			setWatchClock(t, e, 0)
			if got := strings.TrimSuffix(runStatusOK(t, e, append(append(args, c.flags...), "1")...), leaveAltScreen); !strings.HasSuffix(got, c.want) {
				t.Errorf("status %v %v 1 output = %q, want it to end with %q", args, c.flags, got, c.want)
			}
		}
	}
}

func TestStatusNumbersWatchIssueCloses(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, repoPage(t, issue(1), issue(2)), repoPage(t, issue(2)))
	setWatchClock(t, e, 1)
	if got, want := runStatusOK(t, e, "--watch", "1"), "No named issue is open.\n"+leaveAltScreen; !strings.HasSuffix(got, want) {
		t.Errorf("output = %q, want it to end with %q", got, want)
	}
}

func TestStatusRange(t *testing.T) {
	t.Parallel()
	newEnv := func() *env {
		e := testEnv(t, newRepo(t))
		setRepo(t, e, []gh.Issue{issue(1), issue(3), issue(7)}, nil)
		e.rangeIssues = func(*env, int, int) ([]int, error) {
			t.Error("status looked up the issues in a range")
			return nil, nil
		}
		return e
	}
	if got, want := runStatusOK(t, newEnv(), "2:5"), "Ready to plan\n  #3  unplanned  Issue 3\n"; got != want {
		t.Errorf("status 2:5 = %q, want %q", got, want)
	}
	if got, want := runStatusOK(t, newEnv(), "4:6"), "No named issue is open.\n"; got != want {
		t.Errorf("status 4:6 = %q, want %q", got, want)
	}
	if got, want := runStatusOK(t, newEnv(), "7", "1:2"), "Ready to plan\n  #1  unplanned  Issue 1\n  #7  unplanned  Issue 7\n"; got != want {
		t.Errorf("status 7 1:2 = %q, want %q", got, want)
	}
}

func TestStatusPullRequests(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{name: "open issue", args: []string{"30"}, stdout: "PR #30 closes #3\nReady to plan\n  #3  unplanned  Issue 3\n"},
		{name: "closed issue", args: []string{"31", "1"}, stdout: "PR #31 closes #2\nReady to plan\n  #1  unplanned  Issue 1\n"},
		{name: "no issue", args: []string{"32"}, code: 1, stdout: "PR #32 closes no issue in this repository\n", stderr: "bot-sessions status: found no issue to list\n"},
		{name: "pull request range", args: []string{"--prs-only", "30:40"}, stdout: "PR #30 closes #3\nPR #31 closes #2\nPR #32 closes no issue in this repository\nReady to plan\n  #3  unplanned  Issue 3\n"},
		{name: "typed closed issue", args: []string{"2"}, code: 2, stderr: "bot-sessions status: #2 is not an open issue in this repository\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := testEnv(t, newRepo(t))
			setRepo(t, e, []gh.Issue{issue(1), issue(3)}, nil)
			setPRs(t, e, map[int][]int{30: {3}, 31: {2}, 32: {}}, nil)
			e.rangePRs = func(_ *env, first, last int) ([]int, error) { return []int{30, 31, 32}, nil }
			var stdout, stderr bytes.Buffer
			code := e.run(append([]string{"status"}, tc.args...), &stdout, &stderr)
			if code != tc.code || stdout.String() != tc.stdout || stderr.String() != tc.stderr {
				t.Errorf("status %q: exit code = %d, stdout = %q, stderr = %q; want %d, %q and %q", tc.args, code, stdout.String(), stderr.String(), tc.code, tc.stdout, tc.stderr)
			}
		})
	}
}

func TestStatusAll(t *testing.T) {
	t.Parallel()
	newEnv := func() *env {
		e := testEnv(t, newRepo(t))
		setRepo(t, e, []gh.Issue{issue(1), issue(3)}, nil)
		return e
	}
	all := runStatusOK(t, newEnv(), "--all")
	if want := "Ready to plan\n  #1  unplanned  Issue 1\n  #3  unplanned  Issue 3\n"; all != want {
		t.Errorf("status --all = %q, want %q", all, want)
	}
	if bare := runStatusOK(t, newEnv()); bare != all {
		t.Errorf("status = %q, want the --all output %q", bare, all)
	}
}

func TestStatusNumbersNotOpen(t *testing.T) {
	t.Parallel()
	const want = "bot-sessions status: #2 is not an open issue in this repository\n" +
		"bot-sessions status: #9 is not an open issue in this repository\n"
	for _, args := range [][]string{nil, {"--watch"}} {
		e := testEnv(t, newRepo(t))
		setRepo(t, e, []gh.Issue{issue(1, subIssues(ref(2, "CLOSED")))}, nil)
		setWatchClock(t, e, 0)
		setTerminal(t, e, false)
		var stdout, stderr bytes.Buffer
		if code := e.run(append(append([]string{"status"}, args...), "2", "1", "9"), &stdout, &stderr); code != 2 {
			t.Fatalf("status %v exit code = %d, want 2", args, code)
		}
		if got := stderr.String(); got != want {
			t.Errorf("status %v stderr = %q, want %q", args, got, want)
		}
		if stdout.Len() > 0 {
			t.Errorf("status %v stdout = %q, want it empty", args, stdout.String())
		}
	}
	e := testEnv(t, newRepo(t))
	setRepo(t, e, []gh.Issue{issue(1)}, nil)
	statusLine(t, runStatusOK(t, e, "1"), 1)
}

func TestStatusArgumentErrors(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"x"}, "bot-sessions status: \"x\" is neither an issue number nor a range FIRST:LAST\nusage: " + statusUsage + "\n"},
		{[]string{"0"}, "bot-sessions status: \"0\" is neither an issue number nor a range FIRST:LAST\nusage: " + statusUsage + "\n"},
		{[]string{"400:395"}, "bot-sessions status: \"400:395\" is a range whose FIRST is greater than its LAST\nusage: " + statusUsage + "\n"},
		{[]string{"--all", "14"}, "bot-sessions status: --all can't be used with numbers\nusage: " + statusUsage + "\n"},
		{[]string{"--issues-only", "--prs-only", "14"}, "bot-sessions status: --issues-only can't be used with --prs-only\nusage: " + statusUsage + "\n"},
		{[]string{"--prs-only"}, "bot-sessions status: --prs-only needs at least one number or range\nusage: " + statusUsage + "\n"},
		{[]string{"--all", "--around"}, "bot-sessions status: --around needs issue numbers\n"},
		{[]string{"--expand"}, "bot-sessions status: --expand needs issue numbers\n"},
		{[]string{"--chain"}, "bot-sessions status: --chain needs issue numbers\n"},
		{[]string{"--around"}, "bot-sessions status: --around needs issue numbers\n"},
		{[]string{"--blocked-by", "x"}, "bot-sessions status: --blocked-by: \"x\" is not an issue number\n"},
		{[]string{"--blocked-by", "0"}, "bot-sessions status: --blocked-by: \"0\" is not an issue number\n"},
		{[]string{"--blocked-by", "#3"}, "bot-sessions status: --blocked-by: \"#3\" is not an issue number\n"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := e.run(append([]string{"status"}, tt.args...), &stdout, &stderr); code != 2 {
				t.Fatalf("exit code = %d, want 2", code)
			}
			if got := stderr.String(); got != tt.want {
				t.Errorf("stderr = %q, want %q", got, tt.want)
			}
		})
	}
	t.Run("--md 142", func(t *testing.T) {
		e := testEnv(t, newRepo(t))
		setRepo(t, e, []gh.Issue{issue(142)}, nil)
		if got, want := runStatusOK(t, e, "--md", "142"), "## Ready to plan\n\n- #142 Issue 142 (unplanned)\n"; got != want {
			t.Errorf("output = %q, want %q", got, want)
		}
	})
	t.Run("--blocked-by 1", func(t *testing.T) {
		e := testEnv(t, newRepo(t))
		setRepo(t, e, []gh.Issue{issue(1), issue(2, blockedBy(ref(1, "OPEN")))}, nil)
		if got, want := runStatusOK(t, e, "--blocked-by", "1"), "Blocked\n  #2  #1  Issue 2\n"; got != want {
			t.Errorf("output = %q, want %q", got, want)
		}
	})
	t.Run("--expand 10", func(t *testing.T) {
		e := testEnv(t, newRepo(t))
		setRepo(t, e, []gh.Issue{issue(10)}, nil)
		if got, want := runStatusOK(t, e, "--expand", "10"), "Ready to plan\n  #10  unplanned  Issue 10\n"; got != want {
			t.Errorf("output = %q, want %q", got, want)
		}
	})
}

func setWatchKeys(t *testing.T, e *env, ks <-chan keys.Key, restore func()) {
	t.Helper()
	e.watchKeys = func() (<-chan keys.Key, func()) { return ks, restore }
}

// spun is the spinner's output during a refresh that ends before it turns.
const spun = "Refreshing |\r\x1b[K"

// setWatchClock fixes now at 15:04:05, keeps the spinner still, treats stdout
// as a terminal and lets the watch loop refresh the given number of times.
func setWatchClock(t *testing.T, e *env, refreshes int) {
	t.Helper()
	setTerminal(t, e, true)
	setWatchKeys(t, e, nil, func() {})
	e.spinEvery = time.Hour
	clock := time.Date(2026, 1, 2, 15, 4, 5, 0, time.Local)
	e.now = func() time.Time { return clock }
	e.sleep = func(ctx context.Context, d time.Duration) bool {
		if refreshes == 0 {
			return false
		}
		refreshes--
		clock = clock.Add(d)
		return true
	}
}

func repoPage(t *testing.T, issues ...gh.Issue) []byte {
	t.Helper()
	var resp repoResponse
	resp.Data.Repository.NameWithOwner = "o/r"
	resp.Data.Repository.Issues.Nodes = issues
	b, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestStatusWatchRefreshes(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, repoPage(t, issue(1), issue(2, blockedBy(ref(1, "OPEN")))), repoPage(t, issue(2)))
	setWatchClock(t, e, 1)
	assertGolden(t, "status-watch", runStatusOK(t, e, "--watch"))
}

func TestStatusWatchPlainRefreshes(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, repoPage(t, issue(1), issue(2, blockedBy(ref(1, "OPEN")))), repoPage(t, issue(2)))
	setWatchClock(t, e, 1)
	setTerminal(t, e, false)
	out := runStatusOK(t, e, "--watch")
	assertGolden(t, "status-watch-plain", out)
	if strings.ContainsAny(out, "\x1b\r") {
		t.Errorf("output = %q, want it without escape codes or carriage returns", out)
	}
}

func TestStatusWatchPlainFailedRefresh(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, repoPage(t, issue(1)))
	inner := e.loadRepo
	calls := 0
	e.loadRepo = func(le *env, ctx context.Context, root, remote string) (gh.Repo, error) {
		calls++
		if calls == 2 {
			return gh.Repo{}, errors.New("gh api graphql: exit status 1: rate limited")
		}
		return inner(le, ctx, root, remote)
	}
	setWatchClock(t, e, 1)
	setTerminal(t, e, false)
	out := runStatusOK(t, e, "--watch", "--interval", "10s")
	want := "Updated 15:04:05. Refreshes every 10s. Press Ctrl+C to stop.\n\n" +
		"Ready to plan\n  #1  unplanned  Issue 1\n" +
		"\nRefresh at 15:04:15 failed: gh api graphql: exit status 1: rate limited\n"
	if out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
}

func TestStatusWatchPlainHidesSpinner(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, repoPage(t, issue(1)))
	setWatchClock(t, e, 0)
	setTerminal(t, e, false)
	e.spinEvery = time.Millisecond
	inner := e.loadRepo
	e.loadRepo = func(le *env, ctx context.Context, root, remote string) (gh.Repo, error) {
		time.Sleep(50 * time.Millisecond)
		return inner(le, ctx, root, remote)
	}
	out := runStatusOK(t, e, "--watch")
	want := "Updated 15:04:05. Refreshes every 30s. Press Ctrl+C to stop.\n\nReady to plan\n  #1  unplanned  Issue 1\n"
	if out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
}

func TestStatusWatchNoOpenIssues(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, repoPage(t))
	setWatchClock(t, e, 0)
	assertGolden(t, "status-watch-empty", runStatusOK(t, e, "--watch"))
}

func TestStatusWatchIntervalIncludesFetchTime(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, repoPage(t, issue(1)), repoPage(t, issue(1)))
	clock := time.Date(2026, 1, 2, 15, 4, 5, 0, time.Local)
	e.now = func() time.Time { return clock }
	inner := e.loadRepo
	e.loadRepo = func(le *env, ctx context.Context, root, remote string) (gh.Repo, error) {
		clock = clock.Add(3 * time.Second)
		return inner(le, ctx, root, remote)
	}
	var waits []time.Duration
	e.sleep = func(ctx context.Context, d time.Duration) bool {
		waits = append(waits, d)
		clock = clock.Add(d)
		return len(waits) < 2
	}
	runStatusOK(t, e, "--watch")
	if got, want := fmt.Sprint(waits), "[27s 27s]"; got != want {
		t.Errorf("waits = %s, want %s", got, want)
	}
}

func TestStatusWatchKeepsViewAfterFailedRefresh(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, repoPage(t, issue(1)))
	inner := e.loadRepo
	calls := 0
	e.loadRepo = func(le *env, ctx context.Context, root, remote string) (gh.Repo, error) {
		calls++
		if calls == 2 {
			return gh.Repo{}, errors.New("gh api graphql: exit status 1: rate limited")
		}
		return inner(le, ctx, root, remote)
	}
	setWatchClock(t, e, 1)
	out := runStatusOK(t, e, "--watch", "--interval", "10s")
	frame := clearScreen + "Updated 15:04:05. Refreshes every 10s. Press Ctrl+C to stop.\n\n" +
		"Ready to plan\n  #1  unplanned  Issue 1\n"
	want := spun + enterAltScreen + frame + "\n" + spun +
		frame + "\nRefresh at 15:04:15 failed: gh api graphql: exit status 1: rate limited\n" + leaveAltScreen
	if out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
}

func TestStatusWatchStopsQuietlyWhenInterruptedDuringRefresh(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, repoPage(t, issue(1)))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inner := e.loadRepo
	calls := 0
	e.loadRepo = func(le *env, ctx context.Context, root, remote string) (gh.Repo, error) {
		calls++
		if calls == 2 {
			cancel()
			return gh.Repo{}, errors.New("gh api graphql: exit status 1: interrupted")
		}
		return inner(le, ctx, root, remote)
	}
	setWatchClock(t, e, 1)
	var stdout, stderr bytes.Buffer
	if code := e.watchStatus(ctx, &stdout, &stderr, 30*time.Second, statusFilter{}); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	want := spun + enterAltScreen + clearScreen + "Updated 15:04:05. Refreshes every 30s. Press Ctrl+C to stop.\n\n" +
		"Ready to plan\n  #1  unplanned  Issue 1\n" +
		"\n" + spun + leaveAltScreen
	if got := stdout.String(); got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestStatusWatchStopsWithoutWaitingForAHungRefresh(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, repoPage(t, issue(1)))
	ctx, cancel := context.WithCancel(context.Background())
	release := make(chan struct{})
	defer close(release)
	inner := e.loadRepo
	calls := 0
	e.loadRepo = func(le *env, ctx context.Context, root, remote string) (gh.Repo, error) {
		calls++
		if calls == 2 {
			cancel()
			<-release
			return gh.Repo{}, errors.New("gh api graphql: interrupted")
		}
		return inner(le, ctx, root, remote)
	}
	setWatchClock(t, e, 1)
	code := make(chan int, 1)
	go func() { code <- e.watchStatus(ctx, io.Discard, io.Discard, 30*time.Second, statusFilter{}) }()
	select {
	case c := <-code:
		if c != 0 {
			t.Errorf("exit code = %d, want 0", c)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watchStatus still waits on the refresh 5s after the interrupt")
	}
}

func TestStatusWatchStopsQuietlyWhenInterruptedDuringFirstFetch(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setProjects(t, e, t.TempDir())
	stubGhRepo(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	e.loadRepo = func(le *env, ctx context.Context, root, remote string) (gh.Repo, error) {
		cancel()
		<-ctx.Done()
		return gh.Repo{}, errors.New("gh api graphql: exit status 1: interrupted")
	}
	setWatchClock(t, e, 0)
	var stdout, stderr bytes.Buffer
	if code := e.watchStatus(ctx, &stdout, &stderr, 30*time.Second, statusFilter{}); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if stdout.String() != spun || stderr.Len() != 0 {
		t.Errorf("stdout = %q, stderr = %q, want %q and empty", stdout.String(), stderr.String(), spun)
	}
}

func TestStatusWatchSpinnerTurnsDuringASlowRefresh(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, repoPage(t, issue(1)))
	setWatchClock(t, e, 0)
	e.spinEvery = time.Millisecond
	inner := e.loadRepo
	e.loadRepo = func(le *env, ctx context.Context, root, remote string) (gh.Repo, error) {
		time.Sleep(50 * time.Millisecond)
		return inner(le, ctx, root, remote)
	}
	out := runStatusOK(t, e, "--watch")
	if want := "Refreshing |\rRefreshing /\rRefreshing -\rRefreshing \\"; !strings.HasPrefix(out, want) {
		t.Errorf("output = %q, want it to start with %q", out, want)
	}
}

func TestStatusWatchFirstFetchFails(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	fakeStatusTools(t, e)
	stubGhRepo(t, e)
	e.loadRepo = func(*env, context.Context, string, string) (gh.Repo, error) {
		return gh.Repo{}, gh.ErrNotInstalled
	}
	setProjects(t, e, t.TempDir())
	setWatchClock(t, e, 0)
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"status", "--watch"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if got, want := stderr.String(), "bot-sessions status: gh is not installed or not on PATH\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if got := stdout.String(); got != spun {
		t.Errorf("stdout = %q, want %q", got, spun)
	}
}

// numberedLines returns a frame of n lines named line 1 to line n.
func numberedLines(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

// screenLog records what a 6-row screen draws after each step, with ESC
// written as ^[.
type screenLog struct {
	buf bytes.Buffer
	scr *screen
	log strings.Builder
}

func newScreenLog() *screenLog {
	return newScreenLogWidth(0)
}

func newScreenLogWidth(width int) *screenLog {
	l := &screenLog{}
	l.scr = &screen{w: &l.buf, width: func() int { return width }, height: func() int { return 6 }}
	l.scr.enter()
	l.buf.Reset()
	return l
}

func (l *screenLog) step(name string, do func()) {
	do()
	fmt.Fprintf(&l.log, "--- %s\n%s\n", name, strings.ReplaceAll(l.buf.String(), "\x1b", "^["))
	l.buf.Reset()
}

func (l *screenLog) keys(ks ...keys.Key) {
	names := map[keys.Key]string{keys.Up: "Up", keys.Down: "Down", keys.PageUp: "Page Up", keys.PageDown: "Page Down", keys.Home: "Home", keys.End: "End"}
	for _, k := range ks {
		l.step(names[k], func() { l.scr.scroll(k) })
	}
}

func TestScreenScroll(t *testing.T) {
	t.Parallel()
	l := newScreenLog()
	l.step("show 12 lines", func() { l.scr.show(numberedLines(12)) })
	l.keys(keys.Down, keys.Up, keys.Up, keys.PageDown, keys.PageDown, keys.Down, keys.PageUp, keys.Home, keys.End)
	l.step("show 8 lines", func() { l.scr.show(numberedLines(8)) })
	assertGolden(t, "screen-scroll", l.log.String())
}

func TestScreenShortFrameStaysPut(t *testing.T) {
	t.Parallel()
	l := newScreenLog()
	l.step("show 3 lines", func() { l.scr.show(numberedLines(3)) })
	l.keys(keys.Down, keys.PageDown, keys.End, keys.Up, keys.Home)
	assertGolden(t, "screen-short", l.log.String())
}

func TestScreenSpinnerOnLastRow(t *testing.T) {
	t.Parallel()
	l := newScreenLog()
	l.step("show 12 lines", func() { l.scr.show(numberedLines(12)) })
	l.step("spin", func() { l.scr.spin("Refreshing |") })
	l.keys(keys.Down)
	l.step("stop spinning", func() { l.scr.spin("") })
	assertGolden(t, "screen-spinner", l.log.String())
}

func TestScreenRefreshKeepsPosition(t *testing.T) {
	t.Parallel()
	l := newScreenLog()
	l.scr.show(numberedLines(12))
	l.scr.scroll(keys.Down)
	l.scr.scroll(keys.Down)
	l.buf.Reset()
	l.scr.show(strings.ReplaceAll(numberedLines(12), "line", "row"))
	if got, want := l.buf.String(), clearScreen+"row 3\nrow 4\nrow 5\nrow 6\nrow 7"; got != want {
		t.Errorf("redraw = %q, want %q", got, want)
	}
}

func TestScreenWrapsWideLines(t *testing.T) {
	t.Parallel()
	l := newScreenLogWidth(10)
	l.step("show a 25-character line", func() { l.scr.show("first\n" + strings.Repeat("abcde", 5) + "\nlast 1\nlast 2\nlast 3\n") })
	l.keys(keys.End, keys.Up)
	assertGolden(t, "screen-wrap", l.log.String())
}

func TestStatusWatchScrollRedraws(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, repoPage(t, issue(1), issue(2), issue(3), issue(4)))
	setWatchClock(t, e, 0)
	e.termHeight = func(io.Writer) int { return 4 }
	ks := make(chan keys.Key)
	setWatchKeys(t, e, ks, func() {})
	var stdout bytes.Buffer
	e.sleep = func(ctx context.Context, d time.Duration) bool {
		ks <- keys.Down
		ks <- keys.Quit
		<-ctx.Done()
		return false
	}
	if code := e.watchStatus(context.Background(), &stdout, io.Discard, 30*time.Second, statusFilter{}); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	header := "Updated 15:04:05. Refreshes every 30s. Scroll with the arrow keys. Press q to stop."
	want := spun + enterAltScreen + wheelOn +
		clearScreen + header + "\n\nReady to plan" +
		clearScreen + "\nReady to plan\n  #1  unplanned  Issue 1" +
		wheelOff + leaveAltScreen
	if got := stdout.String(); got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestStatusWatchQuit(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, repoPage(t, issue(1)))
	setWatchClock(t, e, 0)
	ks := make(chan keys.Key, 1)
	var stdout bytes.Buffer
	var atRestore string
	setWatchKeys(t, e, ks, func() { atRestore = stdout.String() })
	e.sleep = func(ctx context.Context, d time.Duration) bool {
		ks <- keys.Quit
		<-ctx.Done()
		return false
	}
	var stderr bytes.Buffer
	if code := e.watchStatus(context.Background(), &stdout, &stderr, 30*time.Second, statusFilter{}); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	want := spun + enterAltScreen + wheelOn + clearScreen + "Updated 15:04:05. Refreshes every 30s. Scroll with the arrow keys. Press q to stop.\n\n" +
		"Ready to plan\n  #1  unplanned  Issue 1\n" + wheelOff + leaveAltScreen
	if got := stdout.String(); got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
	if want := strings.TrimSuffix(want, wheelOff+leaveAltScreen); atRestore != want {
		t.Errorf("output at restore = %q, want %q", atRestore, want)
	}
}

func TestStatusWatchFlagErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"--watch", "--md"}, "bot-sessions status: --watch can't be used with --md\n"},
		{[]string{"--interval", "10s"}, "bot-sessions status: --interval needs --watch\n"},
		{[]string{"--watch", "--interval", "0"}, "bot-sessions status: --interval must be more than 0, got 0s\n"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			e := testEnv(t, newRepo(t))
			setRepo(t, e, []gh.Issue{issue(1)}, nil)
			setWatchClock(t, e, 0)
			var stdout, stderr bytes.Buffer
			if code := e.run(append([]string{"status"}, tt.args...), &stdout, &stderr); code != 2 {
				t.Fatalf("exit code = %d, want 2", code)
			}
			if got := stderr.String(); got != tt.want {
				t.Errorf("stderr = %q, want %q", got, tt.want)
			}
		})
	}
	t.Run("--watch", func(t *testing.T) {
		e := testEnv(t, newRepo(t))
		setRepo(t, e, []gh.Issue{issue(1)}, nil)
		setWatchClock(t, e, 0)
		if out := runStatusOK(t, e, "--watch"); !strings.HasPrefix(out, spun+enterAltScreen+clearScreen+"Updated 15:04:05. Refreshes every 30s.") || !strings.HasSuffix(out, leaveAltScreen) {
			t.Errorf("output = %q", out)
		}
	})
}

func TestStatusReportsMissingGh(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e)
	e.goos = "linux"
	e.lookPath = missingTool("gh")
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"status"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	want := "bot-sessions status: gh is not installed; see https://github.com/cli/cli/blob/trunk/docs/install_linux.md\n"
	if got := stderr.String(); got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty", stdout.String())
	}
}

func TestStatusReportsUnreadableVersion(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e)
	e.goos = "darwin"
	e.toolVersion = fakeVersionOutput("gh", "gh dev\n")
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"status"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if got, want := stderr.String(), "bot-sessions status: gh --version printed \"gh dev\", which lacks a version number; update it with: brew upgrade gh\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty", stdout.String())
	}
}

func TestStatusReportsSignedOutGh(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e)
	e.ghAuth = ghSignedOut
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"status"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if got, want := stderr.String(), "bot-sessions status: gh is signed out; run: gh auth login\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty", stdout.String())
	}
}

func TestStatusReadsUpstreamRepository(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	mustGit(t, dir, "remote", "add", "upstream", "https://github.com/o/u.git")
	setPages(t, e, repoPage(t, issue(1)))
	e.ghRepo = defaultGhRepo
	var repos []string
	inner := e.loadRepo
	e.loadRepo = func(le *env, ctx context.Context, root, remote string) (gh.Repo, error) {
		_, repo, err := le.ghRepo(le, root, remote)
		if err != nil {
			return gh.Repo{}, err
		}
		repos = append(repos, repo)
		return inner(le, ctx, root, remote)
	}
	runStatusOK(t, e)
	if got := strings.Join(repos, ","); got != "github.com/o/u" {
		t.Errorf("repositories = %q, want github.com/o/u", got)
	}
}

func setUnblockedRepo(t *testing.T) *env {
	dir := newRepo(t)
	e := testEnv(t, dir)
	writeNested(t, filepath.Join(dir, "plans", "5.md"), "plan\n")
	setRepo(t, e, []gh.Issue{
		issue(1, blockedBy(ref(90, "CLOSED"), ref(91, "CLOSED"))),
		// #2 still waits on #92.
		issue(2, blockedBy(ref(90, "CLOSED"), ref(92, "OPEN"))),
		issue(3),
		issue(4, blockedBy(refIn("o/x", 1, "CLOSED"))),
		issue(5, blockedBy(ref(90, "CLOSED"))),
		// Only one of the parent's sub-issues had blockers.
		issue(10, subIssues(ref(11, "OPEN"), ref(12, "OPEN"))),
		issue(11, parentOf(10), blockedBy(ref(90, "CLOSED"))),
		issue(12, parentOf(10)),
		// #20's own blockers have closed, and its parent's blocker is open.
		issue(20, parentOf(21), blockedBy(ref(90, "CLOSED"))),
		issue(21, blockedBy(ref(92, "OPEN")), subIssues(ref(20, "OPEN"))),
		issue(92),
	}, nil)
	return e
}

func TestStatusUnblocked(t *testing.T) {
	t.Parallel()
	for _, flag := range []string{"--unblocked-by", "-u"} {
		t.Run(flag, func(t *testing.T) {
			e := setUnblockedRepo(t)
			assertGolden(t, "status-unblocked", runStatusOK(t, e, flag))
		})
	}
}

func TestStatusUnblockedMarkdown(t *testing.T) {
	t.Parallel()
	e := setUnblockedRepo(t)
	assertGolden(t, "status-unblocked.md", runStatusOK(t, e, "--unblocked-by", "--md"))
}

func TestStatusUnblockedWatch(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e,
		repoPage(t, issue(1, blockedBy(ref(3, "CLOSED"))), issue(2, blockedBy(ref(3, "CLOSED"), ref(4, "OPEN"))), issue(4)),
		repoPage(t, issue(1, blockedBy(ref(3, "CLOSED"))), issue(2, blockedBy(ref(3, "CLOSED"), ref(4, "CLOSED")))))
	setWatchClock(t, e, 1)
	assertGolden(t, "status-unblocked-watch", runStatusOK(t, e, "--watch", "--unblocked-by"))
}

func TestStatusUnblockedWithFilters(t *testing.T) {
	t.Parallel()
	cases := []struct {
		flags []string
		want  string
	}{
		{[]string{"--label", "bug"}, "Ready to plan\n  #1  unplanned  bug  Prune old worktrees\n  #3  unplanned  bug  Fix the approval hook\n"},
		{[]string{"--search", "prune"}, "Ready to plan\n  #1  unplanned  bug   Prune old worktrees\n  #2  unplanned  feat  Prune closed sessions\n"},
		{[]string{"1", "3", "4"}, "Ready to plan\n  #1  unplanned  bug  Prune old worktrees\n  #3  unplanned  bug  Fix the approval hook\n"},
	}
	for _, c := range cases {
		t.Run(strings.Join(c.flags, " "), func(t *testing.T) {
			e := testEnv(t, newRepo(t))
			setRepo(t, e, []gh.Issue{
				issue(1, titled("Prune old worktrees"), labeled("bug"), blockedBy(ref(9, "CLOSED"))),
				// #2 fails --label, #3 fails --search and #4 fails --unblocked-by.
				issue(2, titled("Prune closed sessions"), labeled("feat"), blockedBy(ref(9, "CLOSED"))),
				issue(3, titled("Fix the approval hook"), labeled("bug"), blockedBy(ref(9, "CLOSED"))),
				issue(4, titled("Prune plans"), labeled("bug")),
			}, nil)
			if got := runStatusOK(t, e, append([]string{"--unblocked-by"}, c.flags...)...); got != c.want {
				t.Errorf("output = %q, want %q", got, c.want)
			}
		})
	}
}

func TestStatusUnblockedNoMatch(t *testing.T) {
	t.Parallel()
	cases := []struct {
		flags []string
		want  string
	}{
		{[]string{"--unblocked-by"}, "No open issue waits only on closed blockers.\n"},
		{[]string{"--unblocked-by", "--label", "bug"}, "No open issue has the label \"bug\" and waits only on closed blockers.\n"},
		{[]string{"--unblocked-by", "1", "2"}, "No named issue waits only on closed blockers.\n"},
	}
	for _, c := range cases {
		for _, args := range [][]string{nil, {"--md"}, {"--watch"}} {
			e := testEnv(t, newRepo(t))
			setPages(t, e, repoPage(t,
				issue(1, labeled("bug")),
				issue(2, labeled("bug"), blockedBy(ref(1, "OPEN"), ref(3, "CLOSED")))))
			setWatchClock(t, e, 0)
			if got := strings.TrimSuffix(runStatusOK(t, e, append(args, c.flags...)...), leaveAltScreen); !strings.HasSuffix(got, c.want) {
				t.Errorf("status %v %v output = %q, want it to end with %q", args, c.flags, got, c.want)
			}
		}
	}
}

func TestStatusWatchRedrawsWhenCopyChanges(t *testing.T) {
	t.Parallel()
	for _, changed := range []bool{true, false} {
		e := testEnv(t, newRepo(t))
		pages := [][]byte{repoPage(t, issue(1))}
		if changed {
			pages = append(pages, repoPage(t, issue(1), issue(2)))
		}
		setPages(t, e, pages...)
		setTerminal(t, e, false)
		e.spinEvery = time.Hour
		e.copyTick = time.Second
		clock := time.Date(2026, 1, 2, 15, 4, 5, 0, time.Local)
		e.now = func() time.Time { return clock }
		r := ghcopy.Repo{Host: "github.com", Name: "o/r"}
		db := openTestCopy(t, e)
		if err := db.Track(r); err != nil {
			t.Fatal(err)
		}
		if err := db.Save(r, nil, nil, &ghcopy.Refresh{At: clock.Add(-time.Minute)}); err != nil {
			t.Fatal(err)
		}
		sleeps := 0
		e.sleep = func(_ context.Context, d time.Duration) bool {
			sleeps++
			if sleeps > 3 {
				return false
			}
			clock = clock.Add(d)
			if changed && sleeps == 1 {
				if err := db.Save(r, []ghcopy.Item{{Number: 2, State: "OPEN"}}, nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			return true
		}
		out := runStatusOK(t, e, "--watch")
		first := "Updated 15:04:05. Refreshes every 30s. Press Ctrl+C to stop.\n" +
			"The local copy of github.com/o/r was refreshed at 15:03:05.\n\n" +
			"Ready to plan\n  #1  unplanned  Issue 1\n"
		if !strings.HasPrefix(out, first) {
			t.Errorf("changed %v: output = %q, want it to start with %q", changed, out, first)
		}
		redrawn := strings.Contains(out, "Updated 15:04:06.") && strings.Contains(out, "#2  unplanned  Issue 2")
		if redrawn != changed || (!changed && out != first) {
			t.Errorf("changed %v: output = %q, redrawn after 1s: %v", changed, out, redrawn)
		}
	}
}

func TestStatusWatchFailedRefreshWaitsForNextChange(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setPages(t, e, repoPage(t, issue(1)))
	inner, loads := e.loadRepo, 0
	e.loadRepo = func(le *env, ctx context.Context, root, remote string) (gh.Repo, error) {
		loads++
		if loads > 1 {
			return gh.Repo{}, errors.New("database is locked")
		}
		return inner(le, ctx, root, remote)
	}
	setTerminal(t, e, false)
	e.spinEvery = time.Hour
	e.copyTick = time.Second
	clock := time.Date(2026, 1, 2, 15, 4, 5, 0, time.Local)
	e.now = func() time.Time { return clock }
	r := ghcopy.Repo{Host: "github.com", Name: "o/r"}
	db := openTestCopy(t, e)
	if err := db.Track(r); err != nil {
		t.Fatal(err)
	}
	if err := db.Save(r, nil, nil, &ghcopy.Refresh{At: clock}); err != nil {
		t.Fatal(err)
	}
	sleeps := 0
	e.sleep = func(_ context.Context, d time.Duration) bool {
		sleeps++
		if sleeps > 4 {
			return false
		}
		clock = clock.Add(d)
		if sleeps == 1 {
			if err := db.Save(r, []ghcopy.Item{{Number: 2, State: "OPEN"}}, nil, nil); err != nil {
				t.Fatal(err)
			}
		}
		return true
	}
	runStatusOK(t, e, "--watch")
	if loads != 2 {
		t.Errorf("loads = %d, want 2: the first and the one after the change", loads)
	}
}
