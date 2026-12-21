package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/issueflags"
)

func TestLatestToolsCommands(t *testing.T) {
	if os.Getenv("LATEST_TOOLS_INTEGRATION") != "1" {
		t.Skip("Set LATEST_TOOLS_INTEGRATION=1 to run against GitHub.")
	}
	repo, token := os.Getenv("LATEST_TOOLS_TEST_REPO"), os.Getenv("LATEST_TOOLS_TEST_TOKEN")
	if repo == "" || token == "" {
		t.Fatal("Set LATEST_TOOLS_TEST_REPO and LATEST_TOOLS_TEST_TOKEN.")
	}
	if !regexp.MustCompile(`^[a-zA-Z0-9-]+/[a-zA-Z0-9_.-]+$`).MatchString(repo) {
		t.Fatal("LATEST_TOOLS_TEST_REPO must name an owner and repository on github.com.")
	}
	if strings.EqualFold(repo, "joshwlivingston/bot-sessions") || strings.EqualFold(repo, os.Getenv("GITHUB_REPOSITORY")) {
		t.Fatal("LATEST_TOOLS_TEST_REPO must be separate from the source repository.")
	}
	t.Setenv(gh.TokenEnv, token)
	t.Setenv("GH_TOKEN", token)
	t.Setenv("GH_HOST", "github.com")
	t.Setenv("GH_REPO", "")
	t.Setenv("GH_CONFIG_DIR", t.TempDir())
	t.Setenv("GH_PROMPT_DISABLED", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	t.Setenv(modeEnv, "")

	dir := filepath.Join(t.TempDir(), "repo")
	e := newEnvIn(dir, nil)
	path := "repos/" + repo
	out, err := e.gh.Output("", nil, "api", path, "--jq", ".full_name")
	latestToolsCheck(t, err)
	if !strings.EqualFold(strings.TrimSpace(string(out)), repo) {
		t.Fatal("GitHub returned a different repository for LATEST_TOOLS_TEST_REPO.")
	}

	t.Run("auth and clone", func(t *testing.T) {
		latestToolsCheck(t, defaultGhAuth(newEnvIn(filepath.Dir(dir), nil)))
		latestToolsCheck(t, e.gh.Clone(repo, dir))
		if remote := e.git.RemoteRepo(dir, "origin"); !strings.EqualFold(remote, repo) {
			t.Fatalf("clone points to %q, want %q", remote, repo)
		}
		cmd := e.git.Cmd(dir, "credential", "fill")
		cmd.Stdin = strings.NewReader("protocol=https\nhost=github.com\n\n")
		out, err := cmd.Output()
		if err != nil || !slices.Contains(strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n"), "password="+token) {
			t.Fatal("git credential fill did not return the token through gh auth git-credential.")
		}
	})
	if t.Failed() {
		return
	}

	t.Run("permission probes", func(t *testing.T) {
		for _, probe := range readAccesses {
			latestToolsProbe(t, e, repo, probe, true, http.StatusOK)
		}
		for _, probe := range writeAccesses {
			latestToolsProbe(t, e, repo, probe, false, http.StatusUnprocessableEntity)
		}
	})

	fixture := "latest-tools-" + strings.ToLower(rand.Text())
	base, head := fixture+"-base", fixture+"-head"
	owner, _, _ := strings.Cut(repo, "/")
	t.Cleanup(func() {
		latestToolsCleanup(t, e, path+"/pulls?state=open&head="+owner+":"+head, path+"/pulls", ".[] | .number")
		latestToolsCleanup(t, e, path+"/issues?state=open&per_page=100", path+"/issues",
			".[] | select(.title | startswith("+strconv.Quote(fixture)+")) | .number")
		branches, err := e.git.RemoteHeads(dir, "origin")
		if err != nil {
			t.Error(latestToolsError(err))
			return
		}
		for _, branch := range []string{head, base} {
			if slices.Contains(branches, branch) {
				if err := e.git.Run(dir, "push", "origin", "--delete", branch); err != nil {
					t.Error(latestToolsError(err))
				}
			}
		}
	})

	body := "Fixture for the GitHub CLI integration tests."
	bodyFile := filepath.Join(t.TempDir(), "issue.md")
	latestToolsCheck(t, os.WriteFile(bodyFile, []byte(body), 0600))
	blockerOutput, err := e.gh.Input(dir, strings.NewReader(body), "issue", "create",
		"--repo", repo, "--title", fixture+" blocker", "--body-file", "-")
	latestToolsCheck(t, err)
	blocker := latestToolsIssueNumber(t, blockerOutput, repo)
	parent := latestToolsRunIssue(t, e, repo, issueflags.Request{Repo: repo, Title: fixture + " parent", BodyFile: bodyFile})
	title := fixture + " child"
	started := time.Now().Add(-time.Minute)
	child := latestToolsRunIssue(t, e, repo, issueflags.Request{
		Title: title, BodyFile: bodyFile, Parent: parent,
		Blockers: []issueflags.Target{{Number: blocker}},
	})
	childNumber, err := strconv.Atoi(child)
	latestToolsCheck(t, err)
	host, ghRepo, err := defaultGhRepo(e, dir, "origin")
	latestToolsCheck(t, err)
	threads, err := e.gh.IssueThreads(dir, ghRepo, []int{childNumber})
	latestToolsCheck(t, err)
	if len(threads) != 1 || threads[0].Number != childNumber || threads[0].Title != title ||
		strings.TrimSpace(threads[0].Body) != body {
		t.Fatalf("unexpected issue thread: %+v", threads)
	}
	for _, link := range []struct {
		endpoint    string
		issueNumber string
	}{
		{path + "/issues/" + child + "/dependencies/blocked_by", blocker},
		{path + "/issues/" + parent + "/sub_issues", child},
	} {
		out, err := e.gh.Output(dir, nil, "api", link.endpoint, "--jq", ".[].number")
		latestToolsCheck(t, err)
		if strings.TrimSpace(string(out)) != link.issueNumber {
			t.Errorf("%s returned %q, want %s", link.endpoint, out, link.issueNumber)
		}
	}
	states, err := e.gh.IssueStates(t.Context(), host, ghRepo, []int{childNumber})
	latestToolsCheck(t, err)
	if states[childNumber] != "OPEN" {
		t.Errorf("issue #%d state is %q, want OPEN", childNumber, states[childNumber])
	}
	t.Run("Changed", func(t *testing.T) {
		changed, err := e.gh.Changed(t.Context(), host, ghRepo, []int{childNumber})
		latestToolsCheck(t, err)
		finished := time.Now().Add(time.Minute)
		if when := changed[childNumber]; len(changed) != 1 || when.Before(started) || when.After(finished) {
			t.Errorf("Changed returned %v, want issue #%d changed between %s and %s", changed, childNumber, started, finished)
		}
	})
	t.Run("IssueNumbers", func(t *testing.T) {
		numbers, err := e.gh.IssueNumbers(t.Context(), host, ghRepo, childNumber, childNumber)
		latestToolsCheck(t, err)
		if !slices.Equal(numbers, []int{childNumber}) {
			t.Errorf("IssueNumbers returned %v, want [%d]", numbers, childNumber)
		}
	})

	latestToolsCheck(t, e.git.Run(dir, "branch", base))
	latestToolsCheck(t, e.git.Run(dir, "switch", "-c", head))
	latestToolsCheck(t, os.WriteFile(filepath.Join(dir, fixture+".txt"), []byte(body), 0600))
	latestToolsCheck(t, e.git.Run(dir, "add", "--", fixture+".txt"))
	latestToolsCheck(t, e.git.Run(dir, "-c", "user.name=bot-sessions CI", "-c", "user.email=ci@example.invalid",
		"commit", "--no-gpg-sign", "-m", title))
	latestToolsCheck(t, e.git.Run(dir, "push", "origin", base, head))
	sha, err := e.git.Output(dir, "rev-parse", "HEAD")
	latestToolsCheck(t, err)
	pr, err := defaultCreatePR(e, dir, "origin", base, owner+":"+head, title, body)
	latestToolsCheck(t, err)
	prHead, err := e.gh.PRHead(dir, ghRepo, pr)
	latestToolsCheck(t, err)
	if prHead.Branch != head || prHead.SHA != sha || !strings.EqualFold(prHead.Repo, repo) {
		t.Fatalf("PR #%d head is %+v, want %s %s %s", pr, prHead, head, sha, repo)
	}
	editedTitle := fixture + " edited"
	editedBody := "Updated fixture body."
	latestToolsCheck(t, defaultEditPR(e, dir, "origin", pr, editedTitle, editedBody))
	prs, err := e.gh.BranchPRs(dir, ghRepo, head, repo, owner)
	latestToolsCheck(t, err)
	if len(prs) != 1 || prs[0].Number != pr || prs[0].Title != editedTitle ||
		strings.TrimSpace(prs[0].Body) != editedBody {
		t.Fatalf("unexpected open pull requests for %s: %+v", head, prs)
	}
	t.Run("PullRequestClosings", func(t *testing.T) {
		closings, err := e.gh.PullRequestClosings(t.Context(), host, ghRepo, []int{childNumber, pr})
		latestToolsCheck(t, err)
		if issues, ok := closings[pr]; len(closings) != 1 || !ok || len(issues) != 0 {
			t.Errorf("PullRequestClosings returned %v, want only pull request #%d with an empty closing list", closings, pr)
		}
	})
	t.Run("PullRequestNumbers", func(t *testing.T) {
		numbers, err := e.gh.PullRequestNumbers(t.Context(), host, ghRepo, pr, pr)
		latestToolsCheck(t, err)
		if !slices.Equal(numbers, []int{pr}) {
			t.Errorf("PullRequestNumbers returned %v, want [%d]", numbers, pr)
		}
	})
	latestToolsCheck(t, defaultMergePR(e, dir, "origin", pr, sha, io.Discard, io.Discard))
	merged, err := e.gh.MergedPR(dir, head)
	latestToolsCheck(t, err)
	if !merged {
		t.Errorf("expected gh pr list to find merged pull request #%d", pr)
	}
	targets, err := e.gh.MergeTargets(t.Context(), host, ghRepo, []int{pr})
	latestToolsCheck(t, err)
	if target := targets[pr]; !target.IsPR || target.State != "MERGED" {
		t.Errorf("pull request #%d is %+v, want MERGED", pr, target)
	}
}

func latestToolsProbe(t *testing.T, e *env, repo string, probe access, session bool, want int) {
	t.Helper()
	path := fmt.Sprintf(probe.path, repo)
	status, message, err := defaultProbe(e, session, "github.com", probe.method, path)
	latestToolsCheck(t, err)
	if status != want || (want == http.StatusUnprocessableEntity && message == "") {
		t.Errorf("%s %s returned status %d and message present=%t, want status %d", probe.method, path, status, message != "", want)
	}
}

func latestToolsIssueNumber(t *testing.T, out []byte, repo string) string {
	t.Helper()
	number, url, ok := gh.CreatedIssue(out)
	if !ok || !strings.EqualFold(url, "https://github.com/"+repo+"/issues/"+number) {
		t.Fatal("gh issue create output did not identify an issue in LATEST_TOOLS_TEST_REPO.")
	}
	return number
}

func latestToolsRunIssue(t *testing.T, e *env, repo string, req issueflags.Request) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := e.runIssue(req, &stdout, &stderr); code != 0 {
		t.Fatalf("bot-sessions issue exited %d: %s", code, latestToolsRedact(stderr.String()))
	}
	return latestToolsIssueNumber(t, stdout.Bytes(), repo)
}

// Look up fixtures by name so cleanup can close them even when a create command's output fails to parse.
func latestToolsCleanup(t *testing.T, e *env, list, endpoint, query string) {
	t.Helper()
	out, err := e.gh.Output(e.dir, nil, "api", "--paginate", list, "--jq", query)
	if err != nil {
		t.Error(latestToolsError(err))
		return
	}
	for _, number := range strings.Fields(string(out)) {
		target := endpoint + "/" + number
		out, err := e.gh.Output(e.dir, nil, "api", "--method", "PATCH", target, "-f", "state=closed")
		if err != nil {
			t.Error(latestToolsError(err))
			continue
		}
		var result struct{ State string }
		if err := json.Unmarshal(out, &result); err != nil || result.State != "closed" {
			t.Errorf("cleanup of %s did not return state closed", target)
		}
	}
}

func latestToolsCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(latestToolsError(err))
	}
}

func latestToolsError(err error) string {
	return latestToolsRedact(err.Error())
}

func latestToolsRedact(message string) string {
	return strings.ReplaceAll(message, os.Getenv("LATEST_TOOLS_TEST_TOKEN"), "[redacted]")
}
