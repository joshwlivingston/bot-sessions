package approvalserver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/git"
)

func TestHistoryTools(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "orders.txt")
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("Get A=1 B=1\nList A=1 B=1\n")
	g := git.Git{}
	for _, args := range [][]string{{"init", "-q"}, {"add", "orders.txt"}, {"-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "filter orders"}} {
		if err := g.Run(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	hash, err := g.Output(dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	fresh := func(mode string, issue int) *fixture {
		f := newFixture(t, mode)
		f.server.issue, f.server.worktree = issue, dir
		return f
	}
	tools, err := fresh("draft", 0).connect(t).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name == "record_evidence" || tool.Name == "query_history" {
			t.Fatal(tool.Name)
		}
	}
	build := fresh("build", 820).connect(t)
	finding := `{"kind":"finding","topic":"orders","input":"A=1 B=2","expected":"B=2","basis":"fixture","entries":[{"method":"Get","path":"orders.txt","first":1,"last":1,"observed":"B=1"},{"method":"List","path":"orders.txt","first":2,"last":2,"observed":"B=1"}]}`
	partial := strings.Split(finding, `},{`)[0] + `}]}`
	for i, raw := range []string{
		finding,
		fmt.Sprintf(`{"kind":"change","topic":"orders","commit":"%s","paths":["orders.txt"],"effect":"filter orders","findings":[1]}`, hash),
		fmt.Sprintf(`{"kind":"test","topic":"orders","revision":"%s","check":"smoke","outcome":"passed","reference":"run 7"}`, hash),
		strings.Replace(partial, "B=1", "B=2", 1),
	} {
		if got, failed := call(t, build, "record_evidence", json.RawMessage(raw)); failed || got != fmt.Sprintf(`{"id":%d}`, i+1) {
			t.Fatal(got)
		}
	}
	if got, failed := call(t, build, "record_evidence", json.RawMessage(strings.TrimSuffix(partial, "}")+`,"replaces":1,"reason":"Get fixed"}`)); !failed || !strings.Contains(got, "every original method") {
		t.Fatal(got)
	}
	q := json.RawMessage(`{"topic":"orders"}`)
	if got, failed := call(t, fresh("review", 821).connect(t), "query_history", q); failed || got != `{"records":[]}` {
		t.Fatal(got)
	}
	review := fresh("review", 820)
	cs := review.connect(t)
	if got, failed := call(t, cs, "query_history", json.RawMessage(`{"id":1,"issue":821}`)); !failed {
		t.Fatal(got)
	}
	got, failed := call(t, cs, "query_history", q)
	for _, want := range []string{"A=1 B=2", "Get", "List", "filter orders", hash, "passed", `"conflict":true`, `"stage":"build"`} {
		if failed || !strings.Contains(got, want) || strings.Contains(got, "superseded") {
			t.Fatal(got)
		}
	}
	write("Get A=1 B=2\nList A=1 B=1\n")
	check := func() {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if (strings.Fields(line)[2] == "B=2") != (i == 0) {
				t.Fatal(line)
			}
		}
	}
	if got, failed := call(t, cs, "query_history", json.RawMessage(`{"id":1,"path":"orders.txt"}`)); failed || !strings.Contains(got, `"changed"`) || !strings.Contains(got, `"conflict":true`) {
		t.Fatal(got)
	}
	check()
	if err := os.WriteFile(filepath.Join(dir, ".git", "bot-sessions", "history.db"), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, failed := call(t, cs, "query_history", q); !failed || !strings.Contains(got, "unavailable") {
		t.Fatal(got)
	}
	check()
	if got, failed := call(t, cs, RunTool, approval.Call{Dir: dir, Command: "bot-sessions merge 4"}); !failed || len(review.ran) != 1 || len(review.forms) != 1 {
		t.Fatal(got)
	}
}
