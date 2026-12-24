package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

const resumeSynopsis = "bot-sessions resume N"

func newResumeCmd(e *env) *cobra.Command {
	const summary = "continue issue N's latest session and its conversation"
	return &cobra.Command{
		Use:   strings.TrimPrefix(resumeSynopsis, "bot-sessions "),
		Short: summary,
		Long: summary + `

The session opens in its mode, agent, model and effort, in the worktree folder that it used, with Remote Control under its original name. It works after bot-sessions end N, which removed the worktree, and after a session that ended without bot-sessions, such as on a restart of your machine. When the worktree is gone, resume adds it again: on the session's branch, from the local branch or the upstream remote's branch, when that branch's history holds the session's last commit, or detached at that commit for a session without a branch. resume refuses an issue whose session runs, and an issue that never had a session.`,
		Annotations: toolsAnnotation("git", "tmux"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			n, err := strconv.Atoi(strings.TrimPrefix(strings.Join(args, " "), "#"))
			if len(args) != 1 || err != nil || n < 1 {
				fmt.Fprintln(stderr, "usage: "+resumeSynopsis)
				return 2
			}
			if err := e.resume(n, stdout); err != nil {
				fmt.Fprintf(stderr, "bot-sessions resume: %v\n", err)
				return 1
			}
			return 0
		}),
	}
}

// resume opens issue n's latest session again, in its recorded worktree,
// mode and agent, and continues its conversation.
func (e *env) resume(n int, stdout io.Writer) error {
	root, err := e.startRoot()
	if err != nil {
		return err
	}
	conversations, err := e.loadConversations()
	if err != nil {
		return err
	}
	c, ok := conversations[n]
	if !ok || c.ID == "" {
		return fmt.Errorf("#%d has no recorded session to resume", n)
	}
	records, err := e.loadSessions()
	if err != nil {
		return err
	}
	replace := false
	for _, r := range records {
		if r.Issue != n || !r.HasIssue() || !r.Known() {
			continue
		}
		if err := e.checkStarted(r); err != nil {
			return err
		}
		if r.Closing() {
			return fmt.Errorf("another process is closing #%d's session in %s", n, r.Worktree)
		}
		if e.sessionRunning(r) {
			return fmt.Errorf("#%d's %s session still runs in %s; attach with bot-sessions attach %d", n, r.Mode, r.Worktree, n)
		}
		// A record of a session that stopped stays until a new session
		// takes its worktree.
		replace = replace || e.samePath(r.Worktree, c.Worktree)
	}
	if err := e.requireAgents(recordedAgent(c.Agent)); err != nil {
		return err
	}
	if err := e.addResumeWorktree(root, n, c); err != nil {
		return err
	}
	self, err := e.selfPath()
	if err != nil {
		return err
	}
	s := opening{
		Session:  &session.Session{Agent: c.Agent, Model: c.Model, Effort: c.Effort, Issue: n, Mode: c.Mode, Worktree: c.Worktree},
		existing: true,
		replace:  replace,
		resume:   c.ID,
		chosen:   &choice{Agent: recordedAgent(c.Agent), Model: c.Model, Effort: c.Effort},
	}
	return e.launch(root, self, "", []opening{s}, stdout)
}

// addResumeWorktree makes sure that c's worktree is one that git lists. A
// missing worktree is added again on c's branch, when the local branch or
// the upstream remote's branch holds c's commit, or detached at c's commit
// for a session without a branch. A branch that only matches by name never
// counts, because its history lacks the session's work.
func (e *env) addResumeWorktree(root string, n int, c conversation) error {
	if _, err := os.Stat(c.Worktree); err == nil {
		// Git in an unlisted folder acts on the main checkout.
		registered, err := e.worktreeRegistered(root, c.Worktree)
		if err != nil {
			return err
		}
		if !registered {
			return fmt.Errorf("git doesn't list #%d's folder %s as a worktree; move or remove it, then run %s", n, c.Worktree, e.selfCommand("resume", strconv.Itoa(n)))
		}
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if c.Commit == "" {
		return fmt.Errorf("#%d's worktree %s is missing, and bot-sessions saved no commit for it", n, c.Worktree)
	}
	holds := func(ref string) bool {
		return e.git.Cmd(root, "merge-base", "--is-ancestor", c.Commit, ref).Run() == nil
	}
	var add []string
	switch {
	case c.Branch == "":
		if e.git.Cmd(root, "cat-file", "-e", c.Commit+"^{commit}").Run() != nil {
			return fmt.Errorf("#%d's commit %s is missing from the repository", n, c.Commit)
		}
		add = []string{"--detach", c.Worktree, c.Commit}
	case holds("refs/heads/" + c.Branch):
		add = []string{c.Worktree, c.Branch}
	default:
		remote := e.upstreamRemote(root)
		ref := "refs/remotes/" + remote + "/" + c.Branch
		// A failed fetch leaves the branch to the check that follows.
		_ = e.git.Cmd(root, "fetch", "-q", remote).Run()
		if !holds(ref) {
			return fmt.Errorf("#%d's branch %s with commit %s is gone locally and on %s", n, c.Branch, c.Commit, remote)
		}
		// git worktree add -b refuses a branch that exists.
		if e.git.Cmd(root, "rev-parse", "--verify", "-q", "refs/heads/"+c.Branch).Run() == nil {
			return fmt.Errorf("#%d's local branch %s lacks commit %s, which %s/%s holds; delete or reset the local branch, then run %s", n, c.Branch, c.Commit, remote, c.Branch, e.selfCommand("resume", strconv.Itoa(n)))
		}
		add = []string{"-b", c.Branch, c.Worktree, remote + "/" + c.Branch}
	}
	// The worktree is added under the lock, so a start for the same issue
	// finds it.
	return e.updateSessions(func(r []session.Session) ([]session.Session, error) {
		if out, err := e.git.Cmd(root, append([]string{"worktree", "add", "-q"}, add...)...).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("git worktree add %s: %v: %s", c.Worktree, err, strings.TrimSpace(string(out)))
		}
		return r, nil
	})
}
