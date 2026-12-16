package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

func setSessionsDir(t *testing.T, e *env) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bot-sessions")
	e.sessionsDir = func(*env) (string, error) { return dir, nil }
	return dir
}

func addRecord(t *testing.T, e *env, rec sessionRecord) {
	t.Helper()
	err := e.updateSessions(func(r []sessionRecord) ([]sessionRecord, error) {
		return append(r, rec), nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSessionsRoundTrip(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := setSessionsDir(t, e)
	want := sessionRecord{
		Issue:          12,
		Mode:           "plan",
		WrapperPID:     100,
		ClaudePID:      101,
		Worktree:       filepath.Join("repo", ".claude", "worktrees", "issue-12"),
		Started:        time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		ClosingPID:     102,
		ClosingStarted: time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC),
	}
	addRecord(t, e, want)
	got, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []sessionRecord{want}) {
		t.Errorf("records = %+v, want %+v", got, want)
	}
	assertNoTempFiles(t, dir)
}

func TestSessionsMissingFile(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := setSessionsDir(t, e)
	got, err := e.loadSessions()
	if err != nil || len(got) != 0 {
		t.Errorf("records = %+v, err = %v, want none", got, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("loadSessions created %s: %v", dir, err)
	}
}

func TestSessionsConcurrentWriters(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	setSessionsDir(t, e)
	const writers, each = 2, 20
	var wg sync.WaitGroup
	errs := make(chan error, writers*each)
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				errs <- e.updateSessions(func(r []sessionRecord) ([]sessionRecord, error) {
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
	got, err := e.loadSessions()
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
