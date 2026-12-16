package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
	"github.com/spf13/cobra"
)

func newReviewCmd(e *env) *cobra.Command {
	const summary = "open a review session that checks an issue's branch against the issue"
	return &cobra.Command{
		Use:         strings.TrimPrefix(reviewSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + reviewNumbersHelp + " " + reviewInsideHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev", "claude", "wt", "tmux"),
		RunE:        runE(e.runReview),
	}
}

const reviewSynopsis = "bot-sessions review N"

const reviewUsage = "usage: " + reviewSynopsis + "\n" + reviewNumbersHelp

// reviewNumbersHelp explains the number that review accepts.
const reviewNumbersHelp = "N is an issue number or a pull request number. An issue number names the issue and its open pull request, when it has one. A pull request number names the pull request and each issue in this repository that it closes. The review checks the branch against each issue that its pull request closes, or against the named issue when the branch lacks a pull request."

// reviewInsideHelp explains review inside the session that it replaces.
const reviewInsideHelp = "Run inside the build session that it replaces, review waits for the session's turn to end, ends the session, and then runs in the session's tab."

// defaultFetchPRHead asks GitHub for pull request pr's head.
func defaultFetchPRHead(e *env, root, remote string, pr int) (gh.Head, error) {
	_, repo, err := e.ghRepo(e, root, remote)
	if err != nil {
		return gh.Head{}, err
	}
	return e.gh.PRHead(root, repo, pr)
}

// defaultPushRepository is the push remote and its repository as
// OWNER/NAME.
func defaultPushRepository(e *env, root string) (remote, repo string, err error) {
	remote = e.pushRemote(root)
	_, repo, err = e.remoteGitHubRepo(root, remote)
	return remote, repo, err
}

func (e *env) runReview(args []string, stdout, stderr io.Writer) int {
	numbers, code, ok := e.parseNumberArgs("review", reviewUsage, args, stdout, stderr)
	if !ok {
		return code
	}
	if len(numbers) > 1 {
		fmt.Fprintf(stderr, "bot-sessions review: name one issue or pull request number\n%s\n", reviewUsage)
		return 2
	}
	if !e.preflight("review", stderr) {
		return 1
	}
	if err := e.review(numbers[0], stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions review: %v\n", err)
		return 1
	}
	return 0
}

func (e *env) review(n int, stdout io.Writer) error {
	root, err := e.startRoot()
	if err != nil {
		return err
	}
	remote := e.upstreamRemote(root)
	issue, pr, err := e.reviewTarget(root, remote, n, stdout)
	if err != nil {
		return err
	}
	dir := sessionDir(root, issue)
	var head gh.Head
	if pr != 0 {
		if head, err = e.fetchPRHead(e, root, remote, pr); err != nil {
			return err
		}
	}
	if _, err := os.Lstat(dir); err == nil {
		handedOff, err := e.prepareWorktree(root, issue, pr, head, dir, stdout)
		if handedOff || err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	} else if err := e.restoreWorktree(root, issue, pr, head, dir); err != nil {
		return err
	}
	self, err := e.selfPath()
	if err != nil {
		return err
	}
	num := fmt.Sprint(issue)
	name := fmt.Sprintf("%s/%s (review)", filepath.Base(root), num)
	s := session{issue: issue, mode: "review", name: name, prompt: "review " + num, dir: dir, existing: true}
	return e.launch(root, self, "", []session{s}, stdout)
}

// reviewTarget resolves n to the session's issue, the first one that n
// names, and the open pull request that closes it. pr is 0 when the issue
// lacks an open pull request.
func (e *env) reviewTarget(root, remote string, n int, stdout io.Writer) (issue, pr int, err error) {
	issues, err := e.expandPRs(root, remote, []int{n}, []int{n}, stdout)
	if err != nil {
		return 0, 0, err
	}
	if len(issues) == 0 {
		// expandPRs has printed each pull request that lacks a closing issue.
		return 0, 0, errors.New("found no issue to review")
	}
	issue = issues[0]
	if issue != n {
		return issue, n, nil
	}
	targets, err := e.fetchMergeTargets(e, root, remote, []int{issue})
	if err != nil {
		return 0, 0, err
	}
	switch prs := targets[issue].OpenPRs; len(prs) {
	case 0:
		return issue, 0, nil
	case 1:
		return issue, prs[0], nil
	default:
		return 0, 0, fmt.Errorf("#%d has several open pull requests that close it: %s", issue, refs(prs))
	}
}

// prepareWorktree checks the issue's existing worktree: git lists it, and
// it is on pull request pr's head branch, or on any branch when pr is 0. It
// hands over a running build session there, and drops the record of a
// session that ended. handedOff is true when review runs inside a ready
// session, whose tab runs review again after the session's turn ends.
func (e *env) prepareWorktree(root string, issue, pr int, head gh.Head, dir string, stdout io.Writer) (handedOff bool, err error) {
	// Git in an unlisted folder acts on the main checkout.
	registered, err := e.worktreeRegistered(root, dir)
	if err != nil {
		return false, err
	}
	if !registered {
		return false, fmt.Errorf("%s exists, but git doesn't list it as a worktree; remove it or run %s", dir, e.selfCommand("prune"))
	}
	branch, err := e.git.Output(dir, "symbolic-ref", "-q", "--short", "HEAD")
	if err != nil {
		return false, fmt.Errorf("#%d has no branch: %s is detached", issue, dir)
	}
	if pr != 0 && branch != head.Branch {
		return false, fmt.Errorf("%s is on %s, but PR #%d's branch is %s", dir, branch, pr, head.Branch)
	}
	if ok, err := e.handOff(stdout); ok || err != nil {
		return ok, err
	}
	records, err := e.loadSessions()
	if err != nil {
		return false, err
	}
	for _, r := range records {
		if !e.samePath(r.Worktree, dir) {
			continue
		}
		switch {
		case !e.sessionRunning(r):
			if err := e.dropRecord(r.Worktree); err != nil {
				return false, err
			}
		case r.Mode != "build":
			return false, fmt.Errorf("#%d has a running %s session in %s; end it first", issue, r.Mode, dir)
		default:
			if err := e.checkOutsideSession(r, "review", fmt.Sprintf("reviewing #%d ends the build session there", issue)); err != nil {
				return false, err
			}
			fmt.Fprintf(stdout, "ending the build session for #%d and keeping %s\n", issue, dir)
			if err := e.handOver(r); err != nil {
				return false, err
			}
		}
	}
	return false, nil
}

// checkOutsideSession refuses to end a session that the named command runs
// inside, because ending the session would end the command too. reason
// completes the message.
func (e *env) checkOutsideSession(r sessionRecord, command, reason string) error {
	wd := e.callerDir
	if wd == "" {
		wd = e.dir
	}
	if e.within(r.Worktree, wd) {
		hint := e.selfCommandElsewhere(command)
		return fmt.Errorf("run %s outside %s, because %s", hint, r.Worktree, reason)
	}
	return nil
}

// restoreWorktree creates the issue's worktree on the head branch of pull
// request pr, fetched from the push remote.
func (e *env) restoreWorktree(root string, issue, pr int, head gh.Head, dir string) error {
	if pr == 0 {
		return fmt.Errorf("#%d has no branch: %s is missing, and no open pull request closes the issue", issue, dir)
	}
	push, pushRepo, err := e.pushRepository(e, root)
	if err != nil {
		return err
	}
	if !strings.EqualFold(head.Repo, pushRepo) {
		return fmt.Errorf("PR #%d's branch is in %s, and the push remote %s is %s", pr, head.Repo, push, pushRepo)
	}
	tracking := "refs/remotes/" + push + "/" + head.Branch
	if out, err := e.git.Cmd(root, "fetch", "-q", push, "+refs/heads/"+head.Branch+":"+tracking).CombinedOutput(); err != nil {
		return fmt.Errorf("git fetch %s %s: %v: %s", push, head.Branch, err, strings.TrimSpace(string(out)))
	}
	if err := e.ensureIgnored(root, worktreesFolder, io.Discard); err != nil {
		return err
	}
	upstream := push + "/" + head.Branch
	local, err := e.git.Output(root, "rev-parse", "--verify", "-q", "refs/heads/"+head.Branch)
	if err != nil {
		return e.git.Run(root, "worktree", "add", "-q", "--track", "-b", head.Branch, dir, tracking)
	}
	// The review checks the pull request's newest commit, so the local
	// branch must lead to it.
	if err := e.git.Cmd(root, "merge-base", "--is-ancestor", local, tracking).Run(); err != nil {
		return fmt.Errorf("the local branch %s has commits that %s lacks; push or remove them first", head.Branch, upstream)
	}
	// Git refuses a branch that another worktree has checked out, before it
	// changes anything.
	if err := e.git.Run(root, "worktree", "add", "-q", dir, head.Branch); err != nil {
		return err
	}
	if err := e.git.Run(dir, "merge", "-q", "--ff-only", tracking); err != nil {
		return err
	}
	return e.git.Run(dir, "branch", "-q", "--set-upstream-to="+upstream)
}

// parseNumberArgs reads the issue and pull request numbers that the named
// command takes. When ok is false, it has printed the problem, and the
// command returns code.
func (e *env) parseNumberArgs(name, usage string, args []string, stdout, stderr io.Writer) (numbers []int, code int, ok bool) {
	if len(args) == 0 {
		fmt.Fprintf(stderr, "bot-sessions %s: name at least one issue or pull request number\n%s\n", name, usage)
		return nil, 2, false
	}
	var items issuerange.Selection
	for _, a := range args {
		r, isRange, err := issuerange.Parse(a)
		n, numErr := strconv.Atoi(a)
		switch {
		case err != nil:
			fmt.Fprintf(stderr, "bot-sessions %s: %v\n%s\n", name, err, usage)
			return nil, 2, false
		case isRange:
			items = append(items, issuerange.Item{Range: r})
		case numErr != nil || n < 1:
			fmt.Fprintf(stderr, "bot-sessions %s: %q is not an issue or pull request number\n", name, a)
			return nil, 2, false
		default:
			items = append(items, issuerange.Item{Number: n})
		}
	}
	s := selector{name: name, usage: usage, kinds: kindFlags{issuesOnly: true}}
	sel, code, ok := e.expandRanges(s, items, stdout, stderr)
	return sel.issues, code, ok
}
