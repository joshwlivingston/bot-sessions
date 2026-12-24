package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"sort"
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
// behind GitHub without a notice. The copy answers only for a tracked
// repository, because it holds only the referenced items of any other.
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
	if s, ok, err := db.State(r); err != nil || !ok || !s.Tracked || s.Refreshed.IsZero() {
		return 0, false
	}
	var out bytes.Buffer
	switch rd.Command {
	case "issue view":
		ok = viewIssue(&out, db, r, rd)
	case "pr view":
		ok = viewPR(&out, db, r, rd)
	case "issue list", "pr list":
		ok = listItems(&out, db, r, rd)
	case "pr checks":
		code, ok = prChecks(&out, db, r, rd)
	case "run view":
		ok = runLog(&out, db, r, rd)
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
func viewPR(w io.Writer, db *ghcopy.DB, r ghcopy.Repo, rd gh.Read) bool {
	it, ok := findPR(db, r, rd.Arg)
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
// it: a number, a branch in r, or OWNER:BRANCH for a branch in OWNER's
// fork. A branch names its newest pull request in any state. ok is false
// when that one is closed, because gh then also checks whether the branch
// is the default branch, which the copy lacks.
func findPR(db *ghcopy.DB, r ghcopy.Repo, arg string) (ghcopy.Item, bool) {
	if gh.IsNumber(arg) {
		n, _ := strconv.Atoi(arg)
		it, ok, err := db.Item(r, n)
		return it, err == nil && ok && it.IsPR
	}
	owner, branch, qualified := strings.Cut(arg, ":")
	if !qualified {
		branch = arg
	}
	prs, err := db.BranchPullRequests(r, branch)
	if err != nil {
		return ghcopy.Item{}, false
	}
	for _, it := range prs {
		headOwner, _, _ := strings.Cut(it.Head.Repo, "/")
		if qualified && strings.EqualFold(headOwner, owner) || !qualified && strings.EqualFold(it.Head.Repo, r.Name) {
			return it, it.State == "OPEN"
		}
	}
	return ghcopy.Item{}, false
}

var spaces = regexp.MustCompile(`\s+`)

// prState is the pull request's state, or DRAFT for an open draft, as gh's
// PrStateWithDraft names it.
func prState(it ghcopy.Item) string {
	if it.IsDraft && it.State == "OPEN" {
		return "DRAFT"
	}
	return it.State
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

// checkPage is how many checks the copy reads on a head, as the contexts
// field in gh.Item's query asks for.
const checkPage = 100

// prCheck is one check as gh pr checks reads it.
type prCheck struct {
	gh.Check
	started, completed time.Time
	bucket             string
}

// prChecks prints the checks on the head of the pull request that rd names
// as gh pr checks prints them to a pipe, and returns gh's exit code: 1 when
// a check failed, 8 when a check is pending, and 0 otherwise. A pull
// request without checks goes to gh, which reports it.
//
// The refresh reads a pull request again when an Actions run on its head
// changes, so the copy answers only when every check is an Actions check
// run. A commit status or another app's check run changes without a
// notice. The copy reads at most checkPage checks, so a full page goes to
// gh too.
func prChecks(w io.Writer, db *ghcopy.DB, r ghcopy.Repo, rd gh.Read) (int, bool) {
	it, ok := findPR(db, r, rd.Arg)
	if !ok || len(it.Head.Checks) == 0 || len(it.Head.Checks) >= checkPage {
		return 0, false
	}
	for _, c := range it.Head.Checks {
		if c.State != "" || c.Workflow == "" {
			return 0, false
		}
	}
	var all []prCheck
	for _, c := range it.Head.Checks {
		pc := prCheck{Check: c}
		pc.started, _ = time.Parse(time.RFC3339, c.StartedAt)
		pc.completed, _ = time.Parse(time.RFC3339, c.CompletedAt)
		all = append(all, pc)
	}
	// gh's eliminateDuplicates and printTable sort with sort.Slice. The same
	// input order and the same less functions give the same order.
	sort.Slice(all, func(i, j int) bool { return all[i].started.After(all[j].started) })
	seen := map[string]bool{}
	var checks []prCheck
	failed, pending := 0, 0
	for _, c := range all {
		key := "context:" + c.Name
		if c.State == "" {
			key = c.Name + "/" + c.Workflow + "/" + c.Event
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		state := c.State
		if state == "" {
			state = c.Status
			if c.Status == "COMPLETED" {
				state = c.Conclusion
			}
		}
		switch state {
		case "SUCCESS":
			c.bucket = "pass"
		case "SKIPPED", "NEUTRAL":
			c.bucket = "skipping"
		case "ERROR", "FAILURE", "TIMED_OUT", "ACTION_REQUIRED":
			c.bucket = "fail"
			failed++
		case "CANCELLED":
			c.bucket = "cancel"
		default:
			c.bucket = "pending"
			pending++
		}
		checks = append(checks, c)
	}
	sort.Slice(checks, func(i, j int) bool {
		b0, b1 := checks[i].bucket, checks[j].bucket
		if b0 == b1 {
			if checks[i].Name == checks[j].Name {
				return checks[i].URL < checks[j].URL
			}
			return checks[i].Name < checks[j].Name
		}
		// gh compares with success, a bucket that never occurs, so a
		// pending check stays among the passing ones.
		return b0 == "fail" || b0 == "pending" && b1 == "success"
	})
	for _, c := range checks {
		bucket, elapsed := c.bucket, "0"
		if bucket == "cancel" {
			bucket = "fail"
		}
		if !c.started.IsZero() && !c.completed.IsZero() {
			if d := c.completed.Sub(c.started); d > 0 {
				elapsed = d.String()
			}
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", c.Name, bucket, elapsed, c.URL, c.Description)
	}
	switch {
	case failed > 0:
		return 1, true
	case pending > 0:
		return 8, true
	}
	return 0, true
}

// runLog prints the failed steps' log of the run that rd names, as the copy
// saved it from gh run view --log-failed. Only --log-failed reads a log.
func runLog(w io.Writer, db *ghcopy.DB, r ghcopy.Repo, rd gh.Read) bool {
	if _, ok := rd.Flags["--log-failed"]; !ok {
		return false
	}
	log, ok, err := db.Log(r, rd.Arg)
	if err != nil || !ok {
		return false
	}
	_, err = io.WriteString(w, log.Text)
	return err == nil
}
