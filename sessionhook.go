package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
	"github.com/joshwlivingston/bot-sessions/internal/roborev"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

func newSessionHookCmd(e *env) *cobra.Command {
	var fromCodex bool
	var worktree string
	cmd := &cobra.Command{
		Use:    "session-hook",
		Short:  "record whether a session is ready for the next step",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: runE(func(_ []string, stdout, stderr io.Writer) int {
			return e.runSessionHook(fromCodex, worktree, stdout, stderr)
		}),
		Annotations: withoutApproval(nil),
	}
	cmd.Flags().BoolVar(&fromCodex, "codex", false, "read a Codex turn in the wrapper's worktree")
	// A hook in Codex's shared server runs with the server's environment,
	// which lacks the session's worktree variable.
	cmd.Flags().StringVar(&worktree, "worktree", "", "read a Codex turn in this worktree")
	_ = cmd.Flags().MarkHidden("worktree")
	return cmd
}

// runSessionHook marks the session in the hook's folder ready when a turn
// ends with the step's work done, and unready when the maintainer sends a
// message. A turn whose last message shows a hand-off command that
// bot-sessions lacks a record of keeps going once. Any failure leaves the
// record as it is and exits 0, so a broken hook never traps a session.
// worktree, when set, names a Codex session's worktree.
func (e *env) runSessionHook(fromCodex bool, worktree string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "bot-sessions session-hook: %v\n", err)
		return 0
	}
	if fromCodex && worktree != "" {
		if err := os.Setenv(worktreeEnv, worktree); err != nil {
			return fail(err)
		}
	}
	ev, err := e.hookAgent(fromCodex).ReadTurnEvent(e.stdin)
	if errors.Is(err, agent.ErrNoWorktree) {
		return fail(err)
	}
	if err != nil {
		return fail(fmt.Errorf("reading the hook input: %v", err))
	}
	var change func(*session.Session)
	switch {
	case ev.Prompt():
		at := e.now()
		change = func(r *session.Session) { r.Prompt(at) }
	case ev.Stop():
		records, err := e.loadSessions()
		if err != nil {
			return fail(err)
		}
		i := e.recordIndex(records, ev.Cwd)
		if i < 0 {
			return 0
		}
		rec := records[i]
		if fromCodex && ev.SessionID != "" {
			if err := e.nameCodexThread(rec, ev.SessionID); err != nil {
				fmt.Fprintf(stderr, "bot-sessions session-hook: renaming the Codex thread: %v\n", err)
			}
		}
		checks := &stepChecks{e: e}
		done := turnEndsDone(ev.LastMessage)
		// A review question needs a maintainer reply before work can resume.
		if fromCodex && (done || strings.TrimSpace(ev.LastMessage) == "") && (rec.Mode == "build" || rec.Mode == "review") {
			if reason := checks.reviewReason(rec.Worktree, rec.Mode == "review", ev.LastMessage, stderr); reason != "" {
				agent.BlockStop(stdout, reason)
				return 0
			}
		}
		// A Codex session can show a hand-off command without running it. A
		// question asks the maintainer first, so the turn ends.
		var blocks []string
		if done {
			blocks = handOffBlocks(ev.LastMessage)
		}
		if len(blocks) > 0 {
			remind := false
			if _, err := e.updateRecord(ev.Cwd, func(r *session.Session) { remind = r.RemindHandOff() }); err != nil {
				return fail(err)
			}
			if remind {
				agent.BlockStop(stdout, handOffReason(blocks))
				return 0
			}
		}
		ready := done && checks.done(rec, stderr)
		change = func(r *session.Session) { r.EndTurn(ready) }
	default:
		return fail(fmt.Errorf("hook event %q is neither Stop nor UserPromptSubmit", ev.Event))
	}
	if _, err := e.updateRecord(ev.Cwd, change); err != nil {
		return fail(err)
	}
	return 0
}

// nameCodexThread gives rec's Codex thread the name of a Claude Code
// session for the same step. Codex names a thread after its first prompt,
// and refuses a new name until the first turn ends. Each turn sets the name
// again, so an automatic name from Codex never sticks.
func (e *env) nameCodexThread(rec session.Session, threadID string) error {
	st := rec.Step()
	if st == nil {
		return fmt.Errorf("mode %q lacks a step", rec.Mode)
	}
	worktrees, err := e.git.WorktreePaths(rec.Worktree)
	if err != nil {
		return err
	}
	return e.renameThread(rec.Worktree, threadID, st.Title(filepath.Base(filepath.FromSlash(worktrees[0]))))
}

// handOffBlocks returns each fenced code block in the turn's last message
// that shows a bot-sessions hand-off command, such as build or end.
func handOffBlocks(last string) []string {
	var blocks []string
	commands := approvalCommands()
	for _, block := range chatcheck.CodeBlocks(strings.ReplaceAll(last, "\r\n", "\n")) {
		if slices.ContainsFunc(strings.Split(block, "\n"), func(line string) bool {
			args, ok := botSessionsArgs(line)
			return ok && commands[approval.CommandName(args)].HandOff
		}) {
			blocks = append(blocks, block)
		}
	}
	return blocks
}

// botSessionsArgs returns the words after bot-sessions and its -C folders on
// line, and whether line names bot-sessions.
func botSessionsArgs(line string) ([]string, bool) {
	words := shellWords(line)
	for i, w := range words {
		if executableName(strings.TrimPrefix(w, "&")) != "bot-sessions" {
			continue
		}
		args := words[i+1:]
		for len(args) > 1 && args[0] == "-C" {
			args = args[2:]
		}
		return args, len(args) > 0
	}
	return nil, false
}

// shellWords splits line at blanks, and keeps the text between a pair of
// quotes in one word, such as a -C folder that holds a space.
func shellWords(line string) []string {
	var words []string
	var word strings.Builder
	var quote rune
	inWord := false
	for _, r := range line {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(r)
		case r == '"' || r == '\'':
			quote, inWord = r, true
		case r == ' ' || r == '\t':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if inWord {
		words = append(words, word.String())
	}
	return words
}

// handOffReason tells the agent to run the hand-off commands in blocks.
func handOffReason(blocks []string) string {
	var b strings.Builder
	b.WriteString("This turn's last message shows a bot-sessions command that hands the session to the next step, and bot-sessions lacks a record that the command ran:\n")
	for _, block := range blocks {
		fmt.Fprintf(&b, "\n```\n%s\n```\n", block)
	}
	b.WriteString("\nRun the command now, in this turn, with the run tool of the bot-sessions MCP server. When it already ran, or the maintainer denied it, end the turn again.")
	return b.String()
}

// defaultMergedPR reads from the local copy whether a merged pull request
// in the upstream remote's repository has the branch as its head.
func defaultMergedPR(e *env, dir, branch string) (bool, error) {
	return withCopy(e, dir, e.upstreamRemote(dir), func(db *ghcopy.DB, r ghcopy.Repo) (bool, error) {
		return db.MergedPR(r, branch)
	})
}

// turnEndsDone reports whether the turn's last message hands the session
// back without a question. A missing message counts as unknown, so the
// session stays unready.
func turnEndsDone(last string) bool {
	// Markdown and quotes can close a question, as in **Proceed?**.
	last = strings.TrimRight(strings.TrimSpace(last), "*_`)]\"'")
	return last != "" && !strings.HasSuffix(last, "?")
}

// stepDone reports whether rec's session finished its step's work. A
// failure counts as unfinished, and so does a mode that no step has.
func (e *env) stepDone(rec session.Session, stderr io.Writer) bool {
	return (&stepChecks{e: e}).done(rec, stderr)
}

func (c *stepChecks) done(rec session.Session, stderr io.Writer) bool {
	st := rec.Step()
	if st == nil {
		return false
	}
	done, err := st.Done(c)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions session-hook: %v\n", err)
		return false
	}
	return done
}

// stepChecks runs a step's checks with Git, roborev and gh. root and stdout
// serve SaveApproved.
type stepChecks struct {
	e      *env
	root   string
	stdout io.Writer
	// reviews holds the roborev jobs and skipped jobs that CommitsReviewed
	// read, so BranchReviewed reads them once.
	reviews *reviewState
}

type reviewState struct {
	dir     string
	jobs    []roborev.Job
	skipped map[int]bool
}

func (c *stepChecks) PlanChanged(dir string, n int, since time.Time) (bool, error) {
	worktrees, err := c.e.git.WorktreePaths(dir)
	if err != nil {
		return false, err
	}
	// build renames the approved draft to the plan file before it hands
	// off, so either file counts.
	for _, rel := range []string{draftFile(n), planFile(n)} {
		info, err := os.Stat(filepath.Join(filepath.FromSlash(worktrees[0]), filepath.FromSlash(rel)))
		// Some file systems keep whole seconds.
		if err == nil && !info.ModTime().Before(since.Truncate(time.Second)) {
			return true, nil
		}
	}
	return false, nil
}

func (c *stepChecks) Branch(dir string) string {
	branch, err := c.e.git.Output(dir, "symbolic-ref", "-q", "--short", "HEAD")
	if err != nil || branch == c.e.defaultBranch(dir) {
		return ""
	}
	return branch
}

func (c *stepChecks) loadReviews(dir string) (*reviewState, error) {
	if c.reviews != nil && c.reviews.dir == dir {
		return c.reviews, nil
	}
	jobs, err := c.e.listReviews(c.e, dir)
	if err != nil {
		return nil, fmt.Errorf("roborev list: %v", err)
	}
	skipped, err := c.e.skippedJobs(dir)
	if err != nil {
		return nil, fmt.Errorf("reading the skipped jobs: %v", err)
	}
	c.reviews = &reviewState{dir: dir, jobs: jobs, skipped: skipped}
	return c.reviews, nil
}

func (c *stepChecks) CommitsReviewed(dir string) (bool, error) {
	r, err := c.loadReviews(dir)
	if err != nil {
		return false, err
	}
	return len(r.jobs) > 0 && gateReason(r.jobs, r.skipped, time.Time{}, "") == "", nil
}

func (c *stepChecks) BranchReviewed(dir string) (bool, error) {
	r, err := c.loadReviews(dir)
	if err != nil {
		return false, err
	}
	reason, err := c.e.branchGate(dir, r.jobs, r.skipped, time.Time{}, "")
	return err == nil && reason == "", err
}

func (c *stepChecks) Merged(dir, branch string) (bool, error) {
	merged, err := c.e.mergedPR(c.e, dir, branch)
	if err != nil {
		return false, fmt.Errorf("reading %s's merged pull request from the local copy: %v", branch, err)
	}
	return merged, nil
}

func (c *stepChecks) SaveApproved(n int) error {
	if err := c.e.saveApproved(c.root, n, c.stdout); err != nil {
		return err
	}
	// saveApproved keeps the approval when it refuses to save the draft, and
	// a build session would start without the plan.
	if _, err := os.Stat(filepath.Join(c.root, filepath.FromSlash(approvalFile(n)))); err == nil {
		return fmt.Errorf("#%d's approved plan stays unsaved in %s", n, draftFile(n))
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	data, err := os.ReadFile(filepath.Join(c.root, filepath.FromSlash(planFile(n))))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := checkRendered(c.root, n, planFile(n), data); err != nil {
		return fmt.Errorf("#%d: %v", n, err)
	}
	return nil
}

func (c *stepChecks) HasBranch(dir string) (bool, error) {
	return c.e.hasBranch(dir)
}

func (c *stepChecks) IssueClosed(dir string, n int) (bool, error) {
	worktrees, err := c.e.git.WorktreePaths(dir)
	if err != nil {
		return false, err
	}
	root := filepath.FromSlash(worktrees[0])
	states, err := c.e.fetchIssueStates(c.e, root, c.e.upstreamRemote(root), []int{n})
	if err != nil {
		return false, fmt.Errorf("reading #%d's state: %v", n, err)
	}
	return states[n] == "CLOSED", nil
}
