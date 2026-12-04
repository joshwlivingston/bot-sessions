package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// sessionRecord is a session that bot-sessions start opened.
type sessionRecord struct {
	Issue int    `json:"issue"`
	Mode  string `json:"mode"`
	// WrapperPID is the bot-sessions session process that runs Claude Code
	// in the session's tab. It stays 0 until the wrapper starts.
	WrapperPID int       `json:"wrapperPid"`
	ClaudePID  int       `json:"claudePid"`
	Worktree   string    `json:"worktree"`
	Started    time.Time `json:"started"`
	// Closing tells the wrapper that another process is cleaning up the
	// session.
	Closing bool `json:"closing,omitempty"`
}

// sessionsDir holds the records in the Git common directory, which every
// worktree shares and Git never commits. Tests replace it.
var sessionsDir = func() (string, error) {
	out, err := exec.Command("git", "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if errors.Is(err, exec.ErrNotFound) {
		return "", errors.New("git is not installed or not on PATH")
	}
	if err != nil {
		return "", errors.New("not inside a Git repository")
	}
	return filepath.Join(filepath.FromSlash(strings.TrimSpace(string(out))), "bot-sessions"), nil
}

const (
	sessionsFile = "sessions.json"
	sessionsLock = "sessions.lock"
)

// lockTimeout is how long a process waits for another one to release the
// lock. Every holder releases it within milliseconds.
var lockTimeout = 10 * time.Second

// updateSessions loads the records, passes them to change and saves what
// change returns. The lock keeps start, the wrappers and prune from
// overwriting each other's changes.
func updateSessions(change func([]sessionRecord) ([]sessionRecord, error)) error {
	dir, err := sessionsDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	unlock, err := lockSessions(dir)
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
func loadSessions() ([]sessionRecord, error) {
	dir, err := sessionsDir()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	unlock, err := lockSessions(dir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return readSessions(dir)
}

// lockSessions takes the lock by creating the lock file, which fails while
// another process holds it. The file holds the holder's PID, so a lock left
// by a process that died is taken over.
func lockSessions(dir string) (func(), error) {
	path := filepath.Join(dir, sessionsLock)
	deadline := time.Now().Add(lockTimeout)
	for {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			_, err = fmt.Fprint(f, os.Getpid())
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				os.Remove(path)
				return nil, err
			}
			return func() { os.Remove(path) }, nil
		}
		// Windows denies access to a lock file whose holder is still deleting it.
		busy := errors.Is(err, fs.ErrPermission)
		if !busy && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if !busy && stale(path) {
			os.Remove(path)
			continue
		}
		if time.Now().After(deadline) {
			if busy {
				return nil, err
			}
			return nil, fmt.Errorf("%s is still locked after %s; if no bot-sessions command is running, delete it", path, lockTimeout)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// staleLockAge is the age after which lockSessions checks the lock's holder.
// Reading a younger lock could keep its holder from deleting it, because
// Windows refuses to delete a file that another process has open.
const staleLockAge = 2 * time.Second

// stale reports whether the lock file is old and names a process that has
// ended.
func stale(path string) bool {
	info, err := os.Stat(path)
	if err != nil || time.Since(info.ModTime()) < staleLockAge {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(string(data))
	return err == nil && !processAlive(pid, time.Time{})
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

// writeSessions renames a temporary file into place, so a reader never sees
// half a file.
func writeSessions(dir string, records []sessionRecord) (err error) {
	if records == nil {
		records = []sessionRecord{}
	}
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, sessionsFile+"-*.tmp")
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
	return os.Rename(f.Name(), filepath.Join(dir, sessionsFile))
}
