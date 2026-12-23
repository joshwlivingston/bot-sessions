package main

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
	"github.com/joshwlivingston/bot-sessions/internal/roborev"
	"github.com/spf13/cobra"
)

func newMergeCmd(e *env) *cobra.Command {
	var all bool
	var kinds kindFlags
	var skipChecks []string
	const summary = "squash-merge each pull request, or the open pull request that closes each issue"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(mergeSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + mergeHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runMerge(all, kinds, skipChecks, args, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "merge the pull request of every open issue whose only open pull request passed its branch reviews")
	// StringArrayVar keeps a check name with a comma whole.
	cmd.Flags().StringArrayVar(&skipChecks, "skip-check", nil, "merge despite the failed or cancelled CI check `NAME`; repeat it for more")
	addKindFlags(cmd.Flags(), &kinds)
	return cmd
}

const mergeSynopsis = "bot-sessions merge (--all | N...)"

const mergeUsage = "usage: " + mergeSynopsis

const mergeHelp = selectionHelp + " An issue number names the open pull request in this repository that closes the issue. A pull request number names that pull request. --all names each open issue with exactly one open pull request, whose branch reviews are done and closed. Each pull request merges only when its branch reviews are done and closed, every CI check on its head passed, and its branch merges into the base branch without conflicts. --skip-check NAME lets a pull request merge while its check NAME failed or was cancelled, and the command prints each check that it skipped. NAME covers every check with that name. A check that is still running blocks the merge even when --skip-check names it."

func (e *env) runMerge(all bool, kinds kindFlags, skipChecks []string, args []string, stdout, stderr io.Writer) int {
	sel, code, ok := e.selectIssues(actionSelector("merge", kinds), all, args, stdout, stderr)
	if !ok {
		return code
	}
	// merge finds each issue's open pull request itself, so it takes the
	// numbers as named, and the issues that --all or the picker named.
	return e.merge(sel.mergeNumbers(), skipChecks, stdout, stderr)
}

func (sel selection) mergeNumbers() []int {
	if sel.named != nil {
		return sel.named
	}
	return sel.issues
}

// merge squash-merges each pull request that the numbers name, and returns
// the exit code. It resolves every number before it merges anything, so that
// a mistyped number leaves every pull request open. A failed or cancelled CI
// check that skipChecks names leaves the merge unblocked.
func (e *env) merge(numbers []int, skipChecks []string, stdout, stderr io.Writer) int {
	root, remote, err := e.endRemote()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions merge: %v\n", err)
		return 1
	}
	if err := e.checkCopy(e, root, remote); err != nil {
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
		fail("%v", broker.ErrChanged)
	}
	var heads map[int]gh.Head
	skipped := map[int][]gh.Check{}
	if !failed {
		var problems []string
		heads, problems = e.checkBranchReviews(root, remote, prs)
		repo := e.handoverRepo(root, remote)
		for _, pr := range prs {
			if head, ok := heads[pr]; ok {
				prProblems, prSkipped := e.prReadyProblems(pr, head, repo, skipChecks)
				problems = append(problems, prProblems...)
				skipped[pr] = prSkipped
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
	// The copy reads each pull request and the issues that it closes after
	// the merges, whether they succeed or fail.
	touched := append(slices.Clone(prs), numbers...)
	if closings, err := e.fetchNumbers(e, root, remote, prs); err == nil {
		for _, issues := range closings {
			touched = append(touched, issues...)
		}
	}
	defer e.afterWrite(stderr, "merge", root, []copyTarget{{numbers: touched}})
	for i, pr := range prs {
		for _, c := range skipped[pr] {
			fmt.Fprintf(stdout, "PR #%d: skipping failed CI check %s\n", pr, c.Name)
		}
		fmt.Fprintf(stdout, "merging PR #%d\n", pr)
		err := e.mergePR(e, root, remote, pr, heads[pr].SHA, stdout, stderr)
		// A session that a later step of the batch opens starts from the
		// merged branch.
		if e.batch != nil {
			e.batch.bases = nil
		}
		if err != nil {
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
// conflict with its base branch. repo, as OWNER/NAME, goes into the command
// that waits for the checks. It also returns the failed checks that
// skipChecks names, which leave the merge unblocked.
func (e *env) prReadyProblems(pr int, head gh.Head, repo string, skipChecks []string) (problems []string, skipped []gh.Check) {
	running, failed := head.CI()
	var unnamed []gh.Check
	for _, c := range failed {
		if slices.Contains(skipChecks, c.Name) {
			skipped = append(skipped, c)
		} else {
			unnamed = append(unnamed, c)
		}
	}
	if len(running) > 0 {
		problems = append(problems, fmt.Sprintf("PR #%d at %s has CI checks that are still running: %s; run gh pr checks %d --repo %s --watch", pr, shortSHA(head.SHA), gh.CheckNames(running), pr, repo))
	}
	if len(unnamed) > 0 {
		problem := fmt.Sprintf("PR #%d at %s has failed CI checks: %s; to merge without them, ", pr, shortSHA(head.SHA), gh.CheckNames(unnamed))
		// The command names every failed check, so that it also keeps the
		// checks that this run already skipped. The pull request's author
		// chooses check names, so a name that a shell would expand inside
		// double quotes gets no command to paste.
		args := []string{"merge", strconv.Itoa(pr)}
		for _, c := range failed {
			if !pasteSafe(c.Name) {
				args = nil
				break
			}
			args = append(args, "--skip-check", shellQuote(c.Name))
		}
		if args != nil {
			problem += "run " + e.selfCommand(args...)
		} else {
			problem += "name each one with --skip-check"
		}
		problems = append(problems, problem)
	}
	switch head.Mergeable {
	case "MERGEABLE":
	case "CONFLICTING":
		problems = append(problems, fmt.Sprintf("PR #%d conflicts with %s", pr, head.Base))
	default:
		problems = append(problems, fmt.Sprintf("GitHub is still checking PR #%d for conflicts with %s; run the command again", pr, head.Base))
	}
	return problems, skipped
}

// pasteSafe reports whether name keeps its text inside double quotes in
// PowerShell, cmd and POSIX shells. PowerShell also reads curly quotes as
// quotes, so only printable ASCII passes.
func pasteSafe(name string) bool {
	return !strings.ContainsFunc(name, func(r rune) bool {
		return r < ' ' || r > '~' || strings.ContainsRune("$`%!\"\\", r)
	})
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

// defaultFetchMergeTargets reads from the local copy what each number
// names. A number that names nothing is left out.
func defaultFetchMergeTargets(e *env, root, remote string, numbers []int) (map[int]gh.MergeTarget, error) {
	return withNumbers(e, root, remote, numbers, func(db *ghcopy.DB, r ghcopy.Repo) (map[int]gh.MergeTarget, error) {
		return db.MergeTargets(r, numbers)
	})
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
