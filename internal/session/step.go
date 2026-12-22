package session

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

// ModeEnv names the environment variable that holds the session's mode.
// The session wrapper sets it on Claude Code, and the approval hook reads it. Hooks
// inherit Claude Code's environment, which the agent's shell can't change.
const ModeEnv = runner.ModeEnv

// WorktreesFolder holds one worktree per session, relative to the main
// worktree.
const WorktreesFolder = ".bot-sessions/worktrees"

// Step is what differs from one workflow step to the next.
type Step interface {
	// HasIssue reports whether the step's session belongs to an issue.
	HasIssue() bool
	// Dir is the session's worktree for issue or draft n, under root, the
	// main worktree.
	Dir(root string, n int) string
	// Title is the tab's name, such as app/12 (plan), where repo is the
	// main worktree's folder.
	Title(repo string) string
	// FirstPrompt is the session's first prompt, or "" when a prompt file
	// holds it.
	FirstPrompt() string
	// Describe names the session, such as the plan session for #422.
	Describe() string
	// StopHooks are the step's own Stop hooks, which run program.
	StopHooks(program string) []string
	// NextCommand is the command that the session's tab runs after it
	// hands off, when the session ran bot-sessions with args.
	NextCommand(args []string) []string
	// Done reports whether the session finished its step's work. For the
	// plan, build and review steps, a closed issue counts as done.
	Done(c Checks) (bool, error)
	// Prepare checks what the step needs before a restart opens it in an
	// existing worktree.
	Prepare(c Checks) error
	// FilesIssues reports whether the step's session may file issues.
	FilesIssues() bool
	// StartsOver reports whether restart --fresh may open the step. --fresh
	// deletes the plan files, which every later step reads.
	StartsOver() bool
	// Replaces reports whether the step's session takes over a running
	// session in mode in its worktree, instead of refusing to open there.
	Replaces(mode string) bool
	// Issues are the issues whose state decides whether the session's work
	// is over.
	Issues() []int
	// Over reports whether the session's work is over, and why.
	Over(c EndChecks) (reason string, over bool)
}

// EndChecks are what a step asks about issues to decide whether its
// session's work is over.
type EndChecks interface {
	// Closed reports whether issue n is closed.
	Closed(n int) bool
	// HasSession reports whether issue n has a recorded session.
	HasSession(n int) bool
}

// Checks are what a step asks of Git, roborev and gh.
type Checks interface {
	// PlanChanged reports whether issue n's plan draft or plan file, in
	// the main worktree of dir, changed at or after since.
	PlanChanged(dir string, n int, since time.Time) (bool, error)
	// Branch is the branch that dir works on, or "" when dir is detached,
	// on the default branch, or unreadable. A step's work counts only on
	// a branch of its own, and a failure counts as unfinished.
	Branch(dir string) string
	// CommitsReviewed reports whether roborev reviewed each of dir's
	// commits and every review is handled.
	CommitsReviewed(dir string) (bool, error)
	// BranchReviewed reports whether both branch reviews of dir's HEAD
	// passed or were skipped.
	BranchReviewed(dir string) (bool, error)
	// Merged reports whether a merged pull request has branch as its head.
	Merged(dir, branch string) (bool, error)
	// SaveApproved saves issue n's approved plan draft as its plan file.
	SaveApproved(n int) error
	// HasBranch reports whether dir works on any branch, the default
	// branch included. Unlike Branch, it fails when Git fails, so a
	// worktree that holds work is never taken for a detached one.
	HasBranch(dir string) (bool, error)
	// IssueClosed reports whether issue n, in the upstream repository of
	// dir's main worktree, is closed.
	IssueClosed(dir string, n int) (bool, error)
}

// Step returns the step for the session's mode, or nil for a mode that an
// older bot-sessions wrote.
func (s *Session) Step() Step {
	switch s.Mode {
	case "draft":
		return Draft{s}
	case "plan":
		return Plan{issueStep{s}}
	case "build":
		return Build{issueStep{s}}
	case "review":
		return Review{issueStep{s}}
	case "release":
		return Release{s}
	case SetupMode:
		return Setup{s}
	}
	return nil
}

// Lookup returns the step for mode, and false when no step has that mode.
func Lookup(mode string) (Step, bool) {
	st := (&Session{Mode: mode}).Step()
	return st, st != nil
}

// DenyIssueCreate returns the denial for bot-sessions issue in a
// session whose mode is mode, or "" when that session may file issues. Only
// a draft session files issues. Every other step, and a shell outside a
// session, sends its findings to a draft session instead.
func DenyIssueCreate(mode string) string {
	if st, ok := Lookup(mode); ok && st.FilesIssues() {
		return ""
	}
	return `Only a session that bot-sessions draft opens can file an issue. Run bot-sessions draft "<the finding>", or bot-sessions draft --file <path>, and keep working.`
}

// IssueDir is issue n's worktree under root, the main worktree.
func IssueDir(root string, n int) string {
	return filepath.Join(root, filepath.FromSlash(WorktreesFolder), "issue-"+strconv.Itoa(n))
}

// DraftDir is draft n's worktree under root, the main worktree.
func DraftDir(root string, n int) string {
	return filepath.Join(root, filepath.FromSlash(WorktreesFolder), "draft-"+strconv.Itoa(n))
}

// New is the session in mode for issue or draft n, in the worktree that
// its step names under root, the main worktree. A mode that an older
// bot-sessions wrote keeps the issue's worktree.
func New(root string, n int, mode string) *Session {
	s := &Session{Issue: n, Mode: mode, Worktree: IssueDir(root, n)}
	if st := s.Step(); st != nil {
		s.Worktree = st.Dir(root, n)
		if !st.HasIssue() {
			s.Issue = 0
		}
	}
	return s
}

// nextCommand is args with build turned into bot-sessions N, which runs the
// root command. build approves the plan draft as it is now. build again,
// after the turn, would approve a draft written after this point, where
// bot-sessions N builds only from a plan whose approval matches its draft.
func nextCommand(args []string) []string {
	if len(args) > 0 && args[0] == "build" {
		return slices.Clone(args[1:])
	}
	return slices.Clone(args)
}

// issueStep holds what the plan, build and review steps share.
type issueStep struct{ *Session }

func (s issueStep) HasIssue() bool { return true }

func (s issueStep) Dir(root string, n int) string { return IssueDir(root, n) }

func (s issueStep) Title(repo string) string {
	return fmt.Sprintf("%s/%d (%s)", repo, s.Issue, s.Mode)
}

func (s issueStep) FirstPrompt() string { return s.Mode + " " + strconv.Itoa(s.Issue) }

func (s issueStep) Describe() string {
	return fmt.Sprintf("the %s session for #%d", s.Mode, s.Issue)
}

func (s issueStep) StopHooks(string) []string { return nil }

func (s issueStep) NextCommand(args []string) []string { return nextCommand(args) }

func (s issueStep) Prepare(Checks) error { return nil }

func (s issueStep) FilesIssues() bool { return false }

func (s issueStep) StartsOver() bool { return false }

func (s issueStep) Replaces(string) bool { return false }

func (s issueStep) Issues() []int { return []int{s.Issue} }

func (s issueStep) Over(c EndChecks) (string, bool) {
	return "the issue is closed", c.Closed(s.Issue)
}

// doneOrClosed is done, or whether the session's issue is closed when done
// is false. The issue's work can end without the step's usual work, such as
// a fix that another pull request already merged. The issue's state is
// fetched only for an unfinished step, so a done step asks GitHub nothing.
func (s issueStep) doneOrClosed(c Checks, done bool, err error) (bool, error) {
	if done && err == nil {
		return true, nil
	}
	closed, cerr := c.IssueClosed(s.Worktree, s.Issue)
	if closed && cerr == nil {
		return true, nil
	}
	if err == nil {
		err = cerr
	}
	return false, err
}

// Draft is a session that drafts and files issues from a message. It lacks
// an issue of its own.
type Draft struct{ *Session }

func (d Draft) HasIssue() bool { return false }

func (d Draft) Dir(root string, n int) string { return DraftDir(root, n) }

func (d Draft) Title(repo string) string {
	return fmt.Sprintf("%s/%s (draft)", repo, filepath.Base(d.Worktree))
}

// FirstPrompt is "", because the prompt file holds the message.
// MessagePrompt builds the first prompt from the file's text.
func (d Draft) FirstPrompt() string { return "" }

// MessagePrompt is the first prompt of a draft session for message.
func (d Draft) MessagePrompt(message string) string {
	return "draft an issue\n\nMessage:\n\n" + message
}

func (d Draft) Describe() string { return "a draft session" }

func (d Draft) StopHooks(string) []string { return nil }

func (d Draft) NextCommand(args []string) []string { return nextCommand(args) }

// Done reports true. A draft session may end without filing, such as when an
// existing issue covers the message, so the turn's last message decides.
func (d Draft) Done(Checks) (bool, error) { return true, nil }

func (d Draft) Prepare(Checks) error { return nil }

func (d Draft) FilesIssues() bool { return true }

func (d Draft) StartsOver() bool { return false }

func (d Draft) Replaces(string) bool { return false }

// Issues are the issues that the session filed.
func (d Draft) Issues() []int { return d.FiledIssues() }

// Over reports whether the session filed issues and each one has a
// recorded session or is closed. A session that filed nothing is over once
// it is ready.
func (d Draft) Over(c EndChecks) (string, bool) {
	if !d.filed {
		return "draft session that filed no issue", d.Ready()
	}
	open := func(n int) bool { return !c.HasSession(n) && !c.Closed(n) }
	return "draft session; each filed issue has a session or is closed", len(d.filedIssues) > 0 && !slices.ContainsFunc(d.filedIssues, open)
}

// MarkFiled records that the session filed an issue. With here, it records
// the issue's number n too, which bot-sessions N reads.
func (d Draft) MarkFiled(n int, here bool) {
	d.filed = true
	if here && n > 0 {
		d.filedIssues = append(d.filedIssues, n)
	}
}

// Filed reports whether the session filed an issue.
func (d Draft) Filed() bool { return d.filed }

// FiledIssues lists the issues that the session filed in the upstream
// repository.
func (d Draft) FiledIssues() []int { return slices.Clone(d.filedIssues) }

// SetupMode is the mode of the session that bot-sessions setup opens.
const SetupMode = "setup"

// Setup is a session that checks a repository before it adopts
// bot-sessions, and proposes a draft session for each change. It runs in
// the folder that bot-sessions setup started in, and lacks an issue.
type Setup struct{ *Session }

func (s Setup) HasIssue() bool { return false }

// Dir is root, because the session reads the repository as it is.
func (s Setup) Dir(root string, _ int) string { return root }

func (s Setup) Title(repo string) string { return repo + " (setup)" }

// FirstPrompt is "", because bot-sessions setup passes the prompt itself.
func (s Setup) FirstPrompt() string { return "" }

func (s Setup) Describe() string { return "a setup session" }

func (s Setup) StopHooks(string) []string { return nil }

// NextCommand is nil, because a setup session hands its tab to nothing.
func (s Setup) NextCommand([]string) []string { return nil }

// Done reports false, because a setup session has no step to finish. Its
// turns never hand off.
func (s Setup) Done(Checks) (bool, error) { return false, nil }

func (s Setup) Prepare(Checks) error { return nil }

func (s Setup) FilesIssues() bool { return false }

func (s Setup) StartsOver() bool { return false }

func (s Setup) Replaces(string) bool { return false }

func (s Setup) Issues() []int { return nil }

// Over reports false. The wrapper drops the session's record when Claude
// Code exits, and end must never close the folder that the session runs in.
func (s Setup) Over(EndChecks) (string, bool) { return "", false }

// Plan is a session that plans an issue.
type Plan struct{ issueStep }

func (p Plan) StartsOver() bool { return true }

// Done reports whether the session wrote its plan draft since the
// maintainer's last message, or since it started, or whether its issue is
// closed.
func (p Plan) Done(c Checks) (bool, error) {
	since := p.prompted
	if since.IsZero() {
		since = p.Started
	}
	done, err := c.PlanChanged(p.Worktree, p.Issue, since)
	return p.doneOrClosed(c, done, err)
}

// Build is a session that builds an issue's plan on a branch.
type Build struct{ issueStep }

// Replaces reports whether mode is plan. The plan session's work is done
// once the build session opens.
func (b Build) Replaces(mode string) bool { return mode == "plan" }

func (b Build) StopHooks(program string) []string {
	return []string{program + " review-gate"}
}

// Done reports whether the session works on a branch whose commits roborev
// reviewed, or whether its issue is closed. A closed issue counts on a
// detached worktree too, for a build whose fix was already merged.
func (b Build) Done(c Checks) (bool, error) {
	if c.Branch(b.Worktree) == "" {
		return b.doneOrClosed(c, false, nil)
	}
	done, err := c.CommitsReviewed(b.Worktree)
	return b.doneOrClosed(c, done, err)
}

// Prepare saves the approved plan, which the session reads.
func (b Build) Prepare(c Checks) error {
	return c.SaveApproved(b.Issue)
}

// Review is a session that reviews an issue's branch and its pull request.
type Review struct{ issueStep }

// Replaces reports whether mode is build. The build session's work is done
// once the review session opens.
func (r Review) Replaces(mode string) bool { return mode == "build" }

func (r Review) StopHooks(program string) []string {
	return []string{program + " review-gate --branch"}
}

// Done reports whether the branch's reviews passed and its pull request is
// merged, or whether its issue is closed.
func (r Review) Done(c Checks) (bool, error) {
	done, err := r.reviewedAndMerged(c)
	return r.doneOrClosed(c, done, err)
}

func (r Review) reviewedAndMerged(c Checks) (bool, error) {
	branch := c.Branch(r.Worktree)
	if branch == "" {
		return false, nil
	}
	// The review-gate hook can keep the turn going, so its checks come
	// first.
	for _, reviewed := range []func(string) (bool, error){c.CommitsReviewed, c.BranchReviewed} {
		if ok, err := reviewed(r.Worktree); !ok || err != nil {
			return false, err
		}
	}
	return c.Merged(r.Worktree, branch)
}

// Prepare requires a branch, which a review checks.
func (r Review) Prepare(c Checks) error {
	branch, err := c.HasBranch(r.Worktree)
	if err == nil && !branch {
		err = fmt.Errorf("#%d has no branch: %s is detached", r.Issue, r.Worktree)
	}
	return err
}

// ReleaseDir is the release session's worktree for tag under root, the main
// worktree.
func ReleaseDir(root, tag string) string {
	return filepath.Join(root, filepath.FromSlash(WorktreesFolder), "release-"+tag)
}

// ReleaseBranch is the branch that the release session for tag works on.
func ReleaseBranch(tag string) string { return "chore/release-" + tag }

// NewRelease is the release session for tag, in its worktree under root,
// the main worktree.
func NewRelease(root, tag string) *Session {
	return &Session{Mode: "release", Worktree: ReleaseDir(root, tag)}
}

// Release is a session that rewrites a release's CHANGELOG.md section and
// opens the release's pull request. It lacks an issue, as a draft session
// does, and its worktree's folder names its tag.
type Release struct{ *Session }

func (r Release) HasIssue() bool { return false }

// Dir is the session's own worktree, because a release's worktree follows
// its tag instead of a number. NewRelease sets it.
func (r Release) Dir(string, int) string { return r.Worktree }

func (r Release) tag() string {
	return strings.TrimPrefix(filepath.Base(r.Worktree), "release-")
}

func (r Release) Title(repo string) string {
	return fmt.Sprintf("%s/%s (release)", repo, filepath.Base(r.Worktree))
}

// FirstPrompt is "", because the prompt file holds the prompt. TagPrompt
// builds the file's text.
func (r Release) FirstPrompt() string { return "" }

// TagPrompt is the session's first prompt. root is the main worktree,
// remote is the upstream remote, and repo is its repository as gh's --repo
// takes it.
func (r Release) TagPrompt(root, remote, repo string) string {
	tag := r.tag()
	branch := ReleaseBranch(tag)
	dir := r.Worktree
	lines := []string{
		"release " + tag,
		"",
		"`bot-sessions release` cut the " + tag + " section in CHANGELOG.md and committed it on " + branch + ". Follow the steps in order. Each command you hand over names the worktree's full path and runs from any folder.",
		"",
		"1. **Rewrite.** Rewrite each line in the " + tag + " section to describe present behavior and to follow \"What a person reads\" in the shared rules. Each line under \"Breaking changes\" also says what the reader changes, such as deleting the hooks that older versions wrote into `.claude/settings.json`. Keep each issue link, the headings and the order of the lines. Commit `CHANGELOG.md` as `docs: describe the " + tag + " changes as present behavior`. Show the output of `git diff HEAD~1` in full.",
		"2. **Review.** Handle the roborev reviews of the branch's commits, following \"Branch, commit, review, merge\" in the shared rules.",
		"3. **Push.** Run `git -C " + dir + " push --force-with-lease -u " + remote + " " + branch + "`. When GitHub refuses the push, hand the maintainer the same command.",
		"4. **Pull request.** When `gh pr list --repo " + repo + " --head " + branch + " --state open` lists a pull request, skip this step. Otherwise save the body `Adds the " + tag + " section to CHANGELOG.md.` in a file outside the repository. Show the draft, following \"Who does what\" in the shared rules, and run `gh pr create --repo " + repo + " --base main --head " + branch + " --title \"chore: release " + tag + "\" --body-file <path>` without waiting for a reply. Read it back with `gh pr view`.",
		"5. **Hand over.** The last message names the pull request. It asks the maintainer to squash-merge it with `gh pr merge <n> --repo " + repo + " --squash`, where `<n>` is the pull request's number, and then to run this command, which tags the merge commit and pushes the tag:",
		"",
		"    ```",
		"    bot-sessions -C " + root + " release " + tag,
		"    ```",
		"",
	}
	return strings.Join(lines, "\n")
}

func (r Release) Describe() string { return "the release session for " + r.tag() }

func (r Release) StopHooks(program string) []string {
	return []string{program + " review-gate"}
}

func (r Release) NextCommand(args []string) []string { return nextCommand(args) }

// Done reports whether the session works on a branch whose commits roborev
// reviewed.
func (r Release) Done(c Checks) (bool, error) {
	if c.Branch(r.Worktree) == "" {
		return false, nil
	}
	return c.CommitsReviewed(r.Worktree)
}

func (r Release) Prepare(Checks) error { return nil }

func (r Release) FilesIssues() bool { return false }

func (r Release) StartsOver() bool { return false }

func (r Release) Replaces(string) bool { return false }

func (r Release) Issues() []int { return nil }

// Over reports false, because bot-sessions release closes the session after
// it tags the release.
func (r Release) Over(EndChecks) (string, bool) { return "", false }
