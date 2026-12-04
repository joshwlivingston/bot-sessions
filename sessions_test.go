package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"
)

func setSessionsDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bot-sessions")
	old := sessionsDir
	t.Cleanup(func() { sessionsDir = old })
	sessionsDir = func() (string, error) { return dir, nil }
	return dir
}

func addRecord(t *testing.T, rec sessionRecord) {
	t.Helper()
	err := updateSessions(func(r []sessionRecord) ([]sessionRecord, error) {
		return append(r, rec), nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSessionsRoundTrip(t *testing.T) {
	dir := setSessionsDir(t)
	want := sessionRecord{
		Issue:      12,
		Mode:       "plan",
		WrapperPID: 100,
		ClaudePID:  101,
		Worktree:   filepath.Join("repo", ".claude", "worktrees", "issue-12"),
		Started:    time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Closing:    true,
	}
	addRecord(t, want)
	got, err := loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []sessionRecord{want}) {
		t.Errorf("records = %+v, want %+v", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, sessionsLock)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("lock file left behind: %v", err)
	}
	assertNoTempFiles(t, dir)
}

func TestSessionsMissingFile(t *testing.T) {
	dir := setSessionsDir(t)
	got, err := loadSessions()
	if err != nil || len(got) != 0 {
		t.Errorf("records = %+v, err = %v, want none", got, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("loadSessions created %s: %v", dir, err)
	}
}

func TestSessionsConcurrentWriters(t *testing.T) {
	setSessionsDir(t)
	const writers, each = 2, 20
	var wg sync.WaitGroup
	errs := make(chan error, writers*each)
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				errs <- updateSessions(func(r []sessionRecord) ([]sessionRecord, error) {
					return append(r, sessionRecord{Issue: w*each + i + 1}), nil
				})
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int]bool{}
	for _, r := range got {
		seen[r.Issue] = true
	}
	if len(got) != writers*each || len(seen) != writers*each {
		t.Errorf("got %d records with %d issues, want %d", len(got), len(seen), writers*each)
	}
}

func TestSessionsLockTimeout(t *testing.T) {
	dir := setSessionsDir(t)
	oldTimeout := lockTimeout
	lockTimeout = 50 * time.Millisecond
	t.Cleanup(func() { lockTimeout = oldTimeout })
	addRecord(t, sessionRecord{Issue: 1})
	lock := filepath.Join(dir, sessionsLock)
	writeFile(t, lock, strconv.Itoa(os.Getpid()))
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	_, err := loadSessions()
	want := filepath.Join(dir, sessionsLock) + " is still locked after 50ms; if no bot-sessions command is running, delete it"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestSessionsTakesOverLockOfDeadProcess(t *testing.T) {
	dir := setSessionsDir(t)
	addRecord(t, sessionRecord{Issue: 1})
	dead := helperCommand("exit")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(dir, sessionsLock)
	writeFile(t, lock, strconv.Itoa(dead.Process.Pid))
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	got, err := loadSessions()
	if err != nil || len(got) != 1 || got[0].Issue != 1 {
		t.Errorf("records = %+v, err = %v, want issue 1", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, sessionsLock)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("lock file left behind: %v", err)
	}
}
