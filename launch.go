package main

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/prdraft"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// opening is a request to start a session. Its flags describe the one
// start, and the session's record never holds them.
type opening struct {
	*session.Session
	// promptFile holds the session's first prompt, in place of the step's
	// first prompt. The wrapper reads it, instead of taking the prompt as
	// an argument, so a message with newlines skips the quoting that tmux
	// does.
	promptFile string
	// existing is true when the session opens in a worktree that is already
	// there, which stays when the tab fails to open.
	existing bool
	// replace is true when the tab's wrapper ends the session recorded in
	// the worktree and takes its record. Until then that record stays, so
	// a tab that fails to open leaves the old session running.
	replace bool
	// fresh is the commit that the wrapper recreates a replaced session's
	// worktree from, after it deletes the issue's plan files.
	fresh string
	// messageNamed is true when the wrapper's error already names the file
	// that keeps a failed draft's message.
	messageNamed bool
	// resume is the agent's ID for the conversation that the session
	// continues, without a first prompt.
	resume string
	// chosen is the agent, model and effort that the session keeps, in
	// place of the command's flags and the defaults, or nil.
	chosen *choice
}

// title is the session's name in the agent, under root, the main worktree.
func (o opening) title(root string) string {
	return o.Step().Title(filepath.Base(root))
}

// issue is the session's issue, or 0 for a step without one, such as a
// draft, whose Issue numbers its folder.
func (o opening) issue() int {
	if !o.Step().HasIssue() {
		return 0
	}
	return o.Issue
}

// attachLabel names the session in bot-sessions attach: its issue's number,
// or its worktree's folder for a step without an issue, such as draft-1.
func (o opening) attachLabel() string {
	if n := o.issue(); n > 0 {
		return strconv.Itoa(n)
	}
	return filepath.Base(o.Worktree)
}

// firstPrompt is the prompt on the wrapper's command line, or "" when the
// prompt file holds it.
func (o opening) firstPrompt() string {
	if o.promptFile != "" || o.resume != "" {
		return ""
	}
	return o.Step().FirstPrompt()
}

// openNew opens each session in a new worktree from the default branch.
// With ask, it asks the opt-in question first. before runs after every
// check, just before the worktrees are created, and may be nil.
func (e *env) openNew(root string, sessions []opening, ask bool, before func() error, stdout io.Writer) error {
	if ask {
		// Each agent gets its own question, in the order the sessions name
		// them.
		var agents []agent.Agent
		for _, s := range sessions {
			a, err := e.agentNamed(e.selectedAgent(s.issue(), s.Mode))
			if err == nil && !slices.ContainsFunc(agents, func(b agent.Agent) bool { return b.Name() == a.Name() }) {
				agents = append(agents, a)
			}
		}
		for _, a := range agents {
			if err := e.askOptIn(e, root, a, stdout); err != nil {
				return err
			}
		}
	}
	if err := e.ensurePlanFolder(root, planDir, stdout); err != nil {
		return err
	}
	if err := e.ensureIgnored(root, session.WorktreesFolder, stdout); err != nil {
		return err
	}
	self, err := e.selfPath()
	if err != nil {
		return err
	}
	base, err := e.freshBase(root, e.upstreamRemote(root))
	if err != nil {
		return err
	}
	if before != nil {
		if err := before(); err != nil {
			return err
		}
	}
	return e.launch(root, self, base, sessions, stdout)
}

// launch creates each session's worktree from base, or records the session
// in its existing worktree, and starts its multiplexer session. When a
// session fails to start, it removes the worktrees, records and prompt files
// of the sessions that never started. An existing worktree stays. Inside a batch, launch adds
// the opened sessions to the batch, which waits for them after the last
// command; otherwise it waits for them itself.
func (e *env) launch(root, self, base string, sessions []opening, stdout io.Writer) (err error) {
	created, launched := 0, 0
	// failed holds the error of each failed record that a new session
	// would replace, by worktree. opening is set once every worktree is
	// ready.
	failed := map[string]string{}
	opening := false
	defer func() {
		for _, s := range sessions[launched:] {
			if s.promptFile != "" {
				os.Remove(s.promptFile)
			}
		}
		// A worktree whose session never started would block the next
		// start.
		for _, s := range sessions[launched:created] {
			if s.replace {
				// The failed session that the new one would have replaced
				// stays failed, with the error of the start that failed.
				if _, ok := failed[s.Worktree]; ok && opening {
					if ferr := e.failRecord(s.Worktree, 0, err.Error()); ferr != nil {
						err = errors.Join(err, ferr)
					}
				}
				continue
			}
			if s.existing {
				continue
			}
			if rerr := e.removeUnstarted(root, s.Worktree, stdout); rerr != nil {
				err = errors.Join(err, rerr)
			}
		}
	}()
	extras := make([][]string, len(sessions))
	for i, s := range sessions {
		c, _, cerr := e.sessionChoice(s.issue(), s.Mode)
		if s.chosen != nil {
			c, cerr = *s.chosen, nil
		}
		if cerr != nil {
			return cerr
		}
		var used bool
		extras[i], used = e.modelArgs(c)
		s.Agent = recordAgent(c.Agent)
		if used {
			s.Model, s.Effort = c.Model, c.Effort
		}
		switch {
		case s.replace:
			var records []session.Session
			records, err = e.loadSessions()
			for _, r := range records {
				if e.samePath(r.Worktree, s.Worktree) && r.Error != "" {
					failed[s.Worktree] = r.Error
				}
			}
		case s.existing:
		default:
			err = e.addWorktree(root, s, base)
		}
		if err != nil {
			return err
		}
		created++
	}

	opened := e.now()
	opening = true
	r := e.newRunner(e)
	// Another repository's session can hold a name too.
	taken, err := r.List("")
	for i, s := range sessions {
		if err != nil {
			break
		}
		label := s.attachLabel()
		spec := runner.Spec{
			Name: runner.SessionName(root, label, taken),
			// psmux's server keeps the folder that the session starts in for
			// its whole life, and Windows refuses to remove a folder that a
			// process works in. bot-sessions never removes the main
			// worktree's parent.
			Dir:  filepath.Dir(root),
			Argv: sessionArgs(root, self, s, extras[i]...),
		}
		// A session that replaces another one gets its record when its
		// wrapper has ended the old session, so the worktree keeps one
		// record.
		if !s.replace {
			spec.Options = session.Session{Agent: s.Agent, Model: s.Model, Effort: s.Effort, Issue: s.Issue, Mode: s.Mode, Worktree: s.Worktree, Started: e.now(), Auto: s.Auto}.Options()
			spec.Options[runner.RootOption] = root
		}
		unlock, lockErr := e.lockPaneNames()
		if lockErr != nil {
			err = lockErr
			break
		}
		err = r.Start(spec)
		unlock()
		if err != nil {
			break
		}
		taken = append(taken, runner.Info{Name: spec.Name})
		launched++
		if prompt := s.firstPrompt(); prompt == "" {
			fmt.Fprintf(stdout, "started %s\n", s.title(root))
		} else {
			fmt.Fprintf(stdout, "started %s: %s\n", s.title(root), prompt)
		}
		fmt.Fprintf(stdout, "attach with: %s\n", e.selfCommand("attach", label))
	}
	waiting := make([]openedSession, launched)
	for i, s := range sessions[:launched] {
		waiting[i] = openedSession{s, opened}
	}
	finish := func(results []startResult) error {
		var errs, closeErrs []error
		var started []int
		var records []session.Session
		var loadErr error
		loaded := false
		for i, r := range results {
			errs = append(errs, r.err)
			if r.started {
				started = append(started, waiting[i].Issue)
			}
			// A session whose command exited before its wrapper ran leaves
			// no record, and its new worktree would block the next start.
			if s := waiting[i]; !r.started && !r.failed && !s.existing && !s.replace {
				if !loaded {
					records, loadErr = e.loadSessions()
					loaded = true
				}
				// Only a worktree known to lack a record goes. The wait
				// already reports a failed read.
				if loadErr == nil && !slices.ContainsFunc(records, func(rec session.Session) bool { return e.samePath(rec.Worktree, s.Worktree) }) {
					if rerr := e.removeUnstarted(root, s.Worktree, stdout); rerr != nil {
						closeErrs = append(closeErrs, rerr)
					}
					continue
				}
			}
			// A failed plan, build or review session keeps its worktree
			// for restart. A failed draft's wrapper moved its message out
			// of the worktree, so the draft leaves nothing behind.
			if !r.failed || waiting[i].Step().HasIssue() {
				continue
			}
			if _, cerr := e.closeSession(root, session.Session{Worktree: waiting[i].Worktree}, false, false, func(string) bool { return false }, stdout); cerr != nil {
				closeErrs = append(closeErrs, fmt.Errorf("removing %s: %v", waiting[i].Worktree, cerr))
			}
		}
		errs = append(errs, closeErrs...)
		// A later refresh must honor a manual override of a queued workflow.
		if e.agent != "" && slices.ContainsFunc(started, func(n int) bool {
			return e.queued[n] != "" && e.queued[n] != e.agent
		}) {
			errs = append(errs, e.updateQueue(func(q *queueState) {
				for _, n := range started {
					if old := q.Agents[n]; old != "" && old == e.queued[n] {
						q.Agents[n] = e.agent
					}
				}
			}))
		}
		return errors.Join(errs...)
	}
	if e.batch != nil {
		if len(waiting) > 0 {
			e.batch.groups = append(e.batch.groups, launchGroup{prefix: e.batch.prefix, sessions: waiting, finish: finish})
		}
		return err
	}
	results, waitErr := e.waitStarted(waiting)
	return errors.Join(err, waitErr, finish(results))
}

// openedSession is a session whose multiplexer session started at opened.
type openedSession struct {
	opening
	opened time.Time
}

// startResult is how a session's start ended. A session that is neither
// started nor failed timed out, or its start is unknown.
type startResult struct {
	started bool
	// failed is true when the wrapper recorded an error.
	failed bool
	err    error
}

// launchGroup holds the sessions that one command opened in a batch, with
// the work that follows their wait. prefix is the command that their errors
// name.
type launchGroup struct {
	prefix   string
	sessions []openedSession
	finish   func([]startResult) error
}

// wait waits once for every session in the batch, so that every session starts
// before the first wait. It prints each command's errors on stderr, and
// reports false when any session failed to start.
func (b *launchBatch) wait(e *env, stderr io.Writer) bool {
	b.flush(e)
	for _, err := range b.errs {
		fmt.Fprintln(stderr, err)
	}
	return len(b.errs) == 0
}

// flush waits for the batch's sessions, runs what follows each command's
// wait, and empties the batch. It keeps each error, named by its command,
// for wait to print, and reports false when any of these sessions failed.
func (b *launchBatch) flush(e *env) bool {
	groups := b.groups
	b.groups = nil
	var all []openedSession
	for _, g := range groups {
		all = append(all, g.sessions...)
	}
	results, err := e.waitStarted(all)
	before := len(b.errs)
	if err != nil {
		b.errs = append(b.errs, fmt.Errorf("bot-sessions: %w", err))
	}
	for _, g := range groups {
		mine := results[:len(g.sessions)]
		results = results[len(g.sessions):]
		if err := g.finish(mine); err != nil {
			b.errs = append(b.errs, fmt.Errorf("%s: %w", g.prefix, err))
		}
	}
	return len(b.errs) == before
}

// launchWait is how long launch waits for a new session's wrapper by default.
const launchWait = 30 * time.Second

// launchPoll is how often launch reads the records while it waits.
const launchPoll = 200 * time.Millisecond

// waitStarted waits until each wrapper has registered its child since its
// multiplexer session started, or has recorded why it failed. A session's
// command can fail before the wrapper runs, and nothing else would report
// it. A session
// whose wrapper never starts gets an error on its record, unless an older
// wrapper that may still run holds the record. results holds one result for
// each session, and err a failed read of the records.
func (e *env) waitStarted(sessions []openedSession) (results []startResult, err error) {
	results = make([]startResult, len(sessions))
	if e.launchWait <= 0 || len(sessions) == 0 {
		for i := range results {
			results[i].started = true
		}
		return results, nil
	}
	failure := func(s openedSession, reason string) error {
		return fmt.Errorf("%s's %s session failed to start: %s", s.Label(), s.Mode, reason)
	}
	pending := make([]int, len(sessions))
	for i := range pending {
		pending[i] = i
	}
	deadline := time.Now().Add(e.launchWait)
	for {
		records, err := e.loadSessions()
		if err != nil {
			return results, err
		}
		pending = slices.DeleteFunc(pending, func(i int) bool {
			s := sessions[i]
			j := slices.IndexFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, s.Worktree) })
			if j < 0 {
				return false
			}
			r := records[j]
			switch {
			case r.Error != "" && !r.Started.Before(s.opened):
				results[i] = startResult{failed: true, err: failure(s, r.Error)}
				return true
			// A replacing wrapper may spend minutes closing the old session.
			case r.WrapperPID > 0 && r.AgentPID > 0 && !r.Started.Before(s.opened),
				r.ClosingPID > 0 && !r.ClosingStarted.Before(s.opened):
				results[i].started = true
				return true
			default:
				return false
			}
		})
		if len(pending) == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(launchPoll)
	}
	for _, i := range pending {
		s := sessions[i]
		reason := fmt.Sprintf("its multiplexer session started, but the wrapper didn't register within %s", e.launchWait)
		results[i].err = errors.Join(e.failRecord(s.Worktree, 0, reason), failure(s, reason))
	}
	return results, nil
}

// within reports whether path is dir or inside it.
func (e *env) within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	if e.goos == "windows" {
		rel, err = filepath.Rel(strings.ToLower(dir), strings.ToLower(path))
	}
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// checkWorktreePath refuses a session whose worktree path is taken, because
// a worktree left over from an earlier session may be built on an old main.
func (e *env) checkWorktreePath(s opening, records []session.Session) error {
	for _, r := range records {
		if r.Known() && e.samePath(r.Worktree, s.Worktree) {
			return fmt.Errorf("issue %d already has a %s session in %s; end it or run %s", r.Issue, r.Mode, s.Worktree, e.selfCommand("prune"))
		}
	}
	if _, err := os.Lstat(s.Worktree); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return err
		}
		return fmt.Errorf("%s exists, and bot-sessions didn't create it; move or remove it", s.Worktree)
	}
	return nil
}

func (e *env) samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) && (e.goos == "windows" || filepath.Clean(a) == filepath.Clean(b))
}

// freshBase returns fetchBase's result. Inside a batch, it fetches each
// remote only the first time.
func (e *env) freshBase(root, remote string) (string, error) {
	if e.batch == nil {
		return e.fetchBase(root, remote)
	}
	key := [2]string{root, remote}
	if f, ok := e.batch.bases[key]; ok {
		return f.base, f.err
	}
	base, err := e.fetchBase(root, remote)
	if e.batch.bases == nil {
		e.batch.bases = map[[2]string]fetchedBase{}
	}
	e.batch.bases[key] = fetchedBase{base, err}
	return base, err
}

// launchBatch is what the commands that one bot-sessions N runs share.
// Each remote is fetched once for all of them, and one wait covers every
// session that they open.
type launchBatch struct {
	// bases holds freshBase's result for each main worktree and remote.
	bases map[[2]string]fetchedBase
	// prefix is the command that the current step runs, as its errors name
	// it.
	prefix string
	groups []launchGroup
	// errs holds the errors of the groups that flush waited for.
	errs []error
}

type fetchedBase struct {
	base string
	err  error
}

// fetchBase fetches remote and returns the commit that new worktrees start
// from: remote's default branch, or <remote>/main when <remote>/HEAD is
// unset. A remote without branches, such as a new GitHub repository, gets
// its own error, because git remote set-head fails there too. Otherwise the
// error lists the remote's branches for git remote set-head.
func (e *env) fetchBase(root, remote string) (string, error) {
	if out, err := e.git.Cmd(root, "fetch", "-q", remote).CombinedOutput(); err != nil {
		return "", fmt.Errorf("git fetch %s: %v: %s", remote, err, strings.TrimSpace(string(out)))
	}
	for _, ref := range []string{"refs/remotes/" + remote + "/HEAD", "refs/remotes/" + remote + "/main"} {
		if commit, err := e.git.Output(root, "rev-parse", "--verify", "-q", ref+"^{commit}"); err == nil {
			return commit, nil
		}
	}
	// ls-remote asks the remote itself: a fetch without --prune keeps stale
	// tracking refs of branches the remote has deleted.
	branches, err := e.git.RemoteHeads(root, remote)
	if err != nil {
		return "", err
	}
	if len(branches) == 0 {
		return "", fmt.Errorf("%s has no commits; push the first commit to %s before you start a session", remote, remote)
	}
	// set-head --auto fails when the remote's HEAD names a missing branch,
	// so the advice names a branch that exists.
	return "", fmt.Errorf("%s has neither a default branch nor a main branch; its branches are %s; run: git remote set-head %s <branch>", remote, strings.Join(branches, ", "), remote)
}

// removeUnstarted removes a worktree that launch created for a session that
// never got a record. The worktree is new, so it holds no work.
func (e *env) removeUnstarted(root, worktree string, stdout io.Writer) error {
	if out, err := e.git.Cmd(root, "worktree", "remove", "--force", worktree).CombinedOutput(); err != nil {
		return fmt.Errorf("git worktree remove %s: %v: %s", worktree, err, strings.TrimSpace(string(out)))
	}
	fmt.Fprintf(stdout, "removed %s\n", worktree)
	return nil
}

// addWorktree creates the session's worktree, detached at base. Start
// records the session.
func (e *env) addWorktree(root string, s opening, base string) error {
	// The check runs again under the lock, because another start for the
	// same issue can pass the first check while this one fetches. The
	// worktree is added under the lock too, so the other start finds it.
	return e.updateSessions(func(r []session.Session) ([]session.Session, error) {
		if err := e.checkWorktreePath(s, r); err != nil {
			return nil, err
		}
		if out, err := e.git.Cmd(root, "worktree", "add", "-q", "--detach", s.Worktree, base).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("git worktree add %s: %v: %s", s.Worktree, err, strings.TrimSpace(string(out)))
		}
		return r, nil
	})
}

// sessionArgs is the wrapper's command line. -C names the worktree, because
// the multiplexer session starts outside it.
func sessionArgs(root, self string, s opening, extra ...string) []string {
	argv := []string{self, "-C", s.Worktree, "session"}
	if s.Step().HasIssue() {
		argv = append(argv, "--issue", strconv.Itoa(s.Issue))
	}
	argv = append(argv, "--mode", s.Mode)
	if s.promptFile != "" {
		argv = append(argv, "--prompt-file", s.promptFile)
	}
	if s.replace {
		argv = append(argv, "--replace")
	}
	if s.fresh != "" {
		argv = append(argv, "--fresh", s.fresh)
	}
	if s.resume != "" {
		argv = append(argv, "--resume", s.resume)
	}
	if s.Model != "" {
		argv = append(argv, "--model", s.Model)
	}
	if s.Effort != "" {
		argv = append(argv, "--effort", s.Effort)
	}
	argv = append(argv, "--")
	a := agentOrDefault(agentList(claude.Claude{}), recordedAgent(s.Agent))
	return append(argv, a.Args(s.title(root), s.firstPrompt(), extra)...)
}

// parseSessionArgs reads the issue and mode from a session wrapper's
// command line, as sessionArgs builds it. The program must be bot-sessions,
// by the name that this process runs under. A draft session lacks an issue.
// A wrapper from an older release lacks the -C pair before session.
func parseSessionArgs(argv []string) (*session.Session, bool) {
	if len(argv) < 2 || executableName(argv[0]) != executableName(os.Args[0]) {
		return nil, false
	}
	_, argv = cutDirs(argv[1:])
	if len(argv) == 0 || argv[0] != "session" {
		return nil, false
	}
	s := &session.Session{}
	issue := ""
	for i := 1; i < len(argv); i++ {
		if argv[i] == "--" {
			if i+1 < len(argv) {
				s.Agent = recordAgent(agentName(argv[i+1]))
			}
			break
		}
		name, value, inline := strings.Cut(argv[i], "=")
		if name != "--issue" && name != "--mode" {
			continue
		}
		if !inline {
			if i+1 >= len(argv) {
				break
			}
			i++
			value = argv[i]
		}
		if name == "--issue" {
			issue = value
		} else {
			s.Mode = value
		}
	}
	if s.Mode == "" {
		return nil, false
	}
	if s.HasIssue() {
		n, err := strconv.Atoi(issue)
		if err != nil || n < 1 {
			return nil, false
		}
		s.Issue = n
	}
	return s, true
}

// planDir is the folder in the main worktree that holds the plan files.
const planDir = prdraft.Dir

// draftFolders lists the folders that a session in mode writes its drafts
// to, with root as the main worktree. A draft session writes issue bodies
// to the temporary folder. A plan, build or review session writes to the
// plan folder.
func draftFolders(root, mode string) []string {
	switch mode {
	case "draft":
		return []string{os.TempDir()}
	case "plan", "build", "review":
		return []string{filepath.Join(root, filepath.FromSlash(planDir))}
	}
	return nil
}

// planFile is issue n's plan file, relative to the main worktree.
func planFile(n int) string {
	return planDir + "/" + strconv.Itoa(n) + ".md"
}

// draftFile is the plan that issue n's plan session showed last, relative
// to the main worktree.
func draftFile(n int) string {
	return planDir + "/" + strconv.Itoa(n) + ".draft.md"
}

// planFormFile is the plan form that issue n's plan session writes,
// relative to the main worktree. bot-sessions render-plan renders it as the
// draft.
func planFormFile(n int) string {
	return planDir + "/" + strconv.Itoa(n) + ".json"
}

// prDraftFile is the pull request draft that issue n's build or review
// session showed last, relative to the main worktree.
func prDraftFile(n int) string {
	return prdraft.Path(n)
}

// approvalFile records a hash of the draft that bot-sessions approve
// approved, relative to the main worktree.
func approvalFile(n int) string {
	return planDir + "/" + strconv.Itoa(n) + ".approved"
}

// blobHash is Git's blob hash of the file at path, the value that git
// hash-object --no-filters prints. Computing it in Go keeps it the same on
// every platform, whatever Git's line ending settings are.
func blobHash(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return blobHashBytes(data), nil
}

func blobHashBytes(data []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d", len(data))
	h.Write([]byte{0})
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// ensurePlanFolder creates a missing plan folder and gitignores it, because
// plan files stay out of Git.
func (e *env) ensurePlanFolder(root, folder string, stdout io.Writer) error {
	abs := filepath.Join(root, filepath.FromSlash(folder))
	if _, err := os.Stat(abs); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(abs, 0o755); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "created "+abs)
	} else if err != nil {
		return err
	}
	return e.ensureIgnored(root, folder, stdout)
}

// ensureIgnored gitignores folder unless Git already ignores it.
func (e *env) ensureIgnored(root, folder string, stdout io.Writer) error {
	written, err := e.ignoreFolder(root, folder)
	if err == nil && written != "" {
		fmt.Fprintf(stdout, "created %s\n", written)
	}
	return err
}

// ignoreFolder writes a .gitignore that holds * into folder unless Git
// already ignores the folder, and returns the file's path relative to root.
// The file ignores itself as well, so the root .gitignore and every tracked
// file stay as they are. A .gitignore already in folder stays as it is, and
// when it leaves the folder's files unignored, ignoreFolder fails.
func (e *env) ignoreFolder(root, folder string) (string, error) {
	// Git reports a tracked file as unignored, so it checks a sample
	// file instead of the .gitignore itself.
	sample := folder + "/x"
	err := e.git.Cmd(root, "check-ignore", "-q", sample).Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return "", nil
	case !errors.As(err, &exit) || exit.ExitCode() != 1:
		return "", fmt.Errorf("git check-ignore %s: %v", sample, err)
	}
	file := folder + "/.gitignore"
	abs := filepath.Join(root, filepath.FromSlash(file))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", err
	}
	f, err := os.OpenFile(abs, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("%s leaves the files in %s/ unignored; add /%s/ to the root .gitignore", file, folder, folder)
	}
	if err != nil {
		return "", err
	}
	_, err = f.WriteString("*\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		// A partial file would pass for the maintainer's own on the next
		// start.
		os.Remove(abs)
		return "", err
	}
	return file, nil
}

// optInDeclined is the file in sessionsDir that records a no to the opt-in
// question for Claude Code, so start asks only once in each repository.
// Another agent's file adds a dash and the agent's name.
const optInDeclined = "opt-in-declined"

// declinedFile is the file that records a no to a's opt-in question.
func declinedFile(a agent.Agent) string {
	if a.Name() == defaultAgent {
		return optInDeclined
	}
	return optInDeclined + "-" + a.Name()
}

// offerOptIn asks once whether to write a's opt-in files into root, and
// names each file that changes. A yes writes them, and an empty line or any
// other answer records a no for a.
// When input ends before an answer, as in a script, nothing is written or
// recorded, so the question comes back in a terminal.
func (e *env) offerOptIn(root string, a agent.Agent, stdout io.Writer) error {
	if a.OptedIn(root, managedCalls) {
		return nil
	}
	dir, err := e.sessionsDir(e)
	if err != nil {
		return err
	}
	marker := filepath.Join(dir, declinedFile(a))
	if _, err := os.Stat(marker); err == nil {
		return nil
	}
	agentName := strings.ToUpper(a.Name()[:1]) + a.Name()[1:]
	// A file that opt-in can't merge leaves the question for a later start,
	// and the session still opens.
	files, err := a.OptIn(root, rulesCalls(), managedCalls)
	if err != nil {
		fmt.Fprintf(stdout, "Skipped the question about covering every %s session in this repo: %v\n", agentName, err)
		return nil
	}
	var paths []string
	for _, f := range files {
		if f.Changed {
			paths = append(paths, f.Path)
		}
	}
	fmt.Fprintf(stdout, "Cover every %s session in this repo? This writes %s. [y/N] ", agentName, strings.Join(paths, " and "))
	answer, ok := readLine(e.stdin)
	if !ok {
		fmt.Fprintln(stdout)
		return nil
	}
	if ans := strings.ToLower(strings.TrimSpace(answer)); ans == "y" || ans == "yes" {
		if err := writeFiles(root, files); err != nil {
			return err
		}
		printOptIn(stdout, a, root, files)
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(marker, nil, 0o644)
}

// readLine reads one line a byte at a time, so the questions that start
// asks later still get the input that follows it. ok is false when input
// ends before a line does.
func readLine(r io.Reader) (line string, ok bool) {
	var b strings.Builder
	buf := make([]byte, 1)
	for {
		n, err := r.Read(buf)
		if n == 1 {
			if buf[0] == '\n' {
				return b.String(), true
			}
			b.WriteByte(buf[0])
		}
		if err != nil {
			return b.String(), b.Len() > 0
		}
	}
}
