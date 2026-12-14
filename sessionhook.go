package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/spf13/cobra"
)

func newSessionHookCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "session-hook",
		Short:  "record whether a session is ready for the next step",
		Long:   "record whether a session is ready for the next step\n\nClaude Code runs this command as a Stop hook and as a UserPromptSubmit hook. It reads the hook's JSON from standard input, and bot-sessions wait reads what it records.",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: runE(func(_ []string, _, stderr io.Writer) int {
			return runSessionHook(stderr)
		}),
	}
}

// runSessionHook marks the session in the hook's folder ready when a turn
// ends with the step's work done, and not ready when the maintainer sends a
// message. Any failure leaves the record as it is and exits 0, so a broken
// hook never traps a session.
func runSessionHook(stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "bot-sessions session-hook: %v\n", err)
		return 0
	}
	ev, err := claude.ReadTurnEvent(stdin)
	if err != nil {
		return fail(fmt.Errorf("reading the hook input: %v", err))
	}
	var change func(*sessionRecord)
	switch ev.Event {
	case "UserPromptSubmit":
		at := now()
		change = func(r *sessionRecord) { r.Ready, r.Prompted = false, at }
	case "Stop":
		records, err := loadSessions()
		if err != nil {
			return fail(err)
		}
		i := recordIndex(records, ev.Cwd)
		if i < 0 {
			return 0
		}
		ready := turnEndsDone(ev.LastMessage) && stepDone(records[i], stderr)
		change = func(r *sessionRecord) { r.Ready = ready }
	default:
		return fail(fmt.Errorf("hook event %q is neither Stop nor UserPromptSubmit", ev.Event))
	}
	if _, err := updateRecord(ev.Cwd, change); err != nil {
		return fail(err)
	}
	return 0
}

// runGhIn runs gh in dir and returns its output. Tests replace it.
var runGhIn = func(dir string, args ...string) ([]byte, error) {
	return gh.Output(dir, nil, args...)
}

// turnEndsDone reports whether the turn's last message hands the session
// back without a question. A missing message counts as unknown, so the
// session stays not ready.
func turnEndsDone(last string) bool {
	// Markdown and quotes can close a question, as in **Proceed?**.
	last = strings.TrimRight(strings.TrimSpace(last), "*_`)]\"'")
	return last != "" && !strings.HasSuffix(last, "?")
}

// stepDone reports whether rec's session finished its step's work. A
// failure counts as not done.
func stepDone(rec sessionRecord, stderr io.Writer) bool {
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
		info, err := os.Stat(filepath.Join(filepath.FromSlash(worktrees[0]), filepath.FromSlash(draftFile(rec.Issue))))
		if err != nil {
			return false
		}
		since := rec.Prompted
		if since.IsZero() {
			since = rec.Started
		}
		// Some file systems keep whole seconds.
		return !info.ModTime().Before(since.Truncate(time.Second))
	case "build", "review":
		branch, err := git.Output(dir, "symbolic-ref", "-q", "--short", "HEAD")
		if err != nil || branch == defaultBranch(dir) {
			return false
		}
		// The review-gate hook can keep the turn going, so its checks
		// come first.
		jobs, err := branchJobs(dir)
		if err != nil {
			return warn(fmt.Errorf("roborev list: %v", err))
		}
		if len(jobs) == 0 || gateReason(jobs) != "" {
			return false
		}
		if rec.Mode == "build" {
			return true
		}
		head, err := git.Output(dir, "rev-parse", "HEAD")
		if err != nil {
			return warn(fmt.Errorf("git rev-parse HEAD: %v", err))
		}
		status, err := git.Output(dir, "status", "--porcelain")
		if err != nil {
			return warn(fmt.Errorf("git status: %v", err))
		}
		if branchGateReason(jobs, head, status != "") != "" {
			return false
		}
		out, err := runGhIn(dir, "pr", "list", "--head", branch, "--state", "merged", "--json", "number", "--jq", "length")
		if err != nil {
			return warn(fmt.Errorf("gh pr list: %v", err))
		}
		n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
		return n > 0
	}
	return false
}
