package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/roborev"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// runSessionHookWith runs session-hook with input as its JSON, and returns
// its stderr and the records afterward.
func runSessionHookWith(t *testing.T, e *env, input string) (string, []session.Session) {
	t.Helper()
	e.stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"session-hook"}, &stdout, &stderr); code != 0 || stdout.Len() != 0 {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	return stderr.String(), records
}

func turnInput(event, cwd, last string) string {
	data, _ := json.Marshal(map[string]any{"hook_event_name": event, "cwd": cwd, "last_assistant_message": last})
	return string(data)
}

// stopReady adds rec, runs the Stop hook from a subfolder of rec's worktree
// with last as the turn's last message, and returns whether rec became
// ready.
func stopReady(t *testing.T, e *env, rec session.Session, last string) bool {
	t.Helper()
	setSessionsDir(t, e)
	addRecord(t, e, rec)
	stderr, records := runSessionHookWith(t, e, turnInput("Stop", filepath.Join(rec.Worktree, "docs"), last))
	if stderr != "" {
		t.Errorf("stderr = %q", stderr)
	}
	return records[0].Ready()
}

func TestSessionHookDraft(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	wt := t.TempDir()
	for _, tc := range []struct {
		name  string
		filed bool
		last  string
		want  bool
	}{
		{"filed", true, "Filed #9.", true},
		{"unfiled", false, "#7 covers the message.", true},
		{"unfiled with a question", false, "#7 covers the message. Shall I draft another?", false},
		{"question", true, "Filed #9. Shall I draft another?\n", false},
		{"question in markdown", true, "Filed #9. **Shall I draft another?**", false},
		{"question in parentheses", true, "Filed #9. (Shall I draft another?)", false},
		{"missing message", true, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := stopReady(t, e, withState(session.Session{Mode: "draft", Worktree: wt}, recordState{filed: tc.filed}), tc.last); got != tc.want {
				t.Errorf("ready = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSessionHookPlan(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	root := gateRepo(t, e, "main")
	if err := os.MkdirAll(filepath.Join(root, "plans"), 0o755); err != nil {
		t.Fatal(err)
	}
	started := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	plan := filepath.Join(root, "plans", "14.draft.md")
	writeFile(t, plan, "# Plan")
	for _, tc := range []struct {
		name     string
		written  time.Time
		prompted time.Time
		want     bool
	}{
		{"written after start", started.Add(time.Minute), time.Time{}, true},
		{"written before start", started.Add(-time.Minute), time.Time{}, false},
		{"written after the last message", started.Add(2 * time.Minute), started.Add(time.Minute), true},
		{"written before the last message", started.Add(time.Minute), started.Add(2 * time.Minute), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.Chtimes(plan, tc.written, tc.written); err != nil {
				t.Fatal(err)
			}
			rec := withState(session.Session{Issue: 14, Mode: "plan", Worktree: root, Started: started}, recordState{prompted: tc.prompted})
			if got := stopReady(t, e, rec, "Here is the plan."); got != tc.want {
				t.Errorf("ready = %v, want %v", got, tc.want)
			}
		})
	}
	t.Run("missing plan", func(t *testing.T) {
		if got := stopReady(t, e, session.Session{Issue: 15, Mode: "plan", Worktree: root, Started: started}, "Done."); got {
			t.Error("ready = true, want false")
		}
	})
	for _, tc := range []struct {
		name    string
		written time.Time
		want    bool
	}{
		{"plan file saved after start", started.Add(time.Minute), true},
		{"plan file saved before start", started.Add(-time.Minute), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := filepath.Join(root, "plans", "16.md")
			writeFile(t, saved, "# Plan")
			if err := os.Chtimes(saved, tc.written, tc.written); err != nil {
				t.Fatal(err)
			}
			if got := stopReady(t, e, session.Session{Issue: 16, Mode: "plan", Worktree: root, Started: started}, "Done."); got != tc.want {
				t.Errorf("ready = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSessionHookBuild(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, tc := range []struct {
		name, branch, jobs, skipped string
		closed, want                bool
	}{
		{"every review closed", "feat/x", `[{"id":6,"status":"done","closed":true}]`, "", false, true},
		{"review open", "feat/x", `[{"id":6,"status":"done","closed":true},{"id":7,"status":"done","closed":false}]`, "", false, false},
		{"review running", "feat/x", `[{"id":7,"status":"running"}]`, "", false, false},
		{"review failed", "feat/x", `[{"id":6,"status":"done","closed":true},{"id":7,"status":"failed"}]`, "", false, false},
		{"failed review skipped", "feat/x", `[{"id":6,"status":"done","closed":true},{"id":7,"status":"failed"}]`, "7\n", false, true},
		{"no reviews", "feat/x", `[]`, "", false, false},
		{"default branch", "main", `[{"id":6,"status":"done","closed":true}]`, "", false, false},
		{"default branch with a closed issue", "main", `[]`, "", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := gateRepo(t, e, tc.branch)
			if tc.skipped != "" {
				writeFile(t, filepath.Join(dir, ".git", "bot-sessions-skipped-jobs"), tc.skipped)
			}
			e.listReviews = func(*env, string, ...string) ([]roborev.Job, error) { return decodeJobs(t, tc.jobs), nil }
			states := map[int]string{14: "OPEN"}
			if tc.closed {
				states[14] = "CLOSED"
			}
			setIssueStates(t, e, states)
			if got := stopReady(t, e, session.Session{Issue: 14, Mode: "build", Worktree: dir}, "Run bot-sessions review 14."); got != tc.want {
				t.Errorf("ready = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestStepChecksMergedLocalCopyFails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e := testEnv(t, dir)
	e.mergedPR = func(_ *env, _, _ string) (bool, error) {
		return false, errors.New("database is locked")
	}
	merged, err := (&stepChecks{e: e}).Merged(dir, "feat/x")
	want := "reading feat/x's merged pull request from the local copy: database is locked"
	if merged || err == nil || err.Error() != want {
		t.Errorf("Merged = %v, %v, want false, %q", merged, err, want)
	}
}

func TestSessionHookReview(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, tc := range []struct {
		name, jobs   string
		merged       bool
		branchReview bool
		want         bool
	}{
		{"merged", `[{"id":6,"status":"done","closed":true}]`, true, true, true},
		{"unmerged", `[{"id":6,"status":"done","closed":true}]`, false, true, false},
		{"branch review open", `[{"id":6,"status":"done","closed":false}]`, true, true, false},
		{"branch review missing", `[{"id":6,"status":"done","closed":true}]`, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := gateRepo(t, e, "feat/x")
			jobs := tc.jobs
			if tc.branchReview {
				head := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
				jobs = strings.Replace(jobs, `"id":6,`, `"id":6,"git_ref":"`+branchReviewRef(head)+`",`, 1)
				jobs = strings.TrimSuffix(jobs, "]") + `,{"id":7,"status":"done","closed":true,"git_ref":"` + prReviewRef(head) + `"}]`
			}
			e.listReviews = func(*env, string, ...string) ([]roborev.Job, error) { return decodeJobs(t, jobs), nil }
			e.mergedPR = func(_ *env, _, branch string) (bool, error) {
				if branch != "feat/x" {
					t.Errorf("e.mergedPR(e, %q), want feat/x", branch)
				}
				return tc.merged, nil
			}
			if got := stopReady(t, e, session.Session{Issue: 14, Mode: "review", Worktree: dir}, "#15 is merged."); got != tc.want {
				t.Errorf("ready = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSessionHookPromptClearsReady(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	setSessionsDir(t, e)
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return at }
	wt, other := t.TempDir(), t.TempDir()
	addRecord(t, e, withState(session.Session{Mode: "draft", Worktree: wt}, recordState{ready: true}))
	addRecord(t, e, withState(session.Session{Mode: "draft", Worktree: other}, recordState{ready: true}))
	_, records := runSessionHookWith(t, e, turnInput("UserPromptSubmit", wt, ""))
	if records[0].Ready() || !records[0].Prompted().Equal(at) || !records[1].Ready() {
		t.Errorf("records = %+v, want only the first cleared, prompted at %v", records, at)
	}
}

func TestSessionHookLeavesRecordsOnFailure(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	wt := t.TempDir()
	for _, tc := range []struct{ name, input, stderr string }{
		{"broken input", `{"cwd": `, "bot-sessions session-hook: reading the hook input: "},
		{"unknown event", turnInput("SessionStart", wt, ""), "bot-sessions session-hook: hook event \"SessionStart\" is neither Stop nor UserPromptSubmit\n"},
		{"no record", turnInput("UserPromptSubmit", t.TempDir(), ""), ""},
		{"no record at stop", turnInput("Stop", t.TempDir(), "Done."), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := setSessionsDir(t, e)
			addRecord(t, e, withState(session.Session{Mode: "draft", Worktree: wt}, recordState{ready: true}))
			before := readFile(t, filepath.Join(dir, "fake-multiplexer.json"))
			stderr, _ := runSessionHookWith(t, e, tc.input)
			if !strings.HasPrefix(stderr, tc.stderr) || (tc.stderr == "") != (stderr == "") {
				t.Errorf("stderr = %q, want it to start with %q", stderr, tc.stderr)
			}
			if after := readFile(t, filepath.Join(dir, "fake-multiplexer.json")); after != before {
				t.Errorf("records changed:\n%s\nwant\n%s", after, before)
			}
		})
	}
}

func TestSessionHookStopMarksHandOff(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	wt := t.TempDir()
	for _, tc := range []struct {
		name  string
		filed bool
		last  string
		next  []string
		want  bool
	}{
		{"ready with a next command", true, "Filed #50.", []string{"plan", "50"}, true},
		{"unfiled hands off", false, "Filed #50.", []string{"plan", "50"}, true},
		{"question", true, "Filed #50. Shall I draft another?", []string{"plan", "50"}, false},
		{"no next command", true, "Filed #50.", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setSessionsDir(t, e)
			addRecord(t, e, withState(session.Session{Mode: "draft", Worktree: wt}, recordState{filed: tc.filed, next: tc.next}))
			_, records := runSessionHookWith(t, e, turnInput("Stop", wt, tc.last))
			if got := records[0].HandedOff(); got != tc.want {
				t.Errorf("handOff = %v, want %v", got, tc.want)
			}
			if !slices.Equal(records[0].Next(), tc.next) {
				t.Errorf("next = %q, want %q", records[0].Next(), tc.next)
			}
		})
	}
}

func codexTurn(t *testing.T, e *env, input string) (session.Session, string) {
	t.Helper()
	e.stdin = strings.NewReader(input)
	var out, diag bytes.Buffer
	if code := e.run([]string{"session-hook", "--codex"}, &out, &diag); code != 0 || diag.Len() != 0 {
		t.Fatalf("session-hook: %d, %s", code, diag.String())
	}
	records, err := e.loadSessions()
	if err != nil || len(records) != 1 {
		t.Fatalf("records %v: %v", records, err)
	}
	var result struct{ Decision, Reason string }
	if out.Len() != 0 && (json.Unmarshal(out.Bytes(), &result) != nil || result.Decision != "block" || result.Reason == "") {
		t.Fatalf("unexpected output %s", out.String())
	}
	return records[0], result.Reason
}

func TestCodexPlanTurns(t *testing.T) {
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "main")
	t.Setenv(worktreeEnv, dir)
	waitRecords(t, e, session.Session{Agent: "codex", Issue: 14, Mode: "plan", Worktree: dir})
	setIssueStates(t, e, map[int]string{14: "OPEN"})
	if err := os.MkdirAll(filepath.Join(dir, "plans"), 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan")
	done := turnInput("Stop", t.TempDir(), "Ready.")
	check := func(input string, want bool) {
		t.Helper()
		if rec, reason := codexTurn(t, e, input); rec.Ready() != want || reason != "" {
			t.Fatalf("%s: ready %v, reason %q", input, rec.Ready(), reason)
		}
	}
	for _, input := range []string{turnInput("Stop", dir, "**Proceed?**"), `{"hook_event_name":"Stop"}`, `{"hook_event_name":"Stop","last_assistant_message":null}`} {
		check(done, true)
		check(input, false)
	}
	check(done, true)
	checkWait(t, e, []string{"14", "--timeout", "1s"}, 0, "#14 plan session is ready\n", "")
	e.now = func() time.Time { return time.Now().Add(time.Minute) }
	check(turnInput("UserPromptSubmit", dir, ""), false)
	check(done, false)
}

func TestCodexHookWorktreeFlag(t *testing.T) {
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "main")
	t.Setenv(worktreeEnv, "")
	waitRecords(t, e, session.Session{Agent: "codex", Issue: 14, Mode: "plan", Worktree: dir})
	setIssueStates(t, e, map[int]string{14: "OPEN"})
	if err := os.MkdirAll(filepath.Join(dir, "plans"), 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan")
	done := turnInput("Stop", t.TempDir(), "Ready.")
	var stdout, stderr bytes.Buffer
	e.stdin = strings.NewReader(done)
	if code := e.run([]string{"session-hook", "--codex"}, &stdout, &stderr); code != 0 || stderr.String() != "bot-sessions session-hook: "+agent.ErrNoWorktree.Error()+"\n" {
		t.Fatalf("without the flag: exit %d, stderr %q, want %v", code, stderr.String(), agent.ErrNoWorktree)
	}
	records, err := e.loadSessions()
	if err != nil || len(records) != 1 || records[0].Ready() {
		t.Fatalf("without the flag: records %v, %v, want one unready record", records, err)
	}
	e.stdin = strings.NewReader(done)
	stderr.Reset()
	if code := e.run([]string{"session-hook", "--codex", "--worktree", dir}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("with the flag: exit %d, stderr %q", code, stderr.String())
	}
	if records, err = e.loadSessions(); err != nil || len(records) != 1 || !records[0].Ready() {
		t.Errorf("with the flag: records %v, %v, want the session ready", records, err)
	}
}

func TestCodexReviewStops(t *testing.T) {
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "feat/x")
	t.Setenv(worktreeEnv, dir)
	waitRecords(t, e, session.Session{Agent: "codex", Issue: 14, Mode: "build", Worktree: dir})
	setIssueStates(t, e, map[int]string{14: "OPEN"})
	merged := false
	e.mergedPR = func(*env, string, string) (bool, error) { return merged, nil }
	var jobs []roborev.Job
	e.listReviews = func(*env, string, ...string) ([]roborev.Job, error) { return jobs, nil }
	stop := func(want string, ready bool) {
		t.Helper()
		rec, reason := codexTurn(t, e, turnInput("Stop", dir, "Done."))
		if rec.Ready() != ready || (want == "") != (reason == "") || !strings.Contains(reason, want) {
			t.Fatalf("ready %v, reason %q, want %v, %q", rec.Ready(), reason, ready, want)
		}
	}
	jobs = []roborev.Job{{ID: 1, Status: "running"}}
	stop("Job 1 is running", false)
	jobs[0].StartedAt = time.Now().Add(-stuckAfter)
	stop("Job 1 has stayed running", false)
	if rec, reason := codexTurn(t, e, turnInput("Stop", dir, "Job 1 is running.")); rec.Ready() || reason != "" {
		t.Fatalf("named stuck job: ready %v, blocked %q", rec.Ready(), reason)
	}
	jobs[0].StartedAt = time.Time{}
	jobs[0].Status = "done"
	stop("Job 1 is done and open", false)
	if rec, reason := codexTurn(t, e, turnInput("Stop", dir, "**Accept the finding?**")); rec.Ready() || reason != "" {
		t.Fatalf("question ready %v, blocked %q", rec.Ready(), reason)
	}
	stop("Job 1 is done and open", false)
	jobs[0].Closed = true
	stop("", true)
	codexTurn(t, e, turnInput("UserPromptSubmit", dir, ""))
	if _, err := e.updateRecord(dir, func(r *session.Session) { r.Mode = "review" }); err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	diff := roborev.Job{ID: 2, GitRef: branchReviewRef(head), Status: "done", Closed: true}
	pr := roborev.Job{ID: 3, GitRef: prReviewRef(head), Status: "done", Closed: true}
	jobs = []roborev.Job{diff}
	stop("lacks a branch review", false)
	jobs = []roborev.Job{pr}
	stop("lacks a branch review", false)
	jobs = []roborev.Job{diff, pr}
	jobs[0].Status, jobs[1].Status = "failed", "failed"
	jobs[0].Closed, jobs[1].Closed = false, false
	writeFile(t, filepath.Join(dir, ".git", "bot-sessions-skipped-jobs"), "2\n")
	stop("Job 3 failed", false)
	jobs[1] = pr
	stop("", false)
	jobs[0] = diff
	stop("", false)
	merged = true
	stop("", true)
	checkWait(t, e, []string{"14", "--timeout", "1s"}, 0, "#14 review session is ready\n", "")
	codexTurn(t, e, turnInput("UserPromptSubmit", dir, ""))
	commitAll(t, dir, "fix")
	stop("lacks a branch review", false)
	if _, err := e.updateRecord(dir, func(r *session.Session) { r.SetRestarted(true) }); err != nil {
		t.Fatal(err)
	}
	merged = false
	stop("", false)
}

func TestCodexThreadName(t *testing.T) {
	e := testEnv(t, t.TempDir())
	dir := gateRepo(t, e, "main")
	draft := filepath.Join(dir, ".bot-sessions", "worktrees", "draft-3")
	mustGit(t, dir, "worktree", "add", "--detach", draft)
	repo := filepath.Base(dir)
	var renames []string
	var fail error
	e.renameThread = func(wt, id, name string) error {
		renames = append(renames, wt+"|"+id+"|"+name)
		return fail
	}
	stop := `{"hook_event_name":"Stop","session_id":"019a-thread","last_assistant_message":"Ready?"}`
	run := func(args ...string) string {
		t.Helper()
		e.stdin = strings.NewReader(stop)
		var out, diag bytes.Buffer
		if code := e.run(append([]string{"session-hook"}, args...), &out, &diag); code != 0 {
			t.Fatalf("session-hook: %d, %s", code, diag.String())
		}
		return diag.String()
	}
	for _, tc := range []struct {
		rec  session.Session
		want string
	}{
		{session.Session{Agent: "codex", Issue: 14, Mode: "build", Worktree: dir}, dir + "|019a-thread|" + repo + "/14 (build)"},
		{session.Session{Agent: "codex", Mode: "draft", Worktree: draft}, draft + "|019a-thread|" + repo + "/draft-3 (draft)"},
	} {
		renames = nil
		t.Setenv(worktreeEnv, tc.rec.Worktree)
		setSessionsDir(t, e)
		addRecord(t, e, tc.rec)
		if diag := run("--codex"); diag != "" || !slices.Equal(renames, []string{tc.want}) {
			t.Fatalf("%s: renames %q, stderr %q, want %q", tc.rec.Mode, renames, diag, tc.want)
		}
	}
	renames = nil
	data, _ := json.Marshal(map[string]string{"hook_event_name": "Stop", "session_id": "019a-thread", "cwd": draft, "last_assistant_message": "Ready?"})
	stop = string(data)
	if diag := run(); diag != "" || len(renames) != 0 {
		t.Fatalf("Claude Code Stop renamed %q, stderr %q", renames, diag)
	}
	fail = errors.New("no rollout found")
	setSessionsDir(t, e)
	addRecord(t, e, session.Session{Agent: "codex", Issue: 14, Mode: "plan", Worktree: dir})
	if err := os.MkdirAll(filepath.Join(dir, "plans"), 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "plans", "14.draft.md"), "# Plan")
	stop = `{"hook_event_name":"Stop","session_id":"019a-thread","last_assistant_message":"Ready."}`
	if diag := run("--codex"); diag != "bot-sessions session-hook: renaming the Codex thread: no rollout found\n" {
		t.Fatalf("stderr %q", diag)
	}
	records, err := e.loadSessions()
	if err != nil || len(records) != 1 || !records[0].Ready() {
		t.Fatalf("records %+v, error %v, want the plan session ready", records, err)
	}
}

func TestSessionHookRemindsHandOff(t *testing.T) {
	for _, args := range [][]string{{"session-hook"}, {"session-hook", "--codex"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			e := testEnv(t, t.TempDir())
			root := gateRepo(t, e, "main")
			t.Setenv(worktreeEnv, root)
			addRecord(t, e, session.Session{Issue: 14, Mode: "plan", Worktree: root, Started: time.Now()})
			stop := func(event, last string) (session.Session, string) {
				t.Helper()
				e.stdin = strings.NewReader(turnInput(event, root, last))
				var out, diag bytes.Buffer
				if code := e.run(args, &out, &diag); code != 0 || diag.Len() != 0 {
					t.Fatalf("exit code = %d, stderr = %q", code, diag.String())
				}
				records, err := e.loadSessions()
				if err != nil || len(records) != 1 {
					t.Fatalf("records %v: %v", records, err)
				}
				var result struct{ Decision, Reason string }
				if out.Len() != 0 && (json.Unmarshal(out.Bytes(), &result) != nil || result.Decision != "block") {
					t.Fatalf("stdout = %s", out.String())
				}
				return records[0], result.Reason
			}
			// A temporary folder can hold a space, such as one under C:\Users\Jo Smith.
			dir := root
			if strings.Contains(dir, " ") {
				dir = `"` + dir + `"`
			}
			command := "bot-sessions -C " + dir + " build 14"
			shown := "The plan is ready.\n\n```\n" + command + "\n```\n"
			if _, reason := stop("Stop", "Next, run "+command+"."); reason != "" {
				t.Errorf("the command in prose blocked the turn: %q", reason)
			}
			if _, reason := stop("Stop", "```\n"+command+"\n```\n\nShall I run it?"); reason != "" {
				t.Errorf("a question after the command blocked the turn: %q", reason)
			}
			rec, reason := stop("Stop", shown)
			if rec.Ready() || rec.Next() != nil {
				t.Errorf("reminded record: ready %v, next %q", rec.Ready(), rec.Next())
			}
			assertGolden(t, "handoff-stop-reason", strings.ReplaceAll(reason, dir, "<root>"))
			if rec, reason := stop("Stop", shown); reason != "" || rec.Worktree != root || rec.Next() != nil {
				t.Errorf("second end of the turn: reason %q, worktree %q, next %q", reason, rec.Worktree, rec.Next())
			}
			stop("UserPromptSubmit", "")
			if _, reason := stop("Stop", shown); reason == "" {
				t.Error("the turn after a prompt passed without a reminder")
			}
			stop("UserPromptSubmit", "")
			plan := filepath.Join(root, "plans", "14.draft.md")
			if err := os.MkdirAll(filepath.Dir(plan), 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, plan, "# Plan")
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(plan, later, later); err != nil {
				t.Fatal(err)
			}
			if _, err := e.updateRecord(root, func(r *session.Session) { r.RecordNext([]string{"build", "14"}) }); err != nil {
				t.Fatal(err)
			}
			if rec, reason := stop("Stop", shown); reason != "" || !rec.HandedOff() {
				t.Errorf("approved hand-off: reason %q, handed off %v", reason, rec.HandedOff())
			}
		})
	}
}

func TestHandOffBlocks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, block string
		want        bool
	}{
		{"build with -C", `bot-sessions -C C:\projects\app build 60`, true},
		{"quoted -C with a space", `bot-sessions -C "C:\Program Files\app" build 60`, true},
		{"quoted program with a space", `& 'C:\Program Files\bot-sessions\bot-sessions.exe' end 16`, true},
		{"call operator without a space", "&bot-sessions end 16", true},
		{"next step", "bot-sessions 60", true},
		{"end after another line", "cd x\nbot-sessions end 16", true},
		{"git -C", "git -C C:/projects/bot-sessions log --oneline -3", false},
		{"merge", "bot-sessions merge 60", false},
		{"status", "bot-sessions -C C:/x status", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := handOffBlocks("Next:\n\n```\n" + tc.block + "\n```\n"); (len(got) == 1) != tc.want {
				t.Errorf("handOffBlocks = %q, want a hand-off %v", got, tc.want)
			}
		})
	}
}
