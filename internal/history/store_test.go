package history

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/gittest"
)

func TestMain(m *testing.M) { os.Exit(gittest.Run(m.Run)) }

func repository(t *testing.T) Session {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS != "windows" {
		dir = filepath.Join(dir, "repo?name")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "orders.go"), []byte("Get A:1\nList A:1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "orders.go"}, {"-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "init"}} {
		if err := (git.Git{}).Run(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	return Session{820, "build", dir}
}

func read(t *testing.T, s Session) []*record {
	t.Helper()
	db, err := s.open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err := s.load(db)
	if err != nil {
		t.Fatal(err)
	}
	relate(rs)
	return rs
}

func TestIsolation(t *testing.T) {
	s := repository(t)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if id, err := s.Record([]byte(assumption)); err != nil || id != 1 {
				t.Errorf("retry %d: %v", id, err)
			}
		}()
	}
	wg.Wait()
	if _, err := os.Stat(filepath.Join(s.Worktree, ".git", "bot-sessions", "history.db")); err != nil {
		t.Fatal(err)
	}
	other := s
	other.Issue++
	if _, err := other.Record([]byte(strings.TrimSuffix(assumption, "}") + `,"conflicts_with":1}`)); err == nil {
		t.Fatal("cross-issue link")
	}
	if len(read(t, other)) != 0 || len(read(t, repository(t))) != 0 {
		t.Fatal("leaked history")
	}
	other = s
	other.Worktree = filepath.Join(t.TempDir(), "linked")
	if err := (git.Git{}).Run(s.Worktree, "worktree", "add", "--detach", other.Worktree); err != nil {
		t.Fatal(err)
	}
	if rs := read(t, other); len(rs) != 1 || rs[0].Status != "unverified" {
		t.Fatal(rs)
	}
}

func TestSourcesAndCorrections(t *testing.T) {
	s := repository(t)
	path := filepath.Join(s.Worktree, "orders.go")
	data := []byte(strings.Repeat("x", 65536) + "\nlast")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	both := strings.Replace(finding, `}]}`, `},{"method":"List","path":"orders.go","first":2,"last":2,"observed":"B:1"}]}`, 1)
	replace := func(raw string) string { return strings.TrimSuffix(raw, "}") + `,"replaces":1,"reason":"rechecked"}` }
	if _, err := s.Record([]byte(both)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{replace(finding), replace(strings.Replace(both, "A:1", "A:2", 1)), strings.Replace(finding, "orders.go", "../orders.go", 1), strings.Replace(finding, `"last":1`, `"last":3`, 1), strings.Replace(finding, "orders.go", "unknown", 1)} {
		if _, err := s.Record([]byte(bad)); err == nil {
			t.Fatal(bad)
		}
	}
	if _, err := s.Record([]byte(strings.Replace(finding, "B:1", "B:2", 1))); err != nil {
		t.Fatal(err)
	}
	rs := read(t, s)
	if len(rs) != 2 || !rs[0].Conflict || !rs[1].Conflict || rs[0].Superseded {
		t.Fatal(rs)
	}
	if _, err := s.Record([]byte(replace(strings.ReplaceAll(both, "B:1", "B:2")))); err != nil {
		t.Fatal(err)
	}
	change := fmt.Sprintf(`{"kind":"change","topic":"orders","commit":"%s","paths":["orders.go"],"effect":"filter","findings":[1]}`, rs[0].Head)
	if _, err := s.Record([]byte(change)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Record([]byte(strings.Replace(change, "orders.go", "other.go", 1))); err == nil {
		t.Fatal("unchanged path")
	}
	rs = read(t, s)
	if !rs[0].Superseded || len(rs[0].Related) != 3 || rs[3].Related[0] != 1 {
		t.Fatal(rs)
	}
	for _, want := range []string{"current", "changed", "missing", "unreadable"} {
		var err error
		switch want {
		case "changed":
			data[0] = 'y'
			err = os.WriteFile(path, data, 0600)
		case "missing":
			err = os.Remove(path)
		case "unreadable":
			err = os.Mkdir(path, 0700)
		}
		if err != nil {
			t.Fatal(err)
		}
		r := read(t, s)[0]
		r.inspect(s)
		if r.Sources[0] != want || r.Sources[1] != want {
			t.Fatal(r.Sources)
		}
	}
}
