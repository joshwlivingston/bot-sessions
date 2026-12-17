package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/changelog"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/release"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

func newReleaseCmd(e *env) *cobra.Command {
	var notes bool
	const summary = "cut, tag and push a release, one stage each run"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(releaseSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + releaseHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev", "claude", "wt", "tmux"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runRelease(notes, args, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVar(&notes, "notes", false, "print TAG's section of CHANGELOG.md in this folder")
	return cmd
}

const releaseSynopsis = "bot-sessions release [--notes] TAG"

const releaseUsage = "usage: " + releaseSynopsis

const releaseHelp = "TAG has the form v<major>.<minor>.<patch>[-alpha|-beta|-rc]. Each run reads the release's state on GitHub and in Git, and does the next stage. Without a release pull request, release checks CI on main's head, cuts TAG's section of CHANGELOG.md on chore/release-TAG in a new worktree, commits it, and opens a release session. The session rewrites the section, pushes the branch and opens the pull request. While the pull request is open and contains main's head, release prints the pull request. When main moved, release closes the release session and cuts the section again from main. After the pull request merges, release checks CI on the merge commit, tags it, pushes the tag to the upstream remote, and closes the release session. A commit passes CI when a workflow run that a push started succeeded, and every other such run succeeded, was skipped or was neutral."

func (e *env) runRelease(notes bool, args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, releaseUsage)
		return 2
	}
	tag := args[0]
	if _, ok := release.Parse(tag); !ok {
		fmt.Fprintf(stderr, "bot-sessions release: %s lacks the form v<major>.<minor>.<patch>[-alpha|-beta|-rc]\n%s\n", tag, releaseUsage)
		return 2
	}
	if notes {
		body, err := changelog.Notes(e.dir, tag)
		if err != nil {
			fmt.Fprintf(stderr, "bot-sessions release: %v\n", err)
			return 1
		}
		fmt.Fprint(stdout, body)
		return 0
	}
	// Inside a session, end would hand the command to that session's tab
	// instead of closing the release session.
	if os.Getenv(worktreeEnv) != "" {
		fmt.Fprintln(stderr, "bot-sessions release: run it in a terminal outside the sessions that bot-sessions opens")
		return 1
	}
	if !e.preflight("release", stderr) {
		return 1
	}
	if err := e.releaseStage(tag, stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions release: %v\n", err)
		return 1
	}
	return 0
}

// releaseStage does the release's next stage.
func (e *env) releaseStage(tag string, stdout io.Writer) error {
	root, err := e.startRoot()
	if err != nil {
		return err
	}
	remote := e.upstreamRemote(root)
	base, err := e.freshBase(root, remote)
	if err != nil {
		return err
	}
	// cut finds the previous release by its tag.
	if out, err := e.git.Cmd(root, "fetch", "-q", "--tags", remote).CombinedOutput(); err != nil {
		return fmt.Errorf("git fetch --tags %s: %v: %s", remote, err, strings.TrimSpace(string(out)))
	}
	pushed, err := e.git.Output(root, "ls-remote", "--tags", remote, "refs/tags/"+tag)
	if err != nil {
		return fmt.Errorf("git ls-remote %s: %v", remote, err)
	}
	if pushed != "" {
		// A run that pushed the tag and failed to close the session leaves
		// the closing to this run.
		return errors.Join(fmt.Errorf("%s already exists on %s", tag, remote), e.endRelease(root, tag, stdout))
	}
	branch := session.ReleaseBranch(tag)
	prs, err := e.fetchReleasePRs(e, root, remote, branch)
	if err != nil {
		return err
	}
	if i := slices.IndexFunc(prs, func(p gh.HeadPR) bool { return p.State == "MERGED" }); i >= 0 {
		return e.tagRelease(root, remote, tag, prs[i].MergeCommit, stdout)
	}
	records, err := e.loadSessions()
	if err != nil {
		return err
	}
	dir := session.ReleaseDir(root, tag)
	failure := ""
	i := slices.IndexFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, dir) })
	recorded := i >= 0
	if recorded {
		failure = records[i].Error
	}
	if i := slices.IndexFunc(prs, func(p gh.HeadPR) bool { return p.State == "OPEN" }); i >= 0 {
		pr := prs[i]
		current, err := e.containsCommit(root, remote, pr, base)
		if err != nil {
			return err
		}
		if current {
			fmt.Fprintf(stdout, "the release pull request #%d is open and contains %s's head: %s\n", pr.Number, remote, pr.URL)
			fmt.Fprintf(stdout, "after it merges, run: %s\n", e.selfCommand("release", tag))
			return nil
		}
		fmt.Fprintf(stdout, "%s moved after the release pull request #%d; cutting %s again\n", remote, pr.Number, tag)
	} else if failure != "" {
		fmt.Fprintf(stdout, "the release session for %s failed to start: %s; cutting %s again\n", tag, failure, tag)
	} else if _, statErr := os.Stat(dir); recorded || statErr == nil {
		fmt.Fprintf(stdout, "the release session for %s works in %s, and has yet to open the pull request\n", tag, dir)
		return nil
	}
	if err := e.ciCheck(root, remote, base); err != nil {
		return err
	}
	// A session that failed to start never worked in its worktree, which
	// holds only the cut.
	// The record goes last, so a failed removal leaves the failure for the
	// next run.
	if failure != "" {
		if out, err := e.git.Cmd(root, "worktree", "remove", "--force", dir).CombinedOutput(); err != nil {
			return fmt.Errorf("git worktree remove %s: %v: %s", dir, err, strings.TrimSpace(string(out)))
		}
		if err := e.dropRecord(dir); err != nil {
			return err
		}
	}
	if err := e.endRelease(root, tag, stdout); err != nil {
		return err
	}
	return e.cutRelease(root, remote, tag, base, stdout)
}

// endRelease closes tag's release session and removes its worktree, when a
// session is recorded there.
func (e *env) endRelease(root, tag string, stdout io.Writer) error {
	records, err := e.loadSessions()
	if err != nil {
		return err
	}
	dir := session.ReleaseDir(root, tag)
	if !slices.ContainsFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, dir) }) {
		return nil
	}
	return e.end([]endTarget{{label: filepath.Base(dir)}}, stdout)
}

// containsCommit reports whether pull request pr's head contains commit. It
// fetches the head from the pull request's ref when the clone lacks it.
func (e *env) containsCommit(root, remote string, pr gh.HeadPR, commit string) (bool, error) {
	if e.git.Cmd(root, "cat-file", "-e", pr.HeadSHA+"^{commit}").Run() != nil {
		ref := fmt.Sprintf("refs/pull/%d/head", pr.Number)
		if out, err := e.git.Cmd(root, "fetch", "-q", remote, ref).CombinedOutput(); err != nil {
			return false, fmt.Errorf("git fetch %s %s: %v: %s", remote, ref, err, strings.TrimSpace(string(out)))
		}
	}
	err := e.git.Cmd(root, "merge-base", "--is-ancestor", commit, pr.HeadSHA).Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return false, nil
	}
	return false, fmt.Errorf("git merge-base --is-ancestor %s %s: %v", shortSHA(commit), shortSHA(pr.HeadSHA), err)
}

// cutRelease creates the release's worktree on its branch at base, cuts and
// commits tag's section, and opens the release session. A failed cut
// removes the worktree and the branch.
func (e *env) cutRelease(root, remote, tag, base string, stdout io.Writer) (err error) {
	if err := e.ensureIgnored(root, session.WorktreesFolder, stdout); err != nil {
		return err
	}
	self, err := e.selfPath()
	if err != nil {
		return err
	}
	host, repo, err := e.ghRepo(e, root, remote)
	if err != nil {
		return err
	}
	prompts, err := e.sessionsDir(e)
	if err != nil {
		return err
	}
	prompts = filepath.Join(prompts, draftsFolder)
	if err := os.MkdirAll(prompts, 0o755); err != nil {
		return err
	}
	s := session.NewRelease(root, tag)
	branch := session.ReleaseBranch(tag)
	if out, err := e.git.Cmd(root, "worktree", "add", "-q", "-B", branch, s.Worktree, base).CombinedOutput(); err != nil {
		return fmt.Errorf("git worktree add %s: %v: %s", s.Worktree, err, strings.TrimSpace(string(out)))
	}
	launched := false
	defer func() {
		if err == nil || launched {
			return
		}
		if out, rerr := e.git.Cmd(root, "worktree", "remove", "--force", s.Worktree).CombinedOutput(); rerr != nil {
			err = errors.Join(err, fmt.Errorf("git worktree remove %s: %v: %s", s.Worktree, rerr, strings.TrimSpace(string(out))))
			return
		}
		if out, rerr := e.git.Cmd(root, "branch", "-D", branch).CombinedOutput(); rerr != nil {
			err = errors.Join(err, fmt.Errorf("git branch -D %s: %v: %s", branch, rerr, strings.TrimSpace(string(out))))
		}
	}()
	fetch := func(prs []int) (string, []gh.ClosedIssue, error) { return e.closingIssues(e, root, remote, prs) }
	if err := changelog.Cut(s.Worktree, fetch, tag); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"add", changelog.Path},
		{"commit", "-q", "-m", "chore: cut the " + tag + " section in " + changelog.Path},
	} {
		if out, err := e.git.Cmd(s.Worktree, args...).CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(string(out)))
		}
	}
	// gh's --repo takes OWNER/NAME on github.com.
	if host == "github.com" {
		repo = strings.TrimPrefix(repo, host+"/")
	}
	promptFile := filepath.Join(prompts, filepath.Base(s.Worktree)+".md")
	prompt := session.Release{Session: s}.TagPrompt(root, remote, repo)
	if err := os.WriteFile(promptFile, []byte(prompt), 0o644); err != nil {
		return err
	}
	// launch keeps an existing worktree when the tab fails to open, so the
	// deferred cleanup removes it. A tab that opened keeps its record, and
	// its worktree stays with it.
	err = e.launch(root, self, base, []opening{{Session: s, promptFile: promptFile, existing: true}}, stdout)
	if err != nil {
		records, lerr := e.loadSessions()
		launched = lerr != nil || slices.ContainsFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, s.Worktree) })
	}
	return err
}

// tagRelease tags commit sha as tag after its CI passed, pushes the tag to
// remote, and closes the release session.
func (e *env) tagRelease(root, remote, tag, sha string, stdout io.Writer) error {
	if sha == "" {
		return fmt.Errorf("GitHub names no merge commit for the merged release pull request of %s", tag)
	}
	if err := e.ciCheck(root, remote, sha); err != nil {
		return err
	}
	if local, err := e.git.Output(root, "rev-parse", "-q", "--verify", "refs/tags/"+tag+"^{commit}"); err == nil {
		if local != sha {
			return fmt.Errorf("the local tag %s points at %s instead of the merge commit %s; delete it with git tag -d %s", tag, shortSHA(local), shortSHA(sha), tag)
		}
	} else if out, err := e.git.Cmd(root, "tag", tag, sha).CombinedOutput(); err != nil {
		return fmt.Errorf("git tag %s: %v: %s", tag, err, strings.TrimSpace(string(out)))
	}
	if out, err := e.git.Cmd(root, "push", "-q", remote, "refs/tags/"+tag).CombinedOutput(); err != nil {
		return fmt.Errorf("git push %s %s: %v: %s", remote, tag, err, strings.TrimSpace(string(out)))
	}
	fmt.Fprintf(stdout, "tagged %s at %s and pushed it to %s\n", tag, shortSHA(sha), remote)
	return e.endRelease(root, tag, stdout)
}

// defaultFetchReleasePRs lists the pull requests in remote's repository
// whose head is branch in that same repository.
func defaultFetchReleasePRs(e *env, root, remote, branch string) ([]gh.HeadPR, error) {
	_, repo, err := e.ghRepo(e, root, remote)
	if err != nil {
		return nil, err
	}
	_, nwo, err := e.remoteGitHubRepo(root, remote)
	if err != nil {
		return nil, err
	}
	owner, _, _ := strings.Cut(nwo, "/")
	return e.gh.HeadPRs(root, repo, branch, owner)
}

// defaultClosingIssues asks GitHub for remote's repository's URL and the
// issues that the pull requests prs close.
func defaultClosingIssues(e *env, root, remote string, prs []int) (string, []gh.ClosedIssue, error) {
	host, repo, err := e.ghRepo(e, root, remote)
	if err != nil {
		return "", nil, err
	}
	return e.gh.ClosingIssues(host, repo, prs)
}

// defaultFetchCommitRuns lists the workflow runs that a push of commit sha
// started in remote's repository.
func defaultFetchCommitRuns(e *env, root, remote, sha string) ([]gh.Run, error) {
	_, repo, err := e.ghRepo(e, root, remote)
	if err != nil {
		return nil, err
	}
	return e.gh.CommitRuns(root, repo, sha)
}

// ciCheck fails unless a workflow run that a push of commit sha started
// succeeded, and every other such run succeeded, was skipped or was neutral.
// It reads no workflow name, so it works in any repository.
func (e *env) ciCheck(root, remote, sha string) error {
	runs, err := e.fetchCommitRuns(e, root, remote, sha)
	if err != nil {
		return fmt.Errorf("listing the CI runs of commit %s: %w", shortSHA(sha), err)
	}
	return ciRefusal(sha, runs)
}

// ciRefusal is the error for commit sha's runs, or nil when they passed.
func ciRefusal(sha string, runs []gh.Run) error {
	if len(runs) == 0 {
		return fmt.Errorf("commit %s lacks CI runs from a push; a release waits until one passes", shortSHA(sha))
	}
	var lines []string
	passed := false
	for _, r := range runs {
		state := r.Status
		if r.Status == "completed" {
			switch r.Conclusion {
			case "success":
				passed = true
				continue
			case "skipped", "neutral":
				continue
			}
			state = r.Conclusion
		}
		lines = append(lines, fmt.Sprintf("  %s run %d is %s: %s", r.Workflow, r.ID, state, r.URL))
	}
	if len(lines) == 0 && !passed {
		return fmt.Errorf("commit %s lacks a CI run that succeeded; each of its runs was skipped or neutral", shortSHA(sha))
	}
	if len(lines) == 0 {
		return nil
	}
	return fmt.Errorf("commit %s has CI runs that failed or are still running:\n%s", shortSHA(sha), strings.Join(lines, "\n"))
}

// shortSHA is sha's first seven characters.
func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
