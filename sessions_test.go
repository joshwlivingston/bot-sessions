package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func setSessionsDir(t *testing.T, e *env) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bot-sessions")
	e.sessionsDir = func(*env) (string, error) { return dir, nil }
	// The folder stands in for the main worktree that the records belong
	// to.
	e.sessionsRoot = func(*env) (string, error) { return dir, nil }
	return dir
}

// addRecord starts a fake multiplexer session that holds rec, and returns
// the session's name.
func addRecord(t *testing.T, e *env, rec session.Session) string {
	t.Helper()
	root, err := e.sessionsRoot(e)
	if err != nil {
		t.Fatal(err)
	}
	f := fakeRunnerOf(t, e)
	options := map[string]string{runner.RootOption: root}
	for k, v := range rec.Options() {
		if v != "" {
			options[k] = v
		}
	}
	name := rec.Name
	if name == "" {
		name = runner.SessionName(root, "record", f.all(t))
	}
	f.add(t, runner.Info{Name: name, Options: options})
	return name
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
	want.Name = addRecord(t, e, want)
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
	root := setSessionsDir(t, e)
	const writers, each = 2, 20
	for n := 1; n <= writers*each; n++ {
		addRecord(t, e, session.Session{Issue: n, Mode: "plan", Worktree: filepath.Join(root, strconv.Itoa(n))})
	}
	var wg sync.WaitGroup
	errs := make(chan error, writers*each)
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				errs <- e.updateSessions(func(r []session.Session) ([]session.Session, error) {
					for j := range r {
						if r[j].Issue == w*each+i+1 {
							r[j].Mode = "build"
						}
					}
					return r, nil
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
	built := 0
	for _, r := range got {
		if r.Mode == "build" {
			built++
		}
	}
	if len(got) != writers*each || built != writers*each {
		t.Errorf("got %d records, %d in build mode, want %d of each", len(got), built, writers*each)
	}
}

func TestSessionsDropRecordsWithoutAMultiplexerSession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	setSessionsDir(t, e)
	err := e.updateSessions(func(r []session.Session) ([]session.Session, error) {
		return append(r, session.Session{Issue: 12, Mode: "plan", Worktree: "w", WrapperPID: 41}), nil
	})
	if got, lerr := e.loadSessions(); err != nil || lerr != nil || len(got) != 0 {
		t.Errorf("records = %+v, %v, %v, want none", got, err, lerr)
	}
}

func TestSessionsRemoveRecords(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	root := setSessionsDir(t, e)
	f := fakeRunnerOf(t, e)
	running := addRecord(t, e, session.Session{Issue: 12, Mode: "plan", Worktree: filepath.Join(root, "12")})
	failed := addRecord(t, e, session.Session{Issue: 14, Mode: "plan", Worktree: filepath.Join(root, "14"), Error: "boom"})
	if err := e.updateSessions(func([]session.Session) ([]session.Session, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	infos := f.all(t)
	if len(infos) != 1 || infos[0].Name != running || len(infos[0].Options) != 0 {
		t.Errorf("sessions = %+v, want only %s without options", infos, running)
	}
	if !slices.Contains(f.calls, "kill "+failed) || slices.Contains(f.calls, "kill "+running) {
		t.Errorf("calls = %q, want only %s killed", f.calls, failed)
	}
}

func TestSessionThatEndsWithoutBotSessionsLeavesNoRecord(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	root := setSessionsDir(t, e)
	f := fakeRunnerOf(t, e)
	name := addRecord(t, e, session.Session{Issue: 12, Mode: "plan", Worktree: filepath.Join(root, "12")})
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].Name != name {
		t.Fatalf("records = %+v, %v, want the session in %s", records, err, name)
	}
	// The multiplexer session ends with its process.
	if err := f.update(func(infos []runner.Info) []runner.Info { return nil }); err != nil {
		t.Fatal(err)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 0 {
		t.Errorf("records = %+v, %v, want none", records, err)
	}
}

func TestFailedStartKeepsItsSession(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	root := setSessionsDir(t, e)
	f := fakeRunnerOf(t, e)
	wt := filepath.Join(root, "12")
	f.add(t, runner.Info{Name: "app#12", PanePID: os.Getpid(), Options: map[string]string{runner.RootOption: root, "issue": "12", "mode": "plan", "worktree": wt, "wrapper-pid": strconv.Itoa(os.Getpid())}})
	if err := e.failRecord(wt, os.Getpid(), "boom"); err != nil {
		t.Fatal(err)
	}
	if !e.keepOnExit() {
		t.Fatal("keepOnExit = false for the wrapper's own session")
	}
	infos := f.all(t)
	if len(infos) != 1 || infos[0].Options[runner.RemainOnExit] != "on" || infos[0].Options["error"] != "boom" {
		t.Fatalf("sessions = %+v, want app#12 kept with its error", infos)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].Error != "boom" || e.sessionRunning(records[0]) {
		t.Errorf("records = %+v, %v, want #12 failed", records, err)
	}
	if err := e.dropRecord(wt); err != nil {
		t.Fatal(err)
	}
	if got := f.all(t); len(got) != 0 || !slices.Contains(f.calls, "kill app#12") {
		t.Errorf("sessions = %+v and calls %q after the record's removal, want app#12 killed", got, f.calls)
	}
	control := testEnv(t, t.TempDir())
	setSessionsDir(t, control)
	if control.keepOnExit() {
		t.Error("keepOnExit = true outside a multiplexer session")
	}
	// A wrapper that would replace another session lacks a record.
	fakeRunnerOf(t, control).add(t, runner.Info{Name: "app#12-2", PanePID: os.Getpid()})
	if !control.keepOnExit() {
		t.Error("keepOnExit = false in the wrapper's own session")
	}
	if infos := fakeRunnerOf(t, control).all(t); len(infos) != 1 || infos[0].Options[runner.RemainOnExit] != "" {
		t.Errorf("sessions = %+v, want app#12-2 left to end with its wrapper", infos)
	}
}
