package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

// sessionRecord is a session that bot-sessions opened.
type sessionRecord struct {
	Issue int    `json:"issue"`
	Mode  string `json:"mode"`
	// WrapperPID is the bot-sessions session process that runs Claude Code
	// in the session's tab. It stays 0 until the wrapper starts.
	WrapperPID int    `json:"wrapperPid"`
	ClaudePID  int    `json:"claudePid"`
	Worktree   string `json:"worktree"`
	// Started follows the creation of the wrapper and Claude Code, because
	// the PID checks reject a process created after it.
	Started time.Time `json:"started"`
	// ClosingPID is the process that is cleaning up the session, and
	// ClosingStarted is when it claimed the session. Another process leaves
	// the session alone while that process runs.
	ClosingPID     int       `json:"closingPid,omitempty"`
	ClosingStarted time.Time `json:"closingStarted,omitzero"`
	// Filed is true after a draft session files an issue, and FiledIssues
	// lists the issues that it filed.
	Filed       bool  `json:"filed,omitempty"`
	FiledIssues []int `json:"filedIssues,omitempty"`
	// Ready is true while the session has finished its step's work and
	// waits for the maintainer. Prompted is when the maintainer last sent
	// the session a message.
	Ready    bool      `json:"ready,omitempty"`
	Prompted time.Time `json:"prompted,omitzero"`
	// Next holds the arguments of a bot-sessions command that ran inside
	// the session and replaces it. The session's wrapper runs the command
	// after Claude Code exits. HandOff is true once a turn that ends with
	// the session ready has ended after Next was recorded, and stays true
	// after the wrapper takes Next.
	Next    []string `json:"next,omitempty"`
	HandOff bool     `json:"handOff,omitempty"`
	// Restarted is true once restart, run inside the session, has opened
	// the tab that replaces it. The review gate then lets the session's turn
	// end without a branch review of HEAD. The new session's record starts
	// without it.
	Restarted bool `json:"restarted,omitempty"`
	// Error is why the session failed to start. A record with an error
	// blocks no command, and the next wrapper's claim clears it.
	Error string `json:"error,omitempty"`
}

// sessionModes lists the modes that session accepts.
var sessionModes = []string{"plan", "build", "review", "draft"}

// known reports whether the record's mode is one of sessionModes. continue
// leaves out a record with another mode, which an older bot-sessions wrote.
func (r sessionRecord) known() bool {
	return slices.Contains(sessionModes, r.Mode)
}

// label names the session's issue as #N, or a draft session by its
// worktree's folder, such as draft-1.
func (r sessionRecord) label() string {
	if r.Mode == "draft" {
		return filepath.Base(r.Worktree)
	}
	return fmt.Sprintf("#%d", r.Issue)
}

// closing reports whether a running process is cleaning up the session.
func (r sessionRecord) closing() bool {
	return r.ClosingPID != 0 && runner.Alive(r.ClosingPID, r.ClosingStarted)
}

// recordIndex finds the record whose worktree holds dir and returns its
// index, or -1 when none does. Claude Code can run a command in a
// subfolder of a worktree.
func (e *env) recordIndex(records []sessionRecord, dir string) int {
	for d := filepath.Clean(dir); ; {
		for i, r := range records {
			if e.samePath(r.Worktree, d) {
				return i
			}
		}
		parent := filepath.Dir(d)
		if parent == d {
			return -1
		}
		d = parent
	}
}

// updateRecord passes the record whose worktree holds dir to change, and
// saves it. found is false when dir lies outside every record's worktree.
func (e *env) updateRecord(dir string, change func(*sessionRecord)) (found bool, err error) {
	err = e.updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
		i := e.recordIndex(records, dir)
		if found = i >= 0; found {
			change(&records[i])
		}
		return records, nil
	})
	return found, err
}

// failRecord marks the session in worktree as failed to start, with reason.
// It leaves a record alone that another wrapper holds, which pid, the
// caller's own wrapper process or 0, doesn't name. That session may still
// run. Started becomes the time of the failure, so launch can tell it from
// an older failure.
func (e *env) failRecord(worktree string, pid int, reason string) error {
	_, err := e.updateRecord(worktree, func(r *sessionRecord) {
		// updateRecord also matches a record of an enclosing folder.
		if e.samePath(r.Worktree, worktree) && (r.WrapperPID == 0 || r.WrapperPID == pid) {
			r.WrapperPID, r.ClaudePID, r.Error, r.Started = 0, 0, reason, e.now()
		}
	})
	return err
}

// defaultSessionsDir holds the records in the Git common directory, which every
// worktree shares and Git never commits.
func defaultSessionsDir(e *env) (string, error) {
	dir, err := e.git.CommonDir(e.dir)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.FromSlash(dir), "bot-sessions"), nil
}

const (
	sessionsFile = "sessions.json"
	sessionsLock = "sessions.lock"
)

// lockTimeout is how long a process waits for another one to release the
// lock. Every holder releases it within milliseconds.
const lockTimeout = 10 * time.Second

// updateSessions loads the records, passes them to change and saves what
// change returns. The lock keeps continue, the wrappers and prune from
// overwriting each other's changes.
func (e *env) updateSessions(change func([]sessionRecord) ([]sessionRecord, error)) error {
	dir, err := e.sessionsDir(e)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	unlock, err := e.lockSessions(dir)
	if err != nil {
		return err
	}
	defer unlock()
	records, err := readSessions(dir)
	if err != nil {
		return err
	}
	records, err = change(records)
	if err != nil {
		return err
	}
	return writeSessions(dir, records)
}

// loadSessions returns the records. A missing file means there are none.
// It takes the lock too, because Windows refuses to rename a file over one
// that another process has open.
func (e *env) loadSessions() ([]sessionRecord, error) {
	dir, err := e.sessionsDir(e)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	unlock, err := e.lockSessions(dir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return readSessions(dir)
}

// lockSessions waits for the lock file's lock. The file stays in place, and
// the system frees the lock when its holder exits, so a crash never leaves
// the records locked.
func (e *env) lockSessions(dir string) (func(), error) {
	path := filepath.Join(dir, sessionsLock)
	deadline := time.Now().Add(e.lockTimeout)
	for {
		unlock, busy, err := tryLock(path)
		if !busy {
			return unlock, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("%s is still locked after %s by another bot-sessions command", path, e.lockTimeout)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func readSessions(dir string) ([]sessionRecord, error) {
	path := filepath.Join(dir, sessionsFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var records []sessionRecord
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	return records, nil
}

func writeSessions(dir string, records []sessionRecord) error {
	if records == nil {
		records = []sessionRecord{}
	}
	return writeJSONFile(dir, sessionsFile, records)
}

// writeJSONFile renames a temporary file into place, so a reader never sees
// half a file.
func writeJSONFile(dir, name string, v any) (err error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, name+"-*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if _, err = f.Write(append(data, '\n')); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}
