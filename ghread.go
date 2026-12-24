package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
)

// answerRead prints the local copy's answer to the gh read in args, as gh
// prints it to a pipe, and returns gh's exit code for it. ok is false when
// gh must answer instead: for a read that ParseRead refuses, for output to
// a terminal, where gh prints another form, for a repository that gh would
// pick another way, for a repository or item that the copy lacks, and
// while the background refresh is stopped, because the copy then falls
// behind GitHub without a notice.
func (e *env) answerRead(args []string, stdout io.Writer) (code int, ok bool) {
	rd, ok := gh.ParseRead(args, os.Getenv("GH_REPO"))
	if !ok || e.isTerminal(stdout) || os.Getenv("GH_FORCE_TTY") != "" {
		return 0, false
	}
	// A read reads git's files instead of running git, as info does.
	e.localOnly = true
	if rd.Repo == "" {
		f, err := e.files()
		if err != nil || !f.GhDefault() {
			return 0, false
		}
	}
	if running, err := e.refresherRunning(); err != nil || !running {
		return 0, false
	}
	root, _ := e.startRoot()
	r, err := e.copyRepos(root)(rd.Repo)
	if err != nil {
		return 0, false
	}
	db, err := e.openCopy()
	if err != nil {
		return 0, false
	}
	defer db.Close()
	if filled, err := db.Filled(r); err != nil || !filled {
		return 0, false
	}
	var out bytes.Buffer
	switch rd.Command {
	case "issue view":
		ok = viewIssue(&out, db, r, rd)
	case "pr view":
		ok = e.viewPR(&out, db, r, rd)
	case "issue list", "pr list":
		ok = listItems(&out, db, r, rd)
	}
	if !ok {
		return 0, false
	}
	if _, err := stdout.Write(out.Bytes()); err != nil {
		return 1, true
	}
	return code, true
}

// viewIssue prints the issue that rd names as printRawIssuePreview in gh's
// issue view prints it.
func viewIssue(w io.Writer, db *ghcopy.DB, r ghcopy.Repo, rd gh.Read) bool {
	n, _ := strconv.Atoi(rd.Arg)
	it, ok, err := db.Item(r, n)
	if err != nil || !ok || it.IsPR {
		return false
	}
	fmt.Fprintf(w, "title:\t%s\n", it.Title)
	fmt.Fprintf(w, "state:\t%s\n", it.State)
	fmt.Fprintf(w, "author:\t%s\n", it.Author)
	fmt.Fprintf(w, "labels:\t%s\n", strings.Join(ghcopy.SortedLabels(it.Labels), ", "))
	fmt.Fprintf(w, "comments:\t%d\n", it.CommentCount)
	fmt.Fprintf(w, "assignees:\t%s\n", strings.Join(it.Assignees, ", "))
	// itemCommon says why the copy leaves projects out.
	fmt.Fprintln(w, "projects:\t")
	fmt.Fprintf(w, "milestone:\t%s\n", it.Milestone)
	fmt.Fprintf(w, "number:\t%d\n", it.Number)
	fmt.Fprintln(w, "--")
	fmt.Fprintln(w, it.Body)
	return true
}

// viewPR prints the pull request that rd names as printRawPrPreview in gh's
// pr view prints it.
func (e *env) viewPR(w io.Writer, db *ghcopy.DB, r ghcopy.Repo, rd gh.Read) bool {
	it, ok := e.findPR(db, r, rd.Arg)
	if !ok {
		return false
	}
	autoMerge := "disabled"
	if it.AutoMerge != nil {
		autoMerge = fmt.Sprintf("enabled\t%s\t%s", it.AutoMerge.EnabledBy, strings.ToLower(it.AutoMerge.Method))
	}
	fmt.Fprintf(w, "title:\t%s\n", it.Title)
	fmt.Fprintf(w, "state:\t%s\n", prState(it))
	fmt.Fprintf(w, "author:\t%s\n", it.Author)
	fmt.Fprintf(w, "labels:\t%s\n", strings.Join(ghcopy.SortedLabels(it.Labels), ", "))
	fmt.Fprintf(w, "assignees:\t%s\n", strings.Join(it.Assignees, ", "))
	fmt.Fprintf(w, "reviewers:\t%s\n", reviewerList(it))
	// itemCommon says why the copy leaves projects out.
	fmt.Fprintln(w, "projects:\t")
	fmt.Fprintf(w, "milestone:\t%s\n", it.Milestone)
	fmt.Fprintf(w, "number:\t%d\n", it.Number)
	fmt.Fprintf(w, "url:\t%s\n", it.URL)
	fmt.Fprintf(w, "additions:\t%d\n", it.Additions)
	fmt.Fprintf(w, "deletions:\t%d\n", it.Deletions)
	fmt.Fprintf(w, "auto-merge:\t%s\n", autoMerge)
	fmt.Fprintln(w, "--")
	fmt.Fprintln(w, it.Body)
	return true
}

// findPR finds the pull request that arg names in r, as gh's pr view finds
// it: a number, a branch in r, OWNER:BRANCH for a branch in OWNER's fork, or
// "" for the current branch's pull request. A branch names its newest open
// pull request. ok is false when the copy can't tell which one gh finds.
func (e *env) findPR(db *ghcopy.DB, r ghcopy.Repo, arg string) (ghcopy.Item, bool) {
	if isDigits(arg) {
		n, _ := strconv.Atoi(arg)
		it, ok, err := db.Item(r, n)
		return it, err == nil && ok && it.IsPR
	}
	owner, branch, qualified := strings.Cut(arg, ":")
	if !qualified {
		owner, branch = "", arg
	}
	if arg == "" {
		var ok bool
		if branch, ok = e.currentPRBranch(); !ok {
			return ghcopy.Item{}, false
		}
		if n, isPR := strings.CutPrefix(branch, "#"); isPR {
			return e.findPR(db, r, n)
		}
	}
	prs, err := db.BranchPullRequests(r, branch)
	if err != nil {
		return ghcopy.Item{}, false
	}
	var open []ghcopy.Item
	for _, it := range prs {
		headOwner, _, _ := strings.Cut(it.Head.Repo, "/")
		switch {
		case it.State != "OPEN":
		case qualified && !strings.EqualFold(headOwner, owner):
		case !qualified && arg != "" && !strings.EqualFold(it.Head.Repo, r.Name):
		default:
			open = append(open, it)
		}
	}
	// gh resolves the current branch's head repository from git's config,
	// so the copy answers only when one open pull request has the branch.
	if len(open) == 0 || arg == "" && len(open) > 1 {
		return ghcopy.Item{}, false
	}
	return open[0], true
}

// currentPRBranch names the current branch's head branch on GitHub, from
// branch.NAME.merge when it is set, or #N when the branch tracks a pull
// request's head ref.
func (e *env) currentPRBranch() (string, bool) {
	branch, err := e.git.Output(e.dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil || branch == "" {
		return "", false
	}
	merge, _ := e.git.Output(e.dir, "config", "branch."+branch+".merge")
	if m := pullHead.FindStringSubmatch(merge); m != nil {
		return "#" + m[1], true
	}
	if head, ok := strings.CutPrefix(merge, "refs/heads/"); ok {
		return head, true
	}
	return branch, true
}

var (
	pullHead = regexp.MustCompile(`^refs/pull/(\d+)/head$`)
	spaces   = regexp.MustCompile(`\s+`)
)

// prState is the pull request's state, or DRAFT for an open draft, as gh's
// PrStateWithDraft names it.
func prState(it ghcopy.Item) string {
	if it.IsDraft && it.State == "OPEN" {
		return "DRAFT"
	}
	return it.State
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// reviewerList names each reviewer with the state of their latest review,
// or Requested, as gh's prReviewerList does.
func reviewerList(it ghcopy.Item) string {
	states := map[string]string{}
	for _, rv := range it.Reviews {
		if rv.Author == it.Author {
			continue
		}
		name := rv.Author
		if name == "" {
			name = "ghost"
		}
		states[name] = rv.State
	}
	for _, name := range it.ReviewRequests {
		states[name] = "REQUESTED"
	}
	type reviewer struct{ name, state string }
	var reviewers []reviewer
	for name, state := range states {
		if state != "PENDING" {
			reviewers = append(reviewers, reviewer{name, state})
		}
	}
	slices.SortFunc(reviewers, func(a, b reviewer) int {
		if ar, br := a.state == "REQUESTED", b.state == "REQUESTED"; ar != br {
			if ar {
				return 1
			}
			return -1
		}
		return strings.Compare(a.name, b.name)
	})
	var names []string
	for _, rv := range reviewers {
		names = append(names, fmt.Sprintf("%s (%s)", rv.name, prReviewState(rv.state)))
	}
	return strings.Join(names, ", ")
}

// prReviewState names a review state as gh's formattedReviewerState does.
func prReviewState(state string) string {
	switch state {
	case "REQUESTED":
		return "Requested"
	case "APPROVED":
		return "Approved"
	case "CHANGES_REQUESTED":
		return "Changes requested"
	case "COMMENTED", "DISMISSED":
		return "Commented"
	}
	if state == "" {
		return ""
	}
	return state[:1] + strings.ToLower(state[1:])
}

// listStates maps each --state of gh issue list and gh pr list to the
// states that gh asks GitHub for.
var listStates = map[string]map[string][]string{
	"issue list": {"open": {"OPEN"}, "closed": {"CLOSED"}, "all": {"OPEN", "CLOSED"}},
	"pr list":    {"open": {"OPEN"}, "closed": {"CLOSED", "MERGED"}, "merged": {"MERGED"}, "all": {"OPEN", "CLOSED", "MERGED"}},
}

// listItems prints the issues or pull requests that rd lists, one
// tab-separated line each, as gh issue list and gh pr list print them to a
// pipe. An empty list goes to gh, which reports it.
func listItems(w io.Writer, db *ghcopy.DB, r ghcopy.Repo, rd gh.Read) bool {
	state, limit := "open", 30
	if v := rd.Flags["--state"]; len(v) > 0 {
		state = strings.ToLower(v[len(v)-1])
	}
	if v := rd.Flags["--limit"]; len(v) > 0 {
		var err error
		if limit, err = strconv.Atoi(v[len(v)-1]); err != nil || limit < 1 {
			return false
		}
	}
	states, ok := listStates[rd.Command][state]
	if !ok {
		return false
	}
	prs := rd.Command == "pr list"
	items, err := db.List(r, prs, states, limit)
	if err != nil || len(items) == 0 {
		return false
	}
	for _, it := range items {
		// gh's RemoveExcessiveWhitespace.
		title := spaces.ReplaceAllString(strings.TrimSpace(it.Title), " ")
		if !prs {
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", it.Number, it.State, title, strings.Join(it.Labels, ", "), it.UpdatedAt.Format(time.RFC3339))
			continue
		}
		head := it.Head.Branch
		if owner, _, _ := strings.Cut(it.Head.Repo, "/"); !strings.EqualFold(it.Head.Repo, r.Name) && owner != "" {
			head = owner + ":" + head
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", it.Number, title, head, prState(it), it.CreatedAt.Format(time.RFC3339))
	}
	return true
}
