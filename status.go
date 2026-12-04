package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

func init() {
	commands = append(commands, command{
		name:    "status",
		summary: "show which open issues are executing, ready or blocked",
		run:     runStatus,
	})
}

func runStatus(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions status: unexpected argument %q\n", args[0])
		return 2
	}
	items, err := status()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions status: %v\n", err)
		return 1
	}
	writeStatus(stdout, items)
	return 0
}

// status reads the repository's open issues and pull requests from GitHub
// and its plan files from disk.
func status() ([]*item, error) {
	worktrees, err := worktreePaths()
	if err != nil {
		return nil, err
	}
	// Plan files are gitignored, so they live in the main worktree only.
	root := worktrees[0]
	cfg, err := loadConfig(root)
	if errors.Is(err, fs.ErrNotExist) {
		cfg = defaultConfig
	} else if err != nil {
		return nil, err
	}
	repo, err := loadRepo()
	if err != nil {
		return nil, err
	}
	planned := func(n int) bool {
		name := strings.ReplaceAll(cfg.PlanFile, "{n}", strconv.Itoa(n))
		_, err := os.Stat(filepath.Join(root, filepath.FromSlash(name)))
		return err == nil
	}
	return classify(repo, planned), nil
}

// worktreePaths lists the repository's worktrees, the main one first.
func worktreePaths() ([]string, error) {
	out, err := exec.Command("git", "worktree", "list", "--porcelain").Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, errors.New("git is not installed or not on PATH")
	}
	if err != nil {
		return nil, errors.New("not inside a Git repository")
	}
	var paths []string
	for _, line := range strings.Split(string(out), "\n") {
		if p, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "worktree "); ok {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return nil, errors.New("git worktree list printed no worktree")
	}
	return paths, nil
}

type issueRef struct {
	Number     int    `json:"number"`
	State      string `json:"state"`
	Repository struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
}

type refList struct {
	Nodes []issueRef `json:"nodes"`
}

type ghIssue struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Parent    *issueRef `json:"parent"`
	BlockedBy refList   `json:"blockedBy"`
	SubIssues refList   `json:"subIssues"`
}

type ghPR struct {
	Number                  int     `json:"number"`
	ClosingIssuesReferences refList `json:"closingIssuesReferences"`
}

type repoData struct {
	name   string
	issues []ghIssue
	prs    []ghPR
}

type repoResponse struct {
	Data struct {
		Repository struct {
			NameWithOwner string `json:"nameWithOwner"`
			Issues        struct {
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
				Nodes []ghIssue `json:"nodes"`
			} `json:"issues"`
			PullRequests struct {
				Nodes []ghPR `json:"nodes"`
			} `json:"pullRequests"`
		} `json:"repository"`
	} `json:"data"`
}

const refFields = `number state repository { nameWithOwner }`

const repoQuery = `query($owner: String!, $name: String!, $cursor: String) {
  repository(owner: $owner, name: $name) {
    nameWithOwner
    issues(states: OPEN, first: 100, after: $cursor, orderBy: {field: CREATED_AT, direction: ASC}) {
      pageInfo { hasNextPage endCursor }
      nodes {
        number title body
        parent { ` + refFields + ` }
        blockedBy(first: 50) { nodes { ` + refFields + ` } }
        subIssues(first: 100) { nodes { ` + refFields + ` } }
      }
    }
    pullRequests(states: OPEN, first: 100) {
      nodes { number closingIssuesReferences(first: 50) { nodes { ` + refFields + ` } } }
    }
  }
}`

// fetchRepo runs one page of repoQuery. Tests replace it.
var fetchRepo = func(cursor string) ([]byte, error) {
	// gh fills in {owner} and {repo} from the current repository.
	args := []string{"api", "graphql", "-F", "owner={owner}", "-F", "name={repo}", "-f", "query=" + repoQuery}
	if cursor != "" {
		args = append(args, "-f", "cursor="+cursor)
	}
	cmd := exec.Command("gh", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, errors.New("gh is not installed or not on PATH")
	}
	if err != nil {
		return nil, fmt.Errorf("gh api graphql: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func loadRepo() (repoData, error) {
	var repo repoData
	cursor := ""
	for {
		out, err := fetchRepo(cursor)
		if err != nil {
			return repoData{}, err
		}
		var resp repoResponse
		if err := json.Unmarshal(out, &resp); err != nil {
			return repoData{}, fmt.Errorf("reading the gh api graphql output: %v", err)
		}
		r := resp.Data.Repository
		if cursor == "" {
			repo.name = r.NameWithOwner
			repo.prs = r.PullRequests.Nodes
		}
		repo.issues = append(repo.issues, r.Issues.Nodes...)
		if !r.Issues.PageInfo.HasNextPage {
			return repo, nil
		}
		cursor = r.Issues.PageInfo.EndCursor
	}
}

const (
	stateExecuting = "executing"
	stateBlocked   = "blocked"
	statePlanned   = "planned"
	stateUnplanned = "unplanned"
)

// item is one open issue and what the view shows about it.
type item struct {
	ghIssue
	state string
	pr    int
	// blockers are the open issues that must close first, written as #N in
	// this repository and owner/repo#N elsewhere.
	blockers []string
	// parent is set when the issue has open sub-issues in this repository.
	// The view shows a parent only as a heading over its sub-issues.
	parent bool
}

// bodyRefRE finds "Depends on #N" and "Builds on #N", plain or as a link.
var bodyRefRE = regexp.MustCompile(`(?i)\b(?:depends|builds) on \[?#(\d+)\b`)

func classify(repo repoData, planned func(int) bool) []*item {
	open := map[int]*ghIssue{}
	for i := range repo.issues {
		open[repo.issues[i].Number] = &repo.issues[i]
	}
	prs := map[int]int{}
	for _, pr := range repo.prs {
		for _, ref := range pr.ClosingIssuesReferences.Nodes {
			if ref.Repository.NameWithOwner == repo.name {
				if _, ok := prs[ref.Number]; !ok {
					prs[ref.Number] = pr.Number
				}
			}
		}
	}

	var items []*item
	for _, is := range repo.issues {
		it := &item{ghIssue: is, pr: prs[is.Number]}
		it.blockers = blockers(repo.name, open, &is)
		for _, sub := range is.SubIssues.Nodes {
			if sub.State == "OPEN" && sub.Repository.NameWithOwner == repo.name {
				it.parent = true
			}
		}
		switch {
		case it.pr != 0:
			it.state = stateExecuting
		case len(it.blockers) > 0 || it.parent:
			it.state = stateBlocked
		case planned(is.Number):
			it.state = statePlanned
		default:
			it.state = stateUnplanned
		}
		items = append(items, it)
	}
	return items
}

// blockers lists the issue's open blockers, its body references to open
// issues and the same for each open parent above it.
func blockers(repoName string, open map[int]*ghIssue, is *ghIssue) []string {
	seen := map[string]bool{}
	var names []string
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	visited := map[int]bool{}
	for cur := is; cur != nil && !visited[cur.Number]; {
		visited[cur.Number] = true
		for _, ref := range cur.BlockedBy.Nodes {
			if ref.State != "OPEN" {
				continue
			}
			if ref.Repository.NameWithOwner == repoName {
				add("#" + strconv.Itoa(ref.Number))
			} else {
				add(fmt.Sprintf("%s#%d", ref.Repository.NameWithOwner, ref.Number))
			}
		}
		for _, m := range bodyRefRE.FindAllStringSubmatch(cur.Body, -1) {
			n, _ := strconv.Atoi(m[1])
			if _, ok := open[n]; ok && n != is.Number {
				add("#" + m[1])
			}
		}
		if cur.Parent == nil || cur.Parent.Repository.NameWithOwner != repoName {
			break
		}
		cur = open[cur.Parent.Number]
	}
	sort.Slice(names, func(i, j int) bool { return blockerLess(names[i], names[j]) })
	return names
}

// blockerLess sorts this repository's issues first, by number.
func blockerLess(a, b string) bool {
	an, aerr := strconv.Atoi(strings.TrimPrefix(a, "#"))
	bn, berr := strconv.Atoi(strings.TrimPrefix(b, "#"))
	switch {
	case aerr == nil && berr == nil:
		return an < bn
	case aerr == nil:
		return true
	case berr == nil:
		return false
	}
	return a < b
}

type group struct {
	title string
	items []*item
}

func groups(items []*item) []group {
	gs := []group{{title: "Executing"}, {title: "Ready now"}, {title: "Blocked"}}
	for _, it := range items {
		if it.parent {
			continue
		}
		switch it.state {
		case stateExecuting:
			gs[0].items = append(gs[0].items, it)
		case stateBlocked:
			gs[2].items = append(gs[2].items, it)
		default:
			gs[1].items = append(gs[1].items, it)
		}
	}
	for _, g := range gs {
		sort.Slice(g.items, func(i, j int) bool { return g.items[i].Number < g.items[j].Number })
	}
	return gs
}

func (it *item) note() string {
	switch {
	case it.pr != 0:
		return fmt.Sprintf("PR #%d", it.pr)
	case it.state == stateBlocked:
		return "blocked by " + strings.Join(it.blockers, ", ")
	}
	return it.state
}

const titleMax = 50

func shorten(s string) string {
	r := []rune(s)
	if len(r) <= titleMax {
		return s
	}
	return string(r[:titleMax-1]) + "…"
}

func writeStatus(w io.Writer, items []*item) {
	gs := groups(items)
	// text/tabwriter would align each group on its own, because the group
	// headings end its column blocks.
	numWidth, titleWidth := 0, 0
	for _, g := range gs {
		for _, it := range g.items {
			numWidth = max(numWidth, len(strconv.Itoa(it.Number))+1)
			titleWidth = max(titleWidth, utf8.RuneCountInString(shorten(it.Title)))
		}
	}
	for _, g := range gs {
		if len(g.items) == 0 {
			continue
		}
		fmt.Fprintln(w, g.title)
		for _, it := range g.items {
			fmt.Fprintf(w, "  %s  %s  %s\n", pad("#"+strconv.Itoa(it.Number), numWidth), pad(shorten(it.Title), titleWidth), it.note())
		}
	}
}

func pad(s string, width int) string {
	return s + strings.Repeat(" ", width-utf8.RuneCountInString(s))
}
