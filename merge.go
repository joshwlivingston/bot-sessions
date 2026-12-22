package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/broker"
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
	cmd.Flags().BoolVarP(&all, "all", "a", false, "merge the pull request of every open issue whose only open pull request passed its branch reviews")
	addKindFlags(cmd.Flags(), &kinds)
	return cmd
}

const mergeSynopsis = "bot-sessions merge (--all | N...)"

const mergeUsage = "usage: " + mergeSynopsis

const mergeHelp = selectionHelp + " An issue number names the open pull request in this repository that closes the issue. A pull request number names that pull request. --all names each open issue with exactly one open pull request, whose branch reviews are done and closed. Each pull request merges only when its branch reviews are done and closed, every CI check on its head passed, and its branch merges into the base branch without conflicts."

func (e *env) runMerge(all bool, kinds kindFlags, args []string, stdout, stderr io.Writer) int {
	sel, code, ok := e.selectIssues(actionSelector("merge", kinds), all, args, stdout, stderr)
	if !ok {
		return code
	}
	// merge finds each issue's open pull request itself, so it takes the
	// numbers as named, and the issues that --all or the picker named.
	return e.merge(sel.mergeNumbers(), stdout, stderr)
}

func (sel selection) mergeNumbers() []int {
	if sel.named != nil {
		return sel.named
	}
	return sel.issues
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
	if e.approved != nil && !slices.Equal(prs, e.approved.Targets.PRs) {
		fail("%v", broker.ErrApproval)
	}
	var heads map[int]gh.Head
	if !failed {
		var problems []string
		heads, problems = e.checkBranchReviews(root, remote, prs)
		base, repo := e.defaultBranch(root), e.handoverRepo(root, remote)
		for _, pr := range prs {
			if head, ok := heads[pr]; ok {
				problems = append(problems, prReadyProblems(pr, head, base, repo)...)
			}
		}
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
		if err := e.mergePR(e, root, remote, pr, heads[pr].SHA, stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "bot-sessions merge: PR #%d: %v\n", pr, err)
			fmt.Fprintf(stderr, "bot-sessions merge: left unmerged: %s\n", refs(prs[i:]))
			return 1
		}
	}
	return 0
}

// checkBranchReviews returns each pull request's head, and lists each
// branch review of a pull request's head that is missing, unfinished or
// open, with the command that reviews it.
func (e *env) checkBranchReviews(root, remote string, prs []int) (heads map[int]gh.Head, problems []string) {
	heads = map[int]gh.Head{}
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
		heads[pr] = head
		short := shortSHA(head.SHA)
		for _, kind := range branchReviewKinds {
			var newest *roborev.Job
			for i, j := range jobs {
				if j.GitRef == kind.prefix+head.SHA && (newest == nil || j.ID > newest.ID) {
					newest = &jobs[i]
				}
			}
			var state string
			switch {
			case newest == nil:
				state = "lacks a " + kind.noun
			case newest.Status != "done":
				state = fmt.Sprintf("has %s job %d with status %s", kind.noun, newest.ID, newest.Status)
			case !newest.Closed:
				state = fmt.Sprintf("has %s job %d, which is open", kind.noun, newest.ID)
			default:
				continue
			}
			problems = append(problems, fmt.Sprintf("PR #%d at %s %s; run %s", pr, short, state, e.selfCommand("review", strconv.Itoa(pr))))
		}
	}
	return heads, problems
}

// prReadyProblems lists what keeps pull request pr from merging besides its
// branch reviews: CI checks on its head that are running or failed, and a
// conflict with base. repo, as OWNER/NAME, goes into the command that
// waits for the checks.
func prReadyProblems(pr int, head gh.Head, base, repo string) []string {
	var problems []string
	running, failed := head.CI()
	if len(running) > 0 {
		problems = append(problems, fmt.Sprintf("PR #%d at %s has CI checks that are still running: %s; run gh pr checks %d --repo %s --watch", pr, shortSHA(head.SHA), gh.CheckNames(running), pr, repo))
	}
	if len(failed) > 0 {
		problems = append(problems, fmt.Sprintf("PR #%d at %s has failed CI checks: %s", pr, shortSHA(head.SHA), gh.CheckNames(failed)))
	}
	switch head.Mergeable {
	case "MERGEABLE":
	case "CONFLICTING":
		problems = append(problems, fmt.Sprintf("PR #%d conflicts with %s", pr, base))
	default:
		problems = append(problems, fmt.Sprintf("GitHub is still checking PR #%d for conflicts with %s; run the command again", pr, base))
	}
	return problems
}

// handoverRepo is the upstream remote's repository as OWNER/NAME, for the
// --repo flag of a command that the maintainer runs.
func (e *env) handoverRepo(root, remote string) string {
	if repo := e.git.RemoteRepo(root, remote); repo != "" {
		return repo
	}
	return unknownRepo
}

// shortSHA is a commit's first seven characters.
func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// defaultBranchReviewPassed reports whether both branch reviews of pull
// request pr's head are done and closed.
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
