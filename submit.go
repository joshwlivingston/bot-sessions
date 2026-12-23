package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/prdraft"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

func newSubmitCmd(e *env) *cobra.Command {
	var all bool
	var kinds kindFlags
	const summary = "push each issue's branch, and open or update its pull request from the session's draft"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(submitSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + selectionHelp + " " + prClosesHelp + " " + submitHelp,
		Annotations: toolsAnnotation("git", "gh"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runSubmit(all, kinds, args, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "submit every issue whose recorded build or review session has a draft")
	addKindFlags(cmd.Flags(), &kinds)
	return cmd
}

const submitSynopsis = "bot-sessions submit (--all | N...)"

const submitUsage = "usage: " + submitSynopsis

// submitHelp explains the draft and what submit does with it.
const submitHelp = "The draft is plans/N.pr.md in the main worktree, which issue N's build session writes and its review session updates: the pull request's title on the first line, a blank line, then its body. Running submit approves the draft. A new build session deletes the draft that an earlier session wrote. submit pushes the branch in issue N's worktree to the push remote. When the branch lacks an open pull request, submit opens one against the base branch. Otherwise it sets the pull request's title and body from the draft. --all names each issue whose recorded build or review session has a draft. An error with one issue leaves the other issues to submit."

func (e *env) runSubmit(all bool, kinds kindFlags, args []string, stdout, stderr io.Writer) int {
	sel, code, ok := e.selectIssues(actionSelector("submit", kinds), all, args, stdout, stderr)
	if !ok {
		return code
	}
	if len(sel.issues) == 0 {
		// resolvePRs has printed each pull request that lacks a closing issue.
		fmt.Fprintln(stderr, "bot-sessions submit: found no issue to submit")
		return 1
	}
	root, err := e.startRoot()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions submit: %v\n", err)
		return 1
	}
	code = 0
	for _, n := range sel.issues {
		if err := e.submit(root, n, stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "bot-sessions submit: %v\n", err)
			code = 1
		}
	}
	return code
}

// submitCandidates lists each recorded build or review session's issue
// whose pull request draft exists.
func submitCandidates(e *env) ([]candidate, error) {
	root, err := e.startRoot()
	if err != nil {
		return nil, err
	}
	return recordCandidates(e, func(r session.Session) bool {
		if r.Mode != "build" && r.Mode != "review" {
			return false
		}
		_, err := os.Stat(filepath.Join(root, filepath.FromSlash(prDraftFile(r.Issue))))
		return err == nil
	})
}

// removePRDraft deletes issue n's pull request draft in root. A new build
// session writes its own draft. A draft left by an earlier review session
// would let submit --all push the unfinished branch with an old title and
// body.
func removePRDraft(root string, n int) error {
	err := os.Remove(filepath.Join(root, filepath.FromSlash(prDraftFile(n))))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// submitDir is issue n's worktree, or else the worktree of the issue's
// recorded build or review session. A review session works in the
// worktree of another issue when that worktree has the pull request's
// branch.
func (e *env) submitDir(root string, n int) (string, error) {
	dir := session.IssueDir(root, n)
	if _, err := os.Lstat(dir); err == nil {
		return dir, nil
	}
	records, err := e.loadSessions()
	if err != nil {
		return "", err
	}
	for _, r := range records {
		if r.Issue != n || (r.Mode != "build" && r.Mode != "review") {
			continue
		}
		if _, err := os.Lstat(r.Worktree); err == nil {
			return r.Worktree, nil
		}
	}
	return "", fmt.Errorf("#%d has no worktree: %s is missing", n, dir)
}

// submit pushes issue n's branch, and opens or updates its pull request
// from the draft that its build or review session wrote.
func (e *env) submit(root string, n int, stdout, stderr io.Writer) error {
	data, err := e.checkedFile(filepath.Join(root, filepath.FromSlash(prDraftFile(n))))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("#%d has no pull request draft: %s is missing", n, prDraftFile(n))
	}
	if err != nil {
		return fmt.Errorf("#%d: %v", n, err)
	}
	title, body, err := prdraft.Parse(data)
	if err != nil {
		return fmt.Errorf("#%d: %s: %v", n, prDraftFile(n), err)
	}
	dir, err := e.submitDir(root, n)
	if err != nil {
		return err
	}
	// Git in an unlisted folder acts on the main checkout.
	registered, err := e.worktreeRegistered(root, dir)
	if err != nil {
		return err
	}
	if !registered {
		return fmt.Errorf("%s exists, but git doesn't list it as a worktree; remove it or run %s", dir, e.selfCommand("prune"))
	}
	branch, err := e.git.Output(dir, "symbolic-ref", "-q", "--short", "HEAD")
	if err != nil {
		return fmt.Errorf("#%d has no branch: %s is detached", n, dir)
	}
	if branch == e.defaultBranch(root) {
		return fmt.Errorf("#%d's worktree %s is on the base branch %s", n, dir, branch)
	}
	pushRemote, pushRepo, err := e.pushRepository(e, root)
	if err != nil {
		return err
	}
	// The check runs before the push, so a failed check leaves the remote as
	// it is.
	remote := e.upstreamRemote(root)
	if err := e.checkCopy(e, root, remote); err != nil {
		return fmt.Errorf("#%d: %v", n, err)
	}
	pushed, err := e.pushBranch(dir, pushRemote, branch, stderr)
	if err != nil {
		return fmt.Errorf("#%d: %v", n, err)
	}
	if pushed {
		fmt.Fprintf(stdout, "pushed %s to %s for #%d\n", branch, pushRemote, n)
	}
	prs, err := e.listBranchPRs(e, root, remote, branch)
	if err != nil {
		return fmt.Errorf("#%d: %v", n, err)
	}
	switch len(prs) {
	case 0:
		owner, _, _ := strings.Cut(pushRepo, "/")
		pr, err := e.createPR(e, root, remote, e.defaultBranch(root), owner+":"+branch, title, body)
		if err != nil {
			// GitHub can create the pull request and still report an error,
			// so the copy reads the branch's pull requests from GitHub.
			touched := []int{n}
			head, herr := e.fetchHeadPRs(e, root, remote, branch, owner)
			for _, p := range head {
				touched = append(touched, p.Number)
			}
			e.afterWrite(stderr, "submit", root, []copyTarget{{numbers: touched}})
			if herr != nil {
				fmt.Fprintf(stderr, "bot-sessions submit: warning: reading %s's pull requests from GitHub: %v\n", branch, herr)
			}
			return fmt.Errorf("#%d: %v", n, err)
		}
		e.afterWrite(stderr, "submit", root, []copyTarget{{numbers: []int{n, pr}}})
		fmt.Fprintf(stdout, "opened PR #%d for #%d from %s\n", pr, n, branch)
	case 1:
		pr := prs[0]
		defer e.afterWrite(stderr, "submit", root, []copyTarget{{numbers: append([]int{n, pr.Number}, pr.Issues...)}})
		switch {
		case prdraft.Normalize(pr.Title) != title || prdraft.Normalize(pr.Body) != body:
			if err := e.editPR(e, root, remote, pr.Number, title, body); err != nil {
				return fmt.Errorf("#%d: %v", n, err)
			}
			fmt.Fprintf(stdout, "updated PR #%d's title and body for #%d from %s\n", pr.Number, n, branch)
		case pushed:
			fmt.Fprintf(stdout, "PR #%d for #%d keeps its title and body\n", pr.Number, n)
		default:
			fmt.Fprintf(stdout, "PR #%d for #%d is up to date with %s\n", pr.Number, n, branch)
		}
	default:
		numbers := make([]int, len(prs))
		for i, p := range prs {
			numbers[i] = p.Number
		}
		return fmt.Errorf("#%d's branch %s has several open pull requests: %s", n, branch, refs(numbers))
	}
	return nil
}

// pushBranch pushes branch from dir to remote and sets it as the branch's
// upstream. pushed is false when the remote already had the branch's
// commit. git's stderr goes to stderr, so that a credential prompt reaches
// the person who runs submit.
func (e *env) pushBranch(dir, remote, branch string, stderr io.Writer) (pushed bool, err error) {
	cmd := e.git.Cmd(dir, "push", "--porcelain", "-u", remote, branch)
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("git push %s %s: %v", remote, branch, err)
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
		// Each ref line starts with a flag and a tab, and = means the ref
		// was already up to date.
		if len(line) > 1 && line[1] == '\t' && line[0] != '=' {
			return true, nil
		}
	}
	return false, nil
}

var createdPR = regexp.MustCompile(`/pull/(\d+)\s*$`)

// defaultCreatePR opens a pull request in the upstream remote's
// repository, from head, as OWNER:BRANCH, into base. It returns the pull
// request's number.
func defaultCreatePR(e *env, root, remote, base, head, title, body string) (int, error) {
	_, repo, err := e.ghRepo(e, root, remote)
	if err != nil {
		return 0, err
	}
	bodyFile, cleanup, err := writeBodyFile(body)
	if err != nil {
		return 0, err
	}
	defer cleanup()
	out, err := e.gh.Output(root, []string{"GH_REPO=" + repo}, "pr", "create", "--base", base, "--head", head, "--title", title, "--body-file", bodyFile)
	if err != nil {
		return 0, ghError("gh pr create", err)
	}
	m := createdPR.FindStringSubmatch(strings.TrimSpace(string(out)))
	if m == nil {
		return 0, fmt.Errorf("gh pr create printed no pull request URL: %s", strings.TrimSpace(string(out)))
	}
	return strconv.Atoi(m[1])
}

// defaultEditPR sets pull request pr's title and body in the upstream
// remote's repository.
func defaultEditPR(e *env, root, remote string, pr int, title, body string) error {
	_, repo, err := e.ghRepo(e, root, remote)
	if err != nil {
		return err
	}
	bodyFile, cleanup, err := writeBodyFile(body)
	if err != nil {
		return err
	}
	defer cleanup()
	if _, err := e.gh.Output(root, []string{"GH_REPO=" + repo}, "pr", "edit", strconv.Itoa(pr), "--title", title, "--body-file", bodyFile); err != nil {
		return ghError("gh pr edit", err)
	}
	return nil
}

// defaultFetchHeadPRs asks GitHub for the pull requests in the remote's
// repository whose head is branch in a repository that headOwner owns.
func defaultFetchHeadPRs(e *env, root, remote, branch, headOwner string) ([]gh.HeadPR, error) {
	_, repo, err := e.ghRepo(e, root, remote)
	if err != nil {
		return nil, err
	}
	return e.gh.HeadPRs(root, repo, branch, headOwner)
}

// ghError names the gh command that failed, except when gh is missing,
// whose error already says so.
func ghError(command string, err error) error {
	if errors.Is(err, gh.ErrNotInstalled) {
		return err
	}
	return fmt.Errorf("%s: %v", command, err)
}

// writeBodyFile writes body to a temporary file, because a body passed as
// an argument can exceed the command line's length on Windows.
func writeBodyFile(body string) (path string, cleanup func(), err error) {
	f, err := os.CreateTemp("", "bot-sessions-pr-*.md")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() { os.Remove(f.Name()) }
	if _, err := f.WriteString(body); err != nil {
		f.Close()
		cleanup()
		return "", nil, err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", nil, err
	}
	return f.Name(), cleanup, nil
}
