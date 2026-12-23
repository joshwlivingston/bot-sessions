package gh

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// BranchPR is an open pull request whose head is a branch, with its title,
// its body and the issues in the upstream repository that it closes.
type BranchPR struct {
	Number int
	Title  string
	Body   string
	Issues []int
}

// IssueThread is one issue's title, body and comments.
type IssueThread struct {
	Number   int       `json:"number"`
	Title    string    `json:"title"`
	Body     string    `json:"body"`
	Comments []Comment `json:"comments"`
}

// Comment is one comment on an issue.
type Comment struct {
	Author struct {
		Login string `json:"login"`
	} `json:"author"`
	Body string `json:"body"`
}

// Head is the branch that a pull request merges.
type Head struct {
	Branch string
	SHA    string
	// Repo is the head repository as OWNER/NAME.
	Repo string
	// Base is the branch that the pull request merges into.
	Base string
	// Mergeable is MERGEABLE, CONFLICTING or UNKNOWN. GitHub reports
	// UNKNOWN while it computes the answer.
	Mergeable string
	// Checks are the CI checks on SHA.
	Checks []Check
}

// Check is one CI check on a pull request's head: a check run, which has a
// status and a conclusion, or a commit status, which has a state.
type Check struct {
	Name string
	// Workflow is a check run's Actions workflow, or "" outside Actions.
	Workflow   string
	StartedAt  string
	Status     string
	Conclusion string
	State      string
	// URL is the check's details page.
	URL string
}

// RunID is the Actions run that a check run belongs to, read from its URL,
// or "" for a check outside GitHub Actions.
func (c Check) RunID() string {
	if m := runURL.FindStringSubmatch(c.URL); m != nil {
		return m[1]
	}
	return ""
}

var runURL = regexp.MustCompile(`/actions/runs/(\d+)`)

// CI sorts the head's checks into those still running and those that
// failed. A check that passed, was skipped or ended neutral is in neither.
// Of several runs of one check, as a rerun leaves, only the newest counts,
// as gh pr checks counts them.
func (h Head) CI() (running, failed []Check) {
	type key struct{ workflow, name string }
	newest := map[key]Check{}
	for _, c := range h.Checks {
		k := key{c.Workflow, c.Name}
		if old, ok := newest[k]; !ok || c.newerThan(old) {
			newest[k] = c
		}
	}
	for _, c := range newest {
		switch {
		case c.Status != "" && c.Status != "COMPLETED", c.State == "PENDING", c.State == "EXPECTED":
			running = append(running, c)
		case c.State == "FAILURE", c.State == "ERROR":
			failed = append(failed, c)
		case c.Status == "COMPLETED" && !slices.Contains([]string{"SUCCESS", "NEUTRAL", "SKIPPED"}, c.Conclusion):
			failed = append(failed, c)
		}
	}
	byName := func(a, b Check) int { return strings.Compare(a.Name, b.Name) }
	slices.SortFunc(running, byName)
	slices.SortFunc(failed, byName)
	return running, failed
}

// newerThan reports whether c ran after old. A queued rerun has yet to
// start, and is newer than every run that started.
func (c Check) newerThan(old Check) bool {
	if cq, oq := c.queued(), old.queued(); cq != oq {
		return cq
	}
	return c.started().After(old.started())
}

func (c Check) queued() bool {
	return c.Status != "" && c.Status != "COMPLETED" && c.started().IsZero()
}

// started is when the check started. gh prints a check that has yet to
// start with an empty or a zero time.
func (c Check) started() time.Time {
	t, _ := time.Parse(time.RFC3339, c.StartedAt)
	return t
}

// CheckNames is each check's name, joined with commas.
func CheckNames(checks []Check) string {
	names := make([]string, len(checks))
	for i, c := range checks {
		names[i] = c.Name
	}
	return strings.Join(names, ", ")
}

// readJSON runs gh in dir against repo, in the HOST/OWNER/NAME form, and
// reads its JSON output into v.
func (g GH) readJSON(dir, repo string, v any, args ...string) error {
	out, err := g.Output(dir, []string{"GH_REPO=" + repo}, args...)
	if err != nil {
		return wrap(args, err)
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("reading the gh %s %s output: %v", args[0], args[1], err)
	}
	return nil
}

// MergedPR reports whether a merged pull request has branch as its head, in
// the repository that gh picks for dir.
func (g GH) MergedPR(dir, branch string) (bool, error) {
	out, err := g.Output(dir, nil, "pr", "list", "--head", branch, "--state", "merged", "--json", "number", "--jq", "length")
	if err != nil {
		return false, err
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n > 0, nil
}

// BranchPRs lists the open pull requests in repo whose head is branch. It
// keeps the pull requests whose head belongs to headOwner, because gh
// matches a head branch by name in every fork. It keeps the closing issues
// in the repository nwo, as OWNER/NAME.
func (g GH) BranchPRs(dir, repo, branch, nwo, headOwner string) ([]BranchPR, error) {
	var out json.RawMessage
	if err := g.readJSON(dir, repo, &out, "pr", "list", "--head", branch, "--state", "open", "--json", "number,title,body,headRepositoryOwner,closingIssuesReferences"); err != nil {
		return nil, err
	}
	return parseBranchPRs(out, nwo, headOwner)
}

func parseBranchPRs(out []byte, nwo, headOwner string) ([]BranchPR, error) {
	var list []struct {
		Number    int    `json:"number"`
		Title     string `json:"title"`
		Body      string `json:"body"`
		HeadOwner struct {
			Login string `json:"login"`
		} `json:"headRepositoryOwner"`
		Closing []struct {
			Number     int `json:"number"`
			Repository struct {
				Name  string `json:"name"`
				Owner struct {
					Login string `json:"login"`
				} `json:"owner"`
			} `json:"repository"`
		} `json:"closingIssuesReferences"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("reading the gh pr list output: %v", err)
	}
	var prs []BranchPR
	for _, p := range list {
		if !strings.EqualFold(p.HeadOwner.Login, headOwner) {
			continue
		}
		pr := BranchPR{Number: p.Number, Title: p.Title, Body: p.Body}
		for _, c := range p.Closing {
			if strings.EqualFold(c.Repository.Owner.Login+"/"+c.Repository.Name, nwo) {
				pr.Issues = append(pr.Issues, c.Number)
			}
		}
		prs = append(prs, pr)
	}
	return prs, nil
}

// IssueThreads reads each issue's title, body and comments from repo.
func (g GH) IssueThreads(dir, repo string, issues []int) ([]IssueThread, error) {
	var threads []IssueThread
	for _, n := range issues {
		var t IssueThread
		if err := g.readJSON(dir, repo, &t, "issue", "view", fmt.Sprint(n), "--json", "number,title,body,comments"); err != nil {
			return nil, err
		}
		threads = append(threads, t)
	}
	return threads, nil
}

// PRHead reads pull request pr's head branch, commit and repository from
// repo, with its CI checks and whether it merges without conflicts.
func (g GH) PRHead(dir, repo string, pr int) (Head, error) {
	var out json.RawMessage
	if err := g.readJSON(dir, repo, &out, "pr", "view", fmt.Sprint(pr), "--json", "headRefName,headRefOid,headRepositoryOwner,headRepository,baseRefName,mergeable,statusCheckRollup"); err != nil {
		return Head{}, err
	}
	return parsePRHead(out)
}

func parsePRHead(out []byte) (Head, error) {
	var v struct {
		HeadRefName string `json:"headRefName"`
		HeadRefOid  string `json:"headRefOid"`
		Owner       struct {
			Login string `json:"login"`
		} `json:"headRepositoryOwner"`
		Repo struct {
			Name string `json:"name"`
		} `json:"headRepository"`
		BaseRefName string `json:"baseRefName"`
		Mergeable   string `json:"mergeable"`
		Checks      []struct {
			Typename   string `json:"__typename"`
			Name       string `json:"name"`
			Workflow   string `json:"workflowName"`
			StartedAt  string `json:"startedAt"`
			Context    string `json:"context"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			State      string `json:"state"`
			DetailsURL string `json:"detailsUrl"`
			TargetURL  string `json:"targetUrl"`
		} `json:"statusCheckRollup"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return Head{}, fmt.Errorf("reading the gh pr view output: %v", err)
	}
	h := Head{Branch: v.HeadRefName, SHA: v.HeadRefOid, Repo: v.Owner.Login + "/" + v.Repo.Name, Base: v.BaseRefName, Mergeable: v.Mergeable}
	for _, c := range v.Checks {
		if c.Typename == "StatusContext" {
			h.Checks = append(h.Checks, Check{Name: c.Context, State: c.State, URL: c.TargetURL})
			continue
		}
		h.Checks = append(h.Checks, Check{Name: c.Name, Workflow: c.Workflow, StartedAt: c.StartedAt, Status: c.Status, Conclusion: c.Conclusion, URL: c.DetailsURL})
	}
	return h, nil
}

// IssueID reads the id that gh api repos/OWNER/NAME/issues/N --jq .id
// prints. Blocker and sub-issue links take this id instead of the number.
func IssueID(out []byte) string {
	return strings.TrimSpace(string(out))
}

var createdURL = regexp.MustCompile(`https?://\S+/issues/(\d+)\s*$`)

// CreatedIssue reads the number and URL of the issue that gh issue create
// printed. ok is false when the output ends without an issue URL.
func CreatedIssue(out []byte) (number, url string, ok bool) {
	m := createdURL.FindStringSubmatch(strings.TrimSpace(string(out)))
	if m == nil {
		return "", "", false
	}
	return m[1], m[0], true
}

// Run is one GitHub Actions workflow run.
type Run struct {
	ID         int64  `json:"databaseId"`
	Workflow   string `json:"workflowName"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	URL        string `json:"url"`
	// HeadBranch is the pushed branch, or the tag for a tag push.
	HeadBranch string `json:"headBranch"`
	// Attempt counts the run's attempts, starting at 1. A rerun adds one.
	Attempt int `json:"attempt"`
}

const runFields = "databaseId,workflowName,status,conclusion,url,headBranch,attempt"

// CommitRuns lists the workflow runs in repo that a push of commit sha
// started.
func (g GH) CommitRuns(dir, repo, sha string) ([]Run, error) {
	var runs []Run
	err := g.readJSON(dir, repo, &runs, "run", "list", "--commit", sha, "--event", "push", "--limit", "100", "--json", runFields)
	return runs, err
}

// Run reads the workflow run id in repo.
func (g GH) Run(dir, repo string, id int64) (Run, error) {
	var run Run
	err := g.readJSON(dir, repo, &run, "run", "view", strconv.FormatInt(id, 10), "--json", runFields)
	return run, err
}

// RerunRun reruns the workflow run id in repo.
func (g GH) RerunRun(dir, repo string, id int64) error {
	args := []string{"run", "rerun", strconv.FormatInt(id, 10)}
	if _, err := g.Output(dir, []string{"GH_REPO=" + repo}, args...); err != nil {
		return wrap(args, err)
	}
	return nil
}

// HeadPR is a pull request whose head is a branch, in any state.
type HeadPR struct {
	Number int
	// State is OPEN, CLOSED or MERGED.
	State string
	URL   string
	// HeadSHA is the head branch's last commit.
	HeadSHA string
	// MergeCommit is the commit that merging made, or "" before a merge.
	MergeCommit string
}

// HeadPRs lists the pull requests in repo, in the HOST/OWNER/NAME form,
// whose head is branch in a repository that headOwner owns.
func (g GH) HeadPRs(dir, repo, branch, headOwner string) ([]HeadPR, error) {
	var out json.RawMessage
	if err := g.readJSON(dir, repo, &out, "pr", "list", "--head", branch, "--state", "all", "--limit", "100", "--json", "number,state,url,headRefOid,mergeCommit,headRepositoryOwner"); err != nil {
		return nil, err
	}
	return parseHeadPRs(out, headOwner)
}

func parseHeadPRs(out []byte, headOwner string) ([]HeadPR, error) {
	var list []struct {
		Number      int    `json:"number"`
		State       string `json:"state"`
		URL         string `json:"url"`
		HeadRefOid  string `json:"headRefOid"`
		MergeCommit *struct {
			Oid string `json:"oid"`
		} `json:"mergeCommit"`
		HeadOwner struct {
			Login string `json:"login"`
		} `json:"headRepositoryOwner"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("reading the gh pr list output: %v", err)
	}
	var prs []HeadPR
	for _, p := range list {
		if !strings.EqualFold(p.HeadOwner.Login, headOwner) {
			continue
		}
		pr := HeadPR{Number: p.Number, State: p.State, URL: p.URL, HeadSHA: p.HeadRefOid}
		if p.MergeCommit != nil {
			pr.MergeCommit = p.MergeCommit.Oid
		}
		prs = append(prs, pr)
	}
	return prs, nil
}
