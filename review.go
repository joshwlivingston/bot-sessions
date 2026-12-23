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
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

func newReviewCmd(e *env) *cobra.Command {
	var all bool
	var kinds kindFlags
	const summary = "open a review session that checks each issue's branch against the issue"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(reviewSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + reviewHelp + " " + reviewInsideHelp + "\n\n" + autoHelp,
		Annotations: withHandOff(toolsAnnotation("git", "gh", "roborev", "wt", "tmux")),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runReview(all, kinds, args, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "review every issue whose recorded build session is ready")
	addKindFlags(cmd.Flags(), &kinds)
	addAgentFlags(cmd, e)
	addAutoFlag(cmd, e, issueAutoHelp)
	return cmd
}

const reviewSynopsis = "bot-sessions review (--all | N...)"

const reviewUsage = "usage: " + reviewSynopsis

// reviewHelp explains the numbers that review accepts.
const reviewHelp = selectionHelp + " An issue number names the issue and its open pull request, when it has one. A pull request number names the pull request and each issue in this repository that it closes. Each review checks the branch against each issue that its pull request closes and the named issue, and checks the pull request's title and body. The branch needs an open pull request, which bot-sessions submit N opens. A pull request number opens one review session, for an issue that it closes and that N also names, or else for the first issue that it closes. --all names each issue whose recorded build session is ready. An error with one issue leaves the other issues' reviews to open."

// reviewInsideHelp explains review inside the session that it replaces.
const reviewInsideHelp = "Run inside a build session that it replaces, review opens the other issues' reviews first. It then waits for the session's turn to end, ends the session, and reviews the session's issue in its tab."

// defaultFetchPRHead reads pull request pr's head from the local copy.
func defaultFetchPRHead(e *env, root, remote string, pr int) (gh.Head, error) {
	return withNumbers(e, root, remote, []int{pr}, func(db *ghcopy.DB, r ghcopy.Repo) (gh.Head, error) {
		return db.PRHead(r, pr)
	})
}

// defaultPushRepository is the push remote and its repository as
// OWNER/NAME.
func defaultPushRepository(e *env, root string) (remote, repo string, err error) {
	remote = e.pushRemote(root)
	_, repo, err = e.remoteGitHubRepo(root, remote)
	return remote, repo, err
}

func (e *env) runReview(all bool, kinds kindFlags, args []string, stdout, stderr io.Writer) int {
	sel, code, ok := e.selectIssues(actionSelector("review", kinds), all, args, stdout, stderr)
	if !ok {
		return code
	}
	// resolvePRs has printed each pull request that lacks a closing issue.
	err := errors.New("found no issue to review")
	if issues := firstPerPR(sel); len(issues) > 0 {
		err = e.openReviewSessions(issues, sel.fromPR, stdout)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions review: %v\n", err)
		return 1
	}
	return 0
}

// firstPerPR is sel's issues with only the first issue for each pull request
// that a pull request number named. One review already checks the pull
// request's branch against every issue that it closes, and a second session
// would need the branch that the first worktree holds. An issue that its own
// number named stays, and its pull request opens no other session.
func firstPerPR(sel selection) []int {
	seen := map[int]bool{}
	for _, n := range sel.issues {
		if pr, fromPR := sel.fromPR[n]; fromPR && slices.Contains(sel.named, n) {
			seen[pr] = true
		}
	}
	var issues []int
	for _, n := range sel.issues {
		pr, fromPR := sel.fromPR[n]
		if fromPR && !slices.Contains(sel.named, n) {
			if seen[pr] {
				continue
			}
			seen[pr] = true
		}
		issues = append(issues, n)
	}
	return issues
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
	records, err := e.loadSessions()
	if err != nil {
		return err
	}
	if err := e.resolveAgents(records, issues, "review"); err != nil {
		return err
	}
	targets := make([]reviewTarget, len(issues))
	for i, n := range issues {
		targets[i] = e.resolveReview(root, n, fromPR[n])
	}
	inside := os.Getenv(worktreeEnv)
	own := slices.IndexFunc(targets, func(t reviewTarget) bool { return inside != "" && t.err == nil && e.samePath(t.dir, inside) })
	var errs []error
	for i, t := range targets {
		if i != own {
			errs = append(errs, e.review(root, t, false, stdout))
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
	e.runArgs = e.withAgentArgs([]string{"review", strconv.Itoa(n)})
	defer func() { e.runArgs = old }()
	return e.review(root, targets[own], true, stdout)
}

// reviewTarget is what a review of one issue works on: the pull request,
// its head, and the worktree that the session opens in.
type reviewTarget struct {
	issue, pr int
	head      gh.Head
	dir       string
	// exists is true when dir is a worktree already. Otherwise review
	// creates it on the head branch.
	exists bool
	// err is why the review can't open.
	err error
}

// resolveReview finds issue's review target, on pull request pr, or on the
// open pull request that closes the issue when pr is 0.
func (e *env) resolveReview(root string, issue, pr int) reviewTarget {
	t := reviewTarget{issue: issue, pr: pr}
	remote := e.upstreamRemote(root)
	if t.pr == 0 {
		if t.pr, t.err = e.openPR(root, remote, issue); t.err != nil {
			return t
		}
	}
	if t.pr != 0 {
		if t.head, t.err = e.fetchPRHead(e, root, remote, t.pr); t.err != nil {
			return t
		}
	}
	t.dir, t.exists, t.err = e.reviewDir(root, issue, t.pr, t.head)
	return t
}

// reviewDir is the worktree that issue's review opens in: the issue's own
// worktree when it exists, or else the linked worktree that has pull
// request pr's head branch checked out. A branch built for one issue can
// close another, and its worktree holds commits that the remote lacks.
// exists is false when review creates the issue's own worktree.
func (e *env) reviewDir(root string, issue, pr int, head gh.Head) (dir string, exists bool, err error) {
	dir = session.IssueDir(root, issue)
	if _, err := os.Lstat(dir); err == nil {
		return dir, true, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", false, err
	}
	if pr == 0 {
		return dir, false, nil
	}
	// A branch of the same name in another repository is a different
	// branch, and restoreWorktree refuses it.
	if _, pushRepo, err := e.pushRepository(e, root); err != nil || !strings.EqualFold(head.Repo, pushRepo) {
		return dir, false, nil
	}
	path, err := e.git.BranchWorktree(root, head.Branch)
	switch {
	case err != nil:
		return "", false, fmt.Errorf("git worktree list: %w", err)
	case path == "":
		return dir, false, nil
	case e.samePath(path, root):
		return "", false, fmt.Errorf("the main checkout %s has %s checked out; switch it to another branch first", root, head.Branch)
	}
	// git worktree list prints forward slashes on Windows too.
	return filepath.FromSlash(path), true, nil
}

// review opens a review session for t.issue in t.dir. With handOff,
// inside a ready session, the session's tab runs the command instead, after
// the session's turn ends.
func (e *env) review(root string, t reviewTarget, handOff bool, stdout io.Writer) error {
	if t.err != nil {
		return t.err
	}
	if t.exists {
		handedOff, err := e.prepareWorktree(root, t.issue, t.pr, t.head, t.dir, handOff, stdout)
		if handedOff || err != nil {
			return err
		}
	} else if err := e.restoreWorktree(root, t.issue, t.pr, t.head, t.dir); err != nil {
		return err
	}
	self, err := e.selfPath()
	if err != nil {
		return err
	}
	s := session.New(root, t.issue, "review")
	s.Worktree = t.dir
	return e.launch(root, self, "", []opening{{Session: s, existing: true}}, stdout)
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
	if err := e.writeAutoFiles([]int{issue}); err != nil {
		return false, err
	}
	records, err := e.loadSessions()
	if err != nil {
		return false, err
	}
	review, _ := session.Lookup("review")
	for _, r := range records {
		if !e.samePath(r.Worktree, dir) {
			continue
		}
		switch {
		case !e.sessionRunning(r):
			if err := e.dropRecord(r.Worktree); err != nil {
				return false, err
			}
		case !review.Replaces(r.Mode):
			return false, fmt.Errorf("#%d has a running %s session in %s; end it first", r.Issue, r.Mode, dir)
		default:
			if err := e.checkStarted(r); err != nil {
				return false, err
			}
			if err := e.checkOutsideSession(r, "review", fmt.Sprintf("reviewing #%d ends the build session there", issue)); err != nil {
				return false, err
			}
			fmt.Fprintf(stdout, "ending the build session for #%d and keeping %s\n", r.Issue, dir)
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
func (e *env) checkOutsideSession(r session.Session, command, reason string) error {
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
	// A deleted worktree that git still lists keeps its branch checked out,
	// and git worktree add refuses that branch.
	if err := e.git.PruneWorktrees(root); err != nil {
		return fmt.Errorf("git worktree prune: %w", err)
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
	if err := e.ensureIgnored(root, session.WorktreesFolder, io.Discard); err != nil {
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
