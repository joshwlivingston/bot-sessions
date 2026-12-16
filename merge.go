package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/roborev"
	"github.com/spf13/cobra"
)

func newMergeCmd(e *env) *cobra.Command {
	var all bool
	var kinds kindFlags
	const summary = "squash-merge each pull request, or the open pull request that closes each issue"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(mergeSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + mergeHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runMerge(all, kinds, args, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "merge the pull request of every open issue whose only open pull request passed its branch review")
	addKindFlags(cmd.Flags(), &kinds)
	return cmd
}

const mergeSynopsis = "bot-sessions merge (--all | N...)"

const mergeUsage = "usage: " + mergeSynopsis

const mergeHelp = selectionHelp + " An issue number names the open pull request in this repository that closes the issue. A pull request number names that pull request. --all names each open issue with exactly one open pull request, whose branch review is done and closed."

func (e *env) runMerge(all bool, kinds kindFlags, args []string, stdout, stderr io.Writer) int {
	s := selector{name: "merge", usage: mergeUsage, kinds: kinds, candidates: func(e *env) ([]candidate, error) {
		return e.stepCandidates(func(s step) bool { return s.args[0] == "merge" })
	}}
	sel, code, ok := e.selectIssues(s, all, args, stdout, stderr)
	if !ok {
		return code
	}
	// merge needs the pull request that a pull request number named, and
	// finds the open pull request of each issue named by its own number.
	var numbers []int
	for _, n := range sel.issues {
		if pr, found := sel.fromPR[n]; found {
			n = pr
		}
		if !slices.Contains(numbers, n) {
			numbers = append(numbers, n)
		}
	}
	return e.merge(append(numbers, sel.lonePRs...), stdout, stderr)
}

// merge squash-merges each pull request that the numbers name, and returns
// the exit code. It resolves every number before it merges anything, so that
// a mistyped number leaves every pull request open.
func (e *env) merge(numbers []int, stdout, stderr io.Writer) int {
	root, remote, err := e.endRemote()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions merge: %v\n", err)
		return 1
	}
	targets, err := e.fetchMergeTargets(e, root, remote, numbers)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions merge: %v\n", err)
		return 1
	}
	var prs []int
	seen := map[int]bool{}
	failed := false
	fail := func(format string, a ...any) {
		fmt.Fprintf(stderr, "bot-sessions merge: "+format+"\n", a...)
		failed = true
	}
	for _, n := range numbers {
		t, found := targets[n]
		pr := n
		switch {
		case !found:
			fail("#%d names no issue or pull request in this repository", n)
			continue
		case t.IsPR && t.State != "OPEN":
			fail("PR #%d is %s", n, strings.ToLower(t.State))
			continue
		case t.IsPR:
		case len(t.OpenPRs) == 0:
			fail("#%d has no open pull request that closes it", n)
			continue
		case len(t.OpenPRs) > 1:
			fail("#%d has several open pull requests that close it: %s", n, refs(t.OpenPRs))
			continue
		default:
			pr = t.OpenPRs[0]
			fmt.Fprintf(stdout, "PR #%d closes #%d\n", pr, n)
		}
		if !seen[pr] {
			seen[pr] = true
			prs = append(prs, pr)
		}
	}
	var heads map[int]string
	if !failed {
		var problems []string
		heads, problems = e.checkBranchReviews(root, remote, prs)
		for _, problem := range problems {
			fail("%s", problem)
		}
	}
	if failed {
		fmt.Fprintln(stderr, "bot-sessions merge: merged nothing")
		return 1
	}
	for i, pr := range prs {
		fmt.Fprintf(stdout, "merging PR #%d\n", pr)
		if err := e.mergePR(e, root, remote, pr, heads[pr], stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "bot-sessions merge: PR #%d: %v\n", pr, err)
			fmt.Fprintf(stderr, "bot-sessions merge: left unmerged: %s\n", refs(prs[i:]))
			return 1
		}
	}
	return 0
}

// checkBranchReviews returns each pull request's head commit, and lists each
// pull request whose head lacks a branch review that is done and closed,
// with the command that reviews it.
func (e *env) checkBranchReviews(root, remote string, prs []int) (heads map[int]string, problems []string) {
	heads = map[int]string{}
	for _, pr := range prs {
		head, err := e.fetchPRHead(e, root, remote, pr)
		if err != nil {
			problems = append(problems, fmt.Sprintf("PR #%d: %v", pr, err))
			continue
		}
		jobs, err := e.listReviews(e, root, "--branch", head.Branch)
		if err != nil {
			problems = append(problems, fmt.Sprintf("PR #%d: roborev list: %v", pr, err))
			continue
		}
		var newest *roborev.Job
		for i, j := range jobs {
			if j.GitRef == branchReviewRef(head.SHA) && (newest == nil || j.ID > newest.ID) {
				newest = &jobs[i]
			}
		}
		heads[pr] = head.SHA
		short := head.SHA
		if len(short) > 7 {
			short = short[:7]
		}
		var state string
		switch {
		case newest == nil:
			state = "lacks a branch review"
		case newest.Status != "done":
			state = fmt.Sprintf("has branch review job %d with status %s", newest.ID, newest.Status)
		case !newest.Closed:
			state = fmt.Sprintf("has branch review job %d, which is open", newest.ID)
		default:
			continue
		}
		problems = append(problems, fmt.Sprintf("PR #%d at %s %s; run %s", pr, short, state, e.selfCommand("review", strconv.Itoa(pr))))
	}
	return heads, problems
}

// defaultBranchReviewPassed reports whether pull request pr's head has a branch
// review that is done and closed.
func defaultBranchReviewPassed(e *env, root, remote string, pr int) bool {
	_, problems := e.checkBranchReviews(root, remote, []int{pr})
	return len(problems) == 0
}

// refs is each number as #N, joined with commas.
func refs(numbers []int) string {
	names := make([]string, len(numbers))
	for i, n := range numbers {
		names[i] = fmt.Sprintf("#%d", n)
	}
	return strings.Join(names, ", ")
}

// defaultFetchMergeTargets asks GitHub what each number names. A number that names
// nothing is left out.
func defaultFetchMergeTargets(e *env, root, remote string, numbers []int) (map[int]gh.MergeTarget, error) {
	host, repo, err := e.ghRepo(e, root, remote)
	if err != nil {
		return nil, err
	}
	return e.gh.MergeTargets(context.Background(), host, repo, numbers)
}

// defaultMergePR squash-merges pull request pr in the upstream remote's
// repository, and only while its head is the commit head, which the branch
// review checked. gh's output goes to stdout and stderr.
func defaultMergePR(e *env, root, remote string, pr int, head string, stdout, stderr io.Writer) error {
	_, repo, err := e.ghRepo(e, root, remote)
	if err != nil {
		return err
	}
	err = e.gh.Stream(root, []string{"GH_REPO=" + repo}, stdout, stderr, "pr", "merge", fmt.Sprint(pr), "--squash", "--match-head-commit", head)
	if errors.Is(err, gh.ErrNotInstalled) {
		return err
	}
	if err != nil {
		return fmt.Errorf("gh pr merge: %v", err)
	}
	return nil
}
