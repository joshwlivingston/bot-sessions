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
const reviewNumbersHelp = "N is an issue number or a pull request number. A pull request number names the issues in this repository that the pull request closes, and the review checks the branch against each of them. An issue number names the issue and its open pull request, when it has one."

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
	if _, err := os.Lstat(dir); err == nil {
		if err := prepareWorktree(root, issue, dir, stdout); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	} else if err := restoreWorktree(root, remote, issue, pr, dir); err != nil {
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
		return 0, 0, fmt.Errorf("PR #%d closes no issue in this repository", n)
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

// prepareWorktree checks the issue's existing worktree. It hands over a
// running execute session there, and drops the record of a session that
// ended.
func prepareWorktree(root string, issue int, dir string, stdout io.Writer) error {
	if _, err := gitOutput(dir, "symbolic-ref", "-q", "HEAD"); err != nil {
		return fmt.Errorf("#%d has no branch: %s is detached", issue, dir)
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
		case r.Mode != "execute":
			return fmt.Errorf("#%d has a running %s session in %s; end it first", issue, r.Mode, dir)
		default:
			if err := checkOutsideHandOver(r); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "ending the execute session for #%d and keeping %s\n", issue, dir)
			if err := handOver(r); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkOutsideHandOver refuses to end a session that review runs inside,
// because ending the session would end review too.
func checkOutsideHandOver(r sessionRecord) error {
	wd := callerDir
	if wd == "" {
		var err error
		if wd, err = os.Getwd(); err != nil {
			return err
		}
	}
	if within(r.Worktree, wd) {
		return fmt.Errorf("run bot-sessions review outside %s, because reviewing #%d ends the execute session there", r.Worktree, r.Issue)
	}
	return nil
}

// restoreWorktree creates the issue's worktree on the head branch of pull
// request pr, fetched from the push remote.
func restoreWorktree(root, remote string, issue, pr int, dir string) error {
	if pr == 0 {
		return fmt.Errorf("#%d has no branch: %s is missing, and no open pull request closes the issue", issue, dir)
	}
	head, err := fetchPRHead(root, remote, pr)
	if err != nil {
		return err
	}
	push, pushRepo, err := pushRepository(root)
	if err != nil {
		return err
	}
	if !strings.EqualFold(head.repo, pushRepo) {
		return fmt.Errorf("PR #%d's branch is in %s, and the push remote %s is %s", pr, head.repo, push, pushRepo)
	}
	if out, err := exec.Command("git", "-C", root, "fetch", "-q", push, head.branch).CombinedOutput(); err != nil {
		return fmt.Errorf("git fetch %s %s: %v: %s", push, head.branch, err, strings.TrimSpace(string(out)))
	}
	if err := ensureIgnored(root, worktreesFolder, io.Discard); err != nil {
		return err
	}
	args := []string{"-C", root, "worktree", "add", "-q", dir, head.branch}
	if _, err := gitOutput(root, "rev-parse", "--verify", "-q", "refs/heads/"+head.branch); err != nil {
		args = []string{"-C", root, "worktree", "add", "-q", "--track", "-b", head.branch, dir, push + "/" + head.branch}
	}
	if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("git worktree add %s: %v: %s", dir, err, strings.TrimSpace(string(out)))
	}
	return nil
}
