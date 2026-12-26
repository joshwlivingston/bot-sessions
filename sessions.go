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

// defaultSessionsDir holds the lock, the queue and other bot-sessions
// files in the Git common directory, which every worktree shares and Git
// never commits.
func defaultSessionsDir(e *env) (string, error) {
	dir, err := e.commonDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.FromSlash(dir), "bot-sessions"), nil
}

const sessionsLock = "sessions.lock"

// lockTimeout is how long a process waits for another one to release the
// lock. Every holder releases it within milliseconds.
const lockTimeout = 10 * time.Second

// readRecords lists every multiplexer session, and reads the records of
// the main worktree's sessions from their user options. A record without a
// multiplexer session can't exist.
func (e *env) readRecords() (r runner.Runner, root string, infos []runner.Info, records []session.Session, err error) {
	if root, err = e.sessionsRoot(e); err != nil {
		return nil, "", nil, nil, err
	}
	r = e.newRunner(e)
	if infos, err = r.List(""); err != nil {
		return nil, "", nil, nil, err
	}
	for _, info := range infos {
		if e.samePath(info.Options[runner.RootOption], root) {
			records = append(records, session.FromInfo(info))
		}
	}
	return r, root, infos, records, nil
}

// updateSessions loads the records, passes them to change and saves what
// change returns. The lock keeps bot-sessions N, the wrappers and prune from
// overwriting each other's changes. A record that change adds goes to the
// multiplexer session that its wrapper runs in, or to the session that held
// its worktree's record, and is dropped when neither exists. A record that
// change removes leaves its multiplexer session, which ends when it holds a
// failed or exited session.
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
	r, root, infos, records, err := e.readRecords()
	if err != nil {
		return err
	}
	before := map[string]session.Session{}
	for _, rec := range records {
		before[rec.Name] = rec
	}
	records, err = change(slices.Clone(records))
	if err != nil {
		return err
	}
	kept := map[string]bool{}
	for _, rec := range records {
		kept[rec.Name] = rec.Name != ""
	}
	var errs []error
	for _, rec := range records {
		name := rec.Name
		if name == "" {
			if name = e.sessionFor(rec, infos, before, kept, root); name == "" {
				continue
			}
			kept[name] = true
		}
		after := rec.Options()
		old, ok := before[name]
		var oldOptions map[string]string
		if ok {
			oldOptions = old.Options()
		} else {
			after[runner.RootOption] = root
		}
		if changed := session.ChangedOptions(oldOptions, after); len(changed) > 0 {
			errs = append(errs, r.Set(name, changed))
		}
	}
	for _, info := range infos {
		if old, ok := before[info.Name]; ok && !kept[info.Name] {
			errs = append(errs, e.removeRecord(r, info, old))
		}
	}
	return errors.Join(errs...)
}

// sessionFor names the multiplexer session for rec, a record without one:
// the session whose process is rec's wrapper, or this process when rec
// lacks one, and that lacks another root's record, or else the session that held a record for rec's worktree. It
// returns "" when neither exists, or when another record keeps the session.
func (e *env) sessionFor(rec session.Session, infos []runner.Info, before map[string]session.Session, kept map[string]bool, root string) string {
	// A wrapper adds a record without its own process, such as a failed
	// hand-off's.
	pid := rec.WrapperPID
	if pid == 0 {
		pid = os.Getpid()
	}
	for _, info := range infos {
		owner := info.Options[runner.RootOption]
		if info.PanePID == pid && !info.Dead && !kept[info.Name] && (owner == "" || e.samePath(owner, root)) {
			return info.Name
		}
	}
	for name, old := range before {
		if !kept[name] && rec.Worktree != "" && e.samePath(old.Worktree, rec.Worktree) {
			return name
		}
	}
	return ""
}

// removeRecord removes rec's record from info, its multiplexer session. A
// session whose process exited, or that failed to start, ends. Another
// session keeps running without the record, such as a wrapper that runs its
// hand-off command, and ends when its process exits.
func (e *env) removeRecord(r runner.Runner, info runner.Info, rec session.Session) error {
	if info.Dead || rec.Error != "" {
		return r.Kill(info.Name)
	}
	unset := map[string]string{runner.RootOption: ""}
	for k, v := range rec.Options() {
		if v != "" {
			unset[k] = ""
		}
	}
	return r.Set(info.Name, unset)
}

// loadSessions returns the records.
func (e *env) loadSessions() ([]session.Session, error) {
	_, _, _, records, err := e.readRecords()
	return records, err
}

// withSessionsLock runs read on the sessions folder under its lock. A
// missing folder skips read.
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
	locked := false
	err = e.withSessionsLock(func(dir string) error {
		locked = true
		if records, err = e.loadSessions(); err != nil {
			return err
		}
		q, err = readQueue(dir)
		return err
	})
	if err == nil && !locked {
		records, err = e.loadSessions()
	}
	return records, q, err
}

// A new pane can reuse a name across repositories. Keep launches out of
// the gap between checking the session's start time and sending its last byte.
func (e *env) lockPaneNames() (func(), error) {
	dir, err := e.copyDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return e.lockSessions(dir)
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
