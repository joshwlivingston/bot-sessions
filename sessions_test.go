package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func setSessionsDir(t *testing.T, e *env) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bot-sessions")
	e.sessionsDir = func(*env) (string, error) { return dir, nil }
	return dir
}

func addRecord(t *testing.T, e *env, rec session.Session) {
	t.Helper()
	err := e.updateSessions(func(r []session.Session) ([]session.Session, error) {
		return append(r, rec), nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// recordState is a record's hand-over state and a draft session's filed
// issues, which change only through Session's methods.
type recordState struct {
	ready, handOff, restarted, filed bool
	prompted                         time.Time
	next                             []string
	filedIssues                      []int
}

// withState returns r with st, set through Session's methods. A ready
// record with a next command always hands off.
func withState(r session.Session, st recordState) session.Session {
	if !st.prompted.IsZero() {
		r.Prompt(st.prompted)
	}
	if st.filed || len(st.filedIssues) > 0 {
		d := session.Draft{Session: &r}
		d.MarkFiled(0, false)
		for _, n := range st.filedIssues {
			d.MarkFiled(n, true)
		}
	}
	r.SetRestarted(st.restarted)
	if st.handOff && len(st.next) == 0 {
		wrapper, claude := r.WrapperPID, r.AgentPID
		r.RecordNext([]string{"end"})
		r.TakeNext()
		r.WrapperPID, r.AgentPID = wrapper, claude
	}
	if len(st.next) > 0 {
		r.RecordNext(st.next)
		if st.handOff {
			r.EndTurn(true)
		}
	}
	r.EndTurn(st.ready)
	return r
}

// handOffTurn ends a turn that hands r off, and keeps r's readiness.
func handOffTurn(r *session.Session) {
	ready := r.Ready()
	r.EndTurn(true)
	r.EndTurn(ready)
}

// isFiled reports whether draft session r filed an issue.
func isFiled(r session.Session) bool {
	return session.Draft{Session: &r}.Filed()
}

// filedOf lists the issues that draft session r filed.
func filedOf(r session.Session) []int {
	return session.Draft{Session: &r}.FiledIssues()
}

func TestSessionsRoundTrip(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	dir := setSessionsDir(t, e)
	want := session.Session{
		Issue:          12,
		Mode:           "plan",
		WrapperPID:     100,
		AgentPID:       101,
		Worktree:       filepath.Join("repo", ".bot-sessions", "worktrees", "issue-12"),
		Started:        time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		ClosingPID:     102,
		ClosingStarted: time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC),
	}
	addRecord(t, e, want)
	got, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []session.Session{want}) {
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
				errs <- e.updateSessions(func(r []session.Session) ([]session.Session, error) {
					return append(r, session.Session{Issue: w*each + i + 1}), nil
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
