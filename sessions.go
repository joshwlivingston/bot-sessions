package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// recordIndex finds the record whose worktree holds dir and returns its
// index, or -1 when none does. Claude Code can run a command in a
// subfolder of a worktree.
func (e *env) recordIndex(records []session.Session, dir string) int {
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
func (e *env) updateRecord(dir string, change func(*session.Session)) (found bool, err error) {
	err = e.updateSessions(func(records []session.Session) ([]session.Session, error) {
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
	_, err := e.updateRecord(worktree, func(r *session.Session) {
		// updateRecord also matches a record of an enclosing folder.
		if e.samePath(r.Worktree, worktree) && (r.WrapperPID == 0 || r.WrapperPID == pid) {
			r.WrapperPID, r.AgentPID, r.Error, r.Started = 0, 0, reason, e.now()
		}
	})
	return err
}

// defaultSessionsDir holds the records in the Git common directory, which every
// worktree shares and Git never commits.
func defaultSessionsDir(e *env) (string, error) {
	dir, err := e.commonDir()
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
// change returns. The lock keeps bot-sessions N, the wrappers and prune from
// overwriting each other's changes.
func (e *env) updateSessions(change func([]session.Session) ([]session.Session, error)) error {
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
func (e *env) loadSessions() (records []session.Session, err error) {
	err = e.withSessionsLock(func(dir string) error {
		records, err = readSessions(dir)
		return err
	})
	return records, err
}

// withSessionsLock runs read on the records' folder under the records'
// lock. A missing folder skips read.
func (e *env) withSessionsLock(read func(dir string) error) error {
	dir, err := e.sessionsDir(e)
	if err != nil {
		return err
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	unlock, err := e.lockSessions(dir)
	if err != nil {
		return err
	}
	defer unlock()
	return read(dir)
}

// loadSessionsAndQueue returns the records and the queue, as loadSessions
// and loadQueue do, under one lock.
func (e *env) loadSessionsAndQueue() (records []session.Session, q queueState, err error) {
	err = e.withSessionsLock(func(dir string) error {
		if records, err = readSessions(dir); err != nil {
			return err
		}
		q, err = readQueue(dir)
		return err
	})
	return records, q, err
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

func readSessions(dir string) ([]session.Session, error) {
	path := filepath.Join(dir, sessionsFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var records []session.Session
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	return records, nil
}

func writeSessions(dir string, records []session.Session) error {
	if records == nil {
		records = []session.Session{}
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
	return writeFileAtomic(dir, name, append(data, '\n'))
}

// writeFileAtomic replaces the file name in dir with data, so a reader sees
// either the old file or the whole new one.
func writeFileAtomic(dir, name string, data []byte) (err error) {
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
	if _, err = f.Write(data); err != nil {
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
