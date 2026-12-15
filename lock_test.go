package main

import (
	"bufio"
	"path/filepath"
	"testing"
	"time"
)

func shortLockTimeout(t *testing.T) {
	t.Helper()
	old := lockTimeout
	lockTimeout = 50 * time.Millisecond
	t.Cleanup(func() { lockTimeout = old })
}

func TestSessionsLockTimeout(t *testing.T) {
	e := testEnv(t, t.TempDir())
	dir := setSessionsDir(t)
	shortLockTimeout(t)
	addRecord(t, e, sessionRecord{Issue: 1})
	unlock, err := lockSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	_, err = e.loadSessions()
	want := filepath.Join(dir, sessionsLock) + " is still locked after 50ms by another bot-sessions command"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestSessionsLockFreedWhenHolderDies(t *testing.T) {
	e := testEnv(t, t.TempDir())
	dir := setSessionsDir(t)
	shortLockTimeout(t)
	addRecord(t, e, sessionRecord{Issue: 1})
	holder := helperCommand("lock", filepath.Join(dir, sessionsLock))
	out, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		holder.Process.Kill()
		holder.Wait()
	})
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "locked\n" {
		t.Fatalf("holder printed %q, %v", line, err)
	}
	if _, err := e.loadSessions(); err == nil {
		t.Fatal("loadSessions succeeded while the holder runs")
	}
	holder.Process.Kill()
	holder.Wait()
	got, err := e.loadSessions()
	if err != nil || len(got) != 1 || got[0].Issue != 1 {
		t.Errorf("records = %+v, err = %v, want issue 1", got, err)
	}
}
