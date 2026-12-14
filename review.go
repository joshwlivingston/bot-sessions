package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

func newReviewCmd() *cobra.Command {
	const summary = "open a review session that checks an issue's branch against the issue"
	return &cobra.Command{
		Use:         strings.TrimPrefix(reviewSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + reviewNumbersHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev", "claude", "wt", "tmux"),
		RunE:        runE(runReview),
	}
}

const reviewSynopsis = "bot-sessions review N"

const reviewUsage = "usage: " + reviewSynopsis + "\n" + reviewNumbersHelp

// reviewNumbersHelp explains the number that review accepts.
const reviewNumbersHelp = "N is an issue number or a pull request number. An issue number names the issue and its open pull request, when it has one. A pull request number names the pull request and each issue in this repository that it closes. The review checks the branch against each issue that its pull request closes, or against the named issue when the branch lacks a pull request."

// prHead is the branch that a pull request merges.
type prHead struct {
	branch string
	sha    string
	// repo is the head repository as OWNER/NAME.
	repo string
}

// fetchPRHead asks GitHub for pull request pr's head. Tests replace it.
var fetchPRHead = func(root, remote string, pr int) (prHead, error) {
	var v struct {
		HeadRefName string `json:"headRefName"`
		HeadRefOid  string `json:"headRefOid"`
		Owner       struct {
			Login string `json:"login"`
		} `json:"headRepositoryOwner"`
		Repo struct {
			Name string `json:"name"`
		} `json:"headRepository"`
	}
	if err := ghJSON(root, remote, &v, "pr", "view", fmt.Sprint(pr), "--json", "headRefName,headRefOid,headRepositoryOwner,headRepository"); err != nil {
		return prHead{}, err
	}
	return prHead{branch: v.HeadRefName, sha: v.HeadRefOid, repo: v.Owner.Login + "/" + v.Repo.Name}, nil
}

// pushRepository is the push remote and its repository as OWNER/NAME. Tests
// replace it, because a test remote is a local folder.
var pushRepository = func(root string) (remote, repo string, err error) {
	remote = pushRemote(root)
	_, repo, err = remoteGitHubRepo(root, remote)
	return remote, repo, err
}

func runReview(args []string, stdout, stderr io.Writer) int {
	numbers, ok := parseNumberArgs("review", reviewUsage, args, stderr)
	if !ok {
		return 2
	}
	if len(numbers) > 1 {
		fmt.Fprintf(stderr, "bot-sessions review: name one issue or pull request number\n%s\n", reviewUsage)
		return 2
	}
	if !preflight("review", stderr) {
		return 1
	}
	if err := review(numbers[0], stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions review: %v\n", err)
		return 1
	}
	return 0
}

func review(n int, stdout io.Writer) error {
	root, err := startRoot()
	if err != nil {
		return err
	}
	remote := upstreamRemote(root)
	issue, pr, err := reviewTarget(root, remote, n, stdout)
	if err != nil {
		return err
	}
	dir := sessionDir(root, issue)
	var head prHead
	if pr != 0 {
		if head, err = fetchPRHead(root, remote, pr); err != nil {
			return err
		}
	}
	if _, err := os.Lstat(dir); err == nil {
		if err := prepareWorktree(root, issue, pr, head, dir, stdout); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	} else if err := restoreWorktree(root, issue, pr, head, dir); err != nil {
		return err
	}
	self, err := selfPath()
	if err != nil {
		return err
	}
	num := fmt.Sprint(issue)
	name := fmt.Sprintf("%s/%s (review)", filepath.Base(root), num)
	s := session{issue: issue, mode: "review", name: name, prompt: "review " + num, dir: dir, existing: true}
	return launch(root, self, "", []session{s}, stdout)
}

// reviewTarget resolves n to the session's issue, the first one that n
// names, and the open pull request that closes it. pr is 0 when the issue
// has no open pull request.
func reviewTarget(root, remote string, n int, stdout io.Writer) (issue, pr int, err error) {
	issues, err := expandPRs(root, remote, []int{n}, []int{n}, stdout)
	if err != nil {
		return 0, 0, err
	}
	if len(issues) == 0 {
		// expandPRs said why.
		return 0, 0, errors.New("found no issue to review")
	}
	issue = issues[0]
	if issue != n {
		return issue, n, nil
	}
	targets, err := fetchMergeTargets(root, remote, []int{issue})
	if err != nil {
		return 0, 0, err
	}
	switch prs := targets[issue].openPRs; len(prs) {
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
// session that ended.
func prepareWorktree(root string, issue, pr int, head prHead, dir string, stdout io.Writer) error {
	// Git in an unlisted folder acts on the main checkout.
	registered, err := worktreeRegistered(root, dir)
	if err != nil {
		return err
	}
	if !registered {
		return fmt.Errorf("%s exists, but git doesn't list it as a worktree; remove it or run %s", dir, selfCommand("prune"))
	}
	branch, err := gitOutput(dir, "symbolic-ref", "-q", "--short", "HEAD")
	if err != nil {
		return fmt.Errorf("#%d has no branch: %s is detached", issue, dir)
	}
	if pr != 0 && branch != head.branch {
		return fmt.Errorf("%s is on %s, but PR #%d's branch is %s", dir, branch, pr, head.branch)
	}
	records, err := loadSessions()
	if err != nil {
		return err
	}
	for _, r := range records {
		if !samePath(r.Worktree, dir) {
			continue
		}
		switch {
		case !sessionRunning(r):
			if err := dropRecord(r.Worktree); err != nil {
				return err
			}
		case r.Mode != "build":
			return fmt.Errorf("#%d has a running %s session in %s; end it first", issue, r.Mode, dir)
		default:
			if err := checkOutsideSession(r, "review", fmt.Sprintf("reviewing #%d ends the build session there", issue)); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "ending the build session for #%d and keeping %s\n", issue, dir)
			if err := handOver(r); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkOutsideSession refuses to end a session that the named command runs
// inside, because ending the session would end the command too. reason
// completes the message.
func checkOutsideSession(r sessionRecord, command, reason string) error {
	wd := callerDir
	if wd == "" {
		var err error
		if wd, err = os.Getwd(); err != nil {
			return err
		}
	}
	if within(r.Worktree, wd) {
		hint, err := selfCommandElsewhere(command)
		if err != nil {
			return err
		}
		return fmt.Errorf("run %s outside %s, because %s", hint, r.Worktree, reason)
	}
	return nil
}

// restoreWorktree creates the issue's worktree on the head branch of pull
// request pr, fetched from the push remote.
func restoreWorktree(root string, issue, pr int, head prHead, dir string) error {
	if pr == 0 {
		return fmt.Errorf("#%d has no branch: %s is missing, and no open pull request closes the issue", issue, dir)
	}
	push, pushRepo, err := pushRepository(root)
	if err != nil {
		return err
	}
	if !strings.EqualFold(head.repo, pushRepo) {
		return fmt.Errorf("PR #%d's branch is in %s, and the push remote %s is %s", pr, head.repo, push, pushRepo)
	}
	tracking := "refs/remotes/" + push + "/" + head.branch
	if out, err := exec.Command("git", "-C", root, "fetch", "-q", push, "+refs/heads/"+head.branch+":"+tracking).CombinedOutput(); err != nil {
		return fmt.Errorf("git fetch %s %s: %v: %s", push, head.branch, err, strings.TrimSpace(string(out)))
	}
	if err := ensureIgnored(root, worktreesFolder, io.Discard); err != nil {
		return err
	}
	upstream := push + "/" + head.branch
	local, err := gitOutput(root, "rev-parse", "--verify", "-q", "refs/heads/"+head.branch)
	if err != nil {
		return runGit(root, "worktree", "add", "-q", "--track", "-b", head.branch, dir, tracking)
	}
	// The review checks the pull request's newest commit, so the local
	// branch must lead to it.
	if err := exec.Command("git", "-C", root, "merge-base", "--is-ancestor", local, tracking).Run(); err != nil {
		return fmt.Errorf("the local branch %s has commits that %s lacks; push or remove them first", head.branch, upstream)
	}
	// Git refuses a branch that another worktree has checked out, before it
	// changes anything.
	if err := runGit(root, "worktree", "add", "-q", dir, head.branch); err != nil {
		return err
	}
	if err := runGit(dir, "merge", "-q", "--ff-only", tracking); err != nil {
		return err
	}
	return runGit(dir, "branch", "-q", "--set-upstream-to="+upstream)
}

// runGit runs git in dir, and returns an error that quotes git's output.
func runGit(dir string, args ...string) error {
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
