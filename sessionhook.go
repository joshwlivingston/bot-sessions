package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/spf13/cobra"
)

func newSessionHookCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:    "session-hook",
		Short:  "record whether a session is ready for the next step",
		Long:   "record whether a session is ready for the next step\n\nClaude Code runs this command as a Stop hook and as a UserPromptSubmit hook. It reads the hook's JSON from standard input, and bot-sessions wait reads what it records.",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: runE(func(_ []string, _, stderr io.Writer) int {
			return e.runSessionHook(stderr)
		}),
	}
}

// runSessionHook marks the session in the hook's folder ready when a turn
// ends with the step's work done, and unready when the maintainer sends a
// message. Any failure leaves the record as it is and exits 0, so a broken
// hook never traps a session.
func (e *env) runSessionHook(stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "bot-sessions session-hook: %v\n", err)
		return 0
	}
	ev, err := claude.ReadTurnEvent(e.stdin)
	if err != nil {
		return fail(fmt.Errorf("reading the hook input: %v", err))
	}
	var change func(*sessionRecord)
	switch {
	case ev.Prompt():
		at := now()
		change = func(r *sessionRecord) { r.Ready, r.Prompted = false, at }
	case ev.Stop():
		records, err := e.loadSessions()
		if err != nil {
			return fail(err)
		}
		i := recordIndex(records, ev.Cwd)
		if i < 0 {
			return 0
		}
		ready := turnEndsDone(ev.LastMessage) && e.stepDone(records[i], stderr)
		change = func(r *sessionRecord) {
			r.Ready = ready
			// The turn's last message has reached the maintainer, and
			// the step is done, so the wrapper can end the session.
			if ready && len(r.Next) > 0 {
				r.HandOff = true
			}
		}
	default:
		return fail(fmt.Errorf("hook event %q is neither Stop nor UserPromptSubmit", ev.Event))
	}
	if _, err := e.updateRecord(ev.Cwd, change); err != nil {
		return fail(err)
	}
	return 0
}

// mergedPR reports whether a merged pull request has the branch as its
// head. Tests replace it.
var mergedPR = gh.MergedPR

// turnEndsDone reports whether the turn's last message hands the session
// back without a question. A missing message counts as unknown, so the
// session stays unready.
func turnEndsDone(last string) bool {
	// Markdown and quotes can close a question, as in **Proceed?**.
	last = strings.TrimRight(strings.TrimSpace(last), "*_`)]\"'")
	return last != "" && !strings.HasSuffix(last, "?")
}

// stepDone reports whether rec's session finished its step's work. A
// failure counts as unfinished.
func (e *env) stepDone(rec sessionRecord, stderr io.Writer) bool {
	dir := rec.Worktree
	warn := func(err error) bool {
		fmt.Fprintf(stderr, "bot-sessions session-hook: %v\n", err)
		return false
	}
	switch rec.Mode {
	case "draft":
		return rec.Filed
	case "plan":
		worktrees, err := git.WorktreePaths(dir)
		if err != nil {
			return warn(err)
		}
		since := rec.Prompted
		if since.IsZero() {
			since = rec.Started
		}
		// build renames the approved draft to the plan file before it
		// hands off, so either file counts.
		for _, rel := range []string{draftFile(rec.Issue), planFile(rec.Issue)} {
			info, err := os.Stat(filepath.Join(filepath.FromSlash(worktrees[0]), filepath.FromSlash(rel)))
			// Some file systems keep whole seconds.
			if err == nil && !info.ModTime().Before(since.Truncate(time.Second)) {
				return true
			}
		}
		return false
	case "build", "review":
		branch, err := git.Output(dir, "symbolic-ref", "-q", "--short", "HEAD")
		if err != nil || branch == defaultBranch(dir) {
			return false
		}
		// The review-gate hook can keep the turn going, so its checks
		// come first.
		jobs, err := listReviews(dir)
		if err != nil {
			return warn(fmt.Errorf("roborev list: %v", err))
		}
		skipped, err := skippedJobs(dir)
		if err != nil {
			return warn(fmt.Errorf("reading the skipped jobs: %v", err))
		}
		if len(jobs) == 0 || gateReason(jobs, skipped) != "" {
			return false
		}
		if rec.Mode == "build" {
			return true
		}
		reason, err := e.branchGate(dir, jobs, skipped)
		if err != nil {
			return warn(err)
		}
		if reason != "" {
			return false
		}
		merged, err := mergedPR(dir, branch)
		if err != nil {
			return warn(fmt.Errorf("gh pr list: %v", err))
		}
		return merged
	}
	return false
}
