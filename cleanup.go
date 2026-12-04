package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"time"
)

// stdin is a variable so tests can answer the questions that cleanup asks.
var stdin io.Reader = os.Stdin

// newConfirm asks questions on w and reads answers from r. Only y or yes
// counts as yes. One reader serves every question, so input that arrives
// early isn't lost.
func newConfirm(r io.Reader, w io.Writer) func(string) bool {
	lines := bufio.NewReader(r)
	return func(question string) bool {
		fmt.Fprintf(w, "%s [y/N] ", question)
		line, _ := lines.ReadString('\n')
		answer := strings.ToLower(strings.TrimSpace(line))
		return answer == "y" || answer == "yes"
	}
}

// closeSession ends a recorded session and removes its worktree. With kill,
// it first ends the session's wrapper and Claude Code, which closes the tab.
// It asks before removing a worktree that holds uncommitted or unpushed
// work. It returns false when the worktree stays. It leaves alone a session
// that another running process is closing.
func closeSession(root string, rec sessionRecord, kill bool, confirm func(string) bool, stdout io.Writer) (bool, error) {
	found, claimed := false, false
	err := updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
		for i := range records {
			r := &records[i]
			if !samePath(r.Worktree, rec.Worktree) {
				continue
			}
			found = true
			if !r.closing() {
				r.ClosingPID, r.ClosingStarted = os.Getpid(), now()
				rec = *r
				claimed = true
			}
		}
		return records, nil
	})
	switch {
	case err != nil:
		return false, err
	case !found:
		// Cleanup touches only recorded sessions. A missing folder means
		// another process finished closing the session.
		if _, err := os.Stat(rec.Worktree); !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(stdout, "%s has no session record; to remove it, run: git worktree remove \"%s\"\n", rec.Worktree, rec.Worktree)
		}
		return false, nil
	case !claimed:
		fmt.Fprintf(stdout, "left %s to the process that is closing it\n", rec.Worktree)
		return false, nil
	}
	_, statErr := os.Stat(rec.Worktree)
	exists := statErr == nil
	approved := false
	// proceed asks about unsaved work once, and reports whether to go on.
	proceed := func() (bool, error) {
		work, err := unsavedWork(rec.Worktree)
		if err != nil || work == "" || approved {
			return err == nil, err
		}
		if !confirm(fmt.Sprintf("%s has %s. Remove it anyway?", rec.Worktree, work)) {
			fmt.Fprintf(stdout, "kept %s\n", rec.Worktree)
			return false, release(rec.Worktree)
		}
		approved = true
		return true, nil
	}
	if kill && rec.WrapperPID > 0 {
		// Asking first leaves the session running when the answer is no.
		if exists {
			if ok, err := proceed(); !ok {
				return false, err
			}
		}
		if err := endSession(rec); err != nil {
			return false, err
		}
	}
	if exists {
		// Claude Code may have changed files until it ended.
		if ok, err := proceed(); !ok {
			return false, err
		}
		args := []string{"-C", root, "worktree", "remove"}
		if approved {
			args = append(args, "--force")
		}
		if out, err := exec.Command("git", append(args, rec.Worktree)...).CombinedOutput(); err != nil {
			release(rec.Worktree)
			return false, fmt.Errorf("git worktree remove %s: %v: %s", rec.Worktree, err, strings.TrimSpace(string(out)))
		}
		fmt.Fprintf(stdout, "removed %s\n", rec.Worktree)
	}
	return true, updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
		kept := records[:0]
		for _, r := range records {
			if !samePath(r.Worktree, rec.Worktree) {
				kept = append(kept, r)
			}
		}
		return kept, nil
	})
}

// endSession ends a session's Claude Code and its wrapper, which closes the
// tab. Windows Terminal keeps a tab open when its program fails, so on
// Windows only Claude Code's tree is ended: the wrapper then sees the claim
// and exits with status 0. tmux closes a window however its program ends, so
// elsewhere the wrapper's process group is ended.
func endSession(rec sessionRecord) error {
	if goos == "windows" && rec.ClaudePID > 0 {
		if err := killTree(rec.ClaudePID, rec.Started); err != nil {
			return err
		}
		// A wrapper that stays, for example to show an error, is ended too.
		if waitDead(rec.WrapperPID, rec.Started) == nil {
			return nil
		}
	}
	return killTree(rec.WrapperPID, rec.Started)
}

// startGrace is how long a record may wait for its wrapper to start.
const startGrace = 2 * time.Minute

// sessionRunning reports whether the session's wrapper runs, or may still
// be starting.
func sessionRunning(r sessionRecord) bool {
	if r.WrapperPID == 0 {
		return time.Since(r.Started) < startGrace
	}
	return processAlive(r.WrapperPID, r.Started)
}

// release gives up the claim on a session that stays.
func release(worktree string) error {
	return updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
		for i := range records {
			if samePath(records[i].Worktree, worktree) {
				records[i].ClosingPID, records[i].ClosingStarted = 0, time.Time{}
			}
		}
		return records, nil
	})
}

// unsavedWork describes the uncommitted files and the commits that no
// remote branch holds, or returns "" when there are none.
func unsavedWork(worktree string) (string, error) {
	status, err := exec.Command("git", "-C", worktree, "status", "--porcelain").Output()
	if err != nil {
		return "", fmt.Errorf("git status in %s: %v", worktree, err)
	}
	commits, err := exec.Command("git", "-C", worktree, "rev-list", "HEAD", "--not", "--remotes").Output()
	if err != nil {
		return "", fmt.Errorf("git rev-list in %s: %v", worktree, err)
	}
	var parts []string
	if strings.TrimSpace(string(status)) != "" {
		parts = append(parts, "uncommitted changes")
	}
	switch n := len(strings.Fields(string(commits))); n {
	case 0:
	case 1:
		parts = append(parts, "1 unpushed commit")
	default:
		parts = append(parts, fmt.Sprintf("%d unpushed commits", n))
	}
	return strings.Join(parts, " and "), nil
}
