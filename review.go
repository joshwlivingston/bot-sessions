package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/spf13/cobra"
)

func newReviewCmd(e *env) *cobra.Command {
	var all bool
	var kinds kindFlags
	const summary = "open a review session that checks each issue's branch against the issue"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(reviewSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + reviewHelp + " " + reviewInsideHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev", "claude", "wt", "tmux"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runReview(all, kinds, args, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "review every issue whose recorded build session is ready")
	addKindFlags(cmd.Flags(), &kinds)
	addClaudeArgsFlag(cmd, e)
	return cmd
}

const reviewSynopsis = "bot-sessions review (--all | N...)"

const reviewUsage = "usage: " + reviewSynopsis

// reviewHelp explains the numbers that review accepts.
const reviewHelp = selectionHelp + " An issue number names the issue and its open pull request, when it has one. A pull request number names the pull request and each issue in this repository that it closes. Each review checks the branch against each issue that its pull request closes, or against the named issue when the branch lacks a pull request. --all names each issue whose recorded build session is ready. An error with one issue leaves the other issues' reviews to open."

// reviewInsideHelp explains review inside the session that it replaces.
const reviewInsideHelp = "Run inside a build session that it replaces, review opens the other issues' reviews first. It then waits for the session's turn to end, ends the session, and reviews the session's issue in its tab."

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

func (e *env) runReview(all bool, kinds kindFlags, args []string, stdout, stderr io.Writer) int {
	s := selector{name: "review", usage: reviewUsage, kinds: kinds, candidates: func(e *env) ([]candidate, error) {
		return recordCandidates(e, func(r sessionRecord) bool { return r.Mode == "build" && r.Ready })
	}}
	sel, code, ok := e.selectIssues(s, all, args, stdout, stderr)
	if !ok {
		return code
	}
	// resolvePRs has printed each pull request that lacks a closing issue.
	err := errors.New("found no issue to review")
	if len(sel.issues) > 0 {
		err = e.openReviewSessions(sel.issues, sel.fromPR, stdout)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions review: %v\n", err)
		return 1
	}
	return 0
}

// openReviewSessions opens a review session for each issue. fromPR maps an issue
// to the pull request that named it. An issue that fails leaves the others
// to open. Inside one of the issues' build sessions, that issue goes last,
// and only when the others opened: its hand-off ends this command, and an
// error stays readable in the session.
func (e *env) openReviewSessions(issues []int, fromPR map[int]int, stdout io.Writer) error {
	root, err := e.startRoot()
	if err != nil {
		return err
	}
	inside := os.Getenv(worktreeEnv)
	own := slices.IndexFunc(issues, func(n int) bool { return inside != "" && e.samePath(sessionDir(root, n), inside) })
	var errs []error
	for i, n := range issues {
		if i != own {
			errs = append(errs, e.review(root, n, fromPR[n], false, stdout))
		}
	}
	if own < 0 {
		return errors.Join(errs...)
	}
	n := issues[own]
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("%w\n#%d's session stays open, so these errors stay readable; run the command again for #%d", err, n, n)
	}
	// The session's tab reviews only its own issue after the turn ends.
	old := e.runArgs
	e.runArgs = e.withClaudeArgs([]string{"review", strconv.Itoa(n)})
	defer func() { e.runArgs = old }()
	return e.review(root, n, fromPR[n], true, stdout)
}

// review opens a review session for issue, on pull request pr's branch, or
// on the open pull request that closes the issue when pr is 0. With
// handOff, inside a ready session, the session's tab runs the command
// instead, after the session's turn ends.
func (e *env) review(root string, issue, pr int, handOff bool, stdout io.Writer) error {
	remote := e.upstreamRemote(root)
	var err error
	if pr == 0 {
		if pr, err = e.openPR(root, remote, issue); err != nil {
			return err
		}
	}
	dir := sessionDir(root, issue)
	var head gh.Head
	if pr != 0 {
		if head, err = e.fetchPRHead(e, root, remote, pr); err != nil {
			return err
		}
	}
	if _, err := os.Lstat(dir); err == nil {
		handedOff, err := e.prepareWorktree(root, issue, pr, head, dir, handOff, stdout)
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

// openPR is the open pull request that closes issue, or 0 when the issue
// lacks one.
func (e *env) openPR(root, remote string, issue int) (int, error) {
	targets, err := e.fetchMergeTargets(e, root, remote, []int{issue})
	if err != nil {
		return 0, err
	}
	switch prs := targets[issue].OpenPRs; len(prs) {
	case 0:
		return 0, nil
	case 1:
		return prs[0], nil
	default:
		return 0, fmt.Errorf("#%d has several open pull requests that close it: %s", issue, refs(prs))
	}
}

// prepareWorktree checks the issue's existing worktree: git lists it, and
// it is on pull request pr's head branch, or on any branch when pr is 0. It
// hands over a running build session there, and drops the record of a
// session that ended. With handOff, handedOff is true when review runs
// inside a ready session, whose tab runs review again after the session's
// turn ends.
func (e *env) prepareWorktree(root string, issue, pr int, head gh.Head, dir string, handOff bool, stdout io.Writer) (handedOff bool, err error) {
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
	if handOff {
		if ok, err := e.handOff(stdout); ok || err != nil {
			return ok, err
		}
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
			if err := e.checkStarted(r); err != nil {
				return false, err
			}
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
