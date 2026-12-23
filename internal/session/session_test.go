package session

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRecordFromRelease(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("testdata", "v0.4.1-alpha.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSpace(strings.ReplaceAll(string(data), "\r", ""))
	var records []Session
	if err := json.Unmarshal(data, &records); err != nil {
		t.Fatal(err)
	}
	r := records[0]
	if !r.Ready() || !r.HandedOff() || !r.Restarted() || !reflect.DeepEqual(r.Next(), []string{"review", "12"}) {
		t.Errorf("hand-over state = %v %v %v %q", r.Ready(), r.HandedOff(), r.Restarted(), r.Next())
	}
	if got := r.Prompted(); !got.Equal(time.Date(2026, 11, 30, 10, 1, 0, 0, time.UTC)) {
		t.Errorf("Prompted() = %v", got)
	}
	d := Draft{&r}
	if !d.Filed() || !reflect.DeepEqual(d.FiledIssues(), []int{14, 15}) {
		t.Errorf("filed = %v %v", d.Filed(), d.FiledIssues())
	}
	if records[1].Error == "" || records[1].Ready() {
		t.Errorf("second record = %+v", records[1])
	}
	got, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("marshaled records:\n%s\nwant:\n%s", got, want)
	}
}

func TestRecordDropsContinueFromNext(t *testing.T) {
	t.Parallel()
	for next, want := range map[string][]string{
		`["continue","42"]`: {"42"},
		`["review","42"]`:   {"review", "42"},
	} {
		var r Session
		if err := json.Unmarshal([]byte(`{"next":`+next+`}`), &r); err != nil {
			t.Fatal(err)
		}
		if got := r.Next(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Next() = %q, want %q", next, got, want)
		}
	}
}

func TestHandOverMethods(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	base := func() *Session {
		return &Session{Issue: 7, Mode: "plan", WrapperPID: 1, AgentPID: 2, Worktree: "w", Started: at}
	}

	s := base()
	s.EndTurn(true)
	s.Prompt(at)
	if s.Ready() || !s.Prompted().Equal(at) || s.HandedOff() {
		t.Errorf("after Prompt: ready %v, prompted %v, handOff %v", s.Ready(), s.Prompted(), s.HandedOff())
	}

	s = base()
	s.EndTurn(true)
	if !s.Ready() || s.HandedOff() {
		t.Errorf("EndTurn(true) without next: ready %v, handOff %v", s.Ready(), s.HandedOff())
	}

	s = base()
	if !s.RecordNext([]string{"build", "7"}) {
		t.Fatal("RecordNext refused the first command")
	}
	if s.RecordNext([]string{"end", "7"}) {
		t.Error("RecordNext recorded a second command")
	}
	if got := s.Next(); !reflect.DeepEqual(got, []string{"build", "7"}) {
		t.Errorf("Next() = %q", got)
	}
	s.EndTurn(false)
	if s.HandedOff() {
		t.Error("an unready turn handed off")
	}
	s.EndTurn(true)
	if !s.HandedOff() {
		t.Error("a ready turn with a next command kept the session")
	}
	if got := s.TakeNext(); !reflect.DeepEqual(got, []string{"build", "7"}) {
		t.Errorf("TakeNext() = %q", got)
	}
	if s.Next() != nil || !s.HandedOff() || s.WrapperPID != 0 || s.AgentPID != 0 || s.Issue != 7 || s.Worktree != "w" {
		t.Errorf("after TakeNext: %+v", *s)
	}

	s = base()
	s.SetRestarted(true)
	if !s.Restarted() || s.Ready() || s.Next() != nil {
		t.Errorf("after SetRestarted(true): %+v", *s)
	}
	s.SetRestarted(false)
	if s.Restarted() {
		t.Error("SetRestarted(false) kept the mark")
	}

	d := Draft{&Session{Mode: "draft"}}
	d.MarkFiled(12, false)
	d.MarkFiled(13, true)
	if !d.Filed() || !reflect.DeepEqual(d.FiledIssues(), []int{13}) {
		t.Errorf("filed = %v %v", d.Filed(), d.FiledIssues())
	}
}

func TestSteps(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		s           *Session
		hasIssue    bool
		title       string
		prompt      string
		describe    string
		hooks       []string
		next        []string
		filesIssues bool
	}{
		{New("/r/app", 2, "draft"), false, "app/draft-2 (draft)", "", "a draft session", nil, []string{"5"}, true},
		{New("/r/app", 5, "plan"), true, "app/5 (plan)", "plan 5", "the plan session for #5", nil, []string{"5"}, false},
		{New("/r/app", 5, "build"), true, "app/5 (build)", "build 5", "the build session for #5", []string{"p review-gate"}, []string{"5"}, false},
		{New("/r/app", 5, "review"), true, "app/5 (review)", "review 5", "the review session for #5", []string{"p review-gate --branch"}, []string{"5"}, false},
		{New("/r/app", 0, "setup"), false, "app (setup)", "", "a setup session", nil, nil, false},
	} {
		t.Run(tc.s.Mode, func(t *testing.T) {
			st := tc.s.Step()
			if st == nil {
				t.Fatal("Step() = nil")
			}
			got := []any{st.HasIssue(), st.Title("app"), st.FirstPrompt(), st.Describe(), st.StopHooks("p"), st.NextCommand([]string{"build", "5"}), st.FilesIssues()}
			want := []any{tc.hasIssue, tc.title, tc.prompt, tc.describe, tc.hooks, tc.next, tc.filesIssues}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
	if _, ok := Lookup("start"); ok {
		t.Error("Lookup accepted an older release's mode")
	}
	if st, ok := Lookup("draft"); !ok || !st.FilesIssues() {
		t.Error("Lookup(draft) lacks the draft step")
	}
	if New("/r/app", 3, "draft").HasIssue() || !New("/r/app", 3, "plan").HasIssue() || !(Session{Issue: 3, Mode: "start"}).HasIssue() {
		t.Error("HasIssue: want false for draft and true for plan and an older release's mode")
	}
	if l := New("/r/app", 3, "draft").Label(); l != "draft-3" {
		t.Errorf("draft Label() = %q", l)
	}
	if l := New("/r/app", 3, "plan").Label(); l != "#3" {
		t.Errorf("plan Label() = %q", l)
	}
	if s := (Session{Worktree: "/r/app"}); s.HasIssue() || s.Known() || s.Label() != "app" || !s.InPlace() {
		t.Errorf("a session without a mode: HasIssue() = %v, Known() = %v, Label() = %q, InPlace() = %v; want false, false, app, true", s.HasIssue(), s.Known(), s.Label(), s.InPlace())
	}
	if s := New("/r/app", 0, "setup"); s.HasIssue() || !s.Known() || s.Label() != "app" || !s.InPlace() {
		t.Errorf("a setup session: HasIssue() = %v, Known() = %v, Label() = %q, InPlace() = %v; want false, true, app, true", s.HasIssue(), s.Known(), s.Label(), s.InPlace())
	}
	if New("/r/app", 3, "draft").InPlace() || New("/r/app", 3, "plan").InPlace() {
		t.Error("InPlace: want false for draft and plan")
	}
	for mode, want := range map[string]*Session{
		"draft":  {Mode: "draft", Worktree: filepath.Join("/r", ".bot-sessions", "worktrees", "draft-3")},
		"review": {Issue: 3, Mode: "review", Worktree: filepath.Join("/r", ".bot-sessions", "worktrees", "issue-3")},
		"start":  {Issue: 3, Mode: "start", Worktree: filepath.Join("/r", ".bot-sessions", "worktrees", "issue-3")},
	} {
		if got := New("/r", 3, mode); !reflect.DeepEqual(got, want) {
			t.Errorf("New(%s) = %+v, want %+v", mode, got, want)
		}
	}
}

func TestReplaces(t *testing.T) {
	t.Parallel()
	var got []string
	for _, mode := range []string{"draft", "plan", "build", "review"} {
		st, _ := Lookup(mode)
		for _, prev := range []string{"draft", "plan", "build", "review", "start"} {
			if st.Replaces(prev) {
				got = append(got, mode+" replaces "+prev)
			}
		}
	}
	want := []string{"build replaces plan", "review replaces build"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

type fakeEnds struct{ closed, sessions []int }

func (f fakeEnds) Closed(n int) bool     { return slices.Contains(f.closed, n) }
func (f fakeEnds) HasSession(n int) bool { return slices.Contains(f.sessions, n) }

func TestOver(t *testing.T) {
	t.Parallel()
	filed := func(n ...int) *Session {
		s := New("/r/app", 1, "draft")
		for _, i := range n {
			s.Step().(Draft).MarkFiled(i, true)
		}
		return s
	}
	ends := fakeEnds{closed: []int{7}, sessions: []int{8}}
	readyDraft := New("/r/app", 1, "draft")
	readyDraft.ready = true
	for _, tc := range []struct {
		name   string
		s      *Session
		issues []int
		reason string
		over   bool
	}{
		{"draft that filed nothing", New("/r/app", 1, "draft"), nil, "draft session that filed no issue", false},
		{"ready draft that filed nothing", readyDraft, nil, "draft session that filed no issue", true},
		{"draft whose filed issues are closed or have sessions", filed(7, 8), []int{7, 8}, "draft session; each filed issue has a session or is closed", true},
		{"draft with an open filed issue", filed(7, 9), []int{7, 9}, "draft session; each filed issue has a session or is closed", false},
		{"build of a closed issue", New("/r/app", 7, "build"), []int{7}, "the issue is closed", true},
		{"plan of an open issue", New("/r/app", 9, "plan"), []int{9}, "the issue is closed", false},
		{"setup", New("/r/app", 0, "setup"), nil, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reason, over := tc.s.Step().Over(ends)
			if got := tc.s.Step().Issues(); !reflect.DeepEqual(got, tc.issues) || reason != tc.reason || over != tc.over {
				t.Errorf("Issues() = %v, Over() = %q %v, want %v %q %v", got, reason, over, tc.issues, tc.reason, tc.over)
			}
		})
	}
}

type fakeChecks struct {
	changed, reviewed, branchReviewed, merged, hasBranch, closed bool
	branch                                                       string
	since                                                        time.Time
	saved, asked                                                 int
	err, closedErr                                               error
}

func (f *fakeChecks) PlanChanged(_ string, _ int, since time.Time) (bool, error) {
	f.since = since
	return f.changed, f.err
}
func (f *fakeChecks) Branch(string) string                 { return f.branch }
func (f *fakeChecks) CommitsReviewed(string) (bool, error) { return f.reviewed, f.err }
func (f *fakeChecks) BranchReviewed(string) (bool, error)  { return f.branchReviewed, nil }
func (f *fakeChecks) Merged(string, string) (bool, error)  { return f.merged, nil }
func (f *fakeChecks) SaveApproved(n int) error             { f.saved = n; return f.err }
func (f *fakeChecks) HasBranch(string) (bool, error)       { return f.hasBranch, nil }
func (f *fakeChecks) IssueClosed(_ string, n int) (bool, error) {
	f.asked = n
	return f.closed, f.closedErr
}

func TestDone(t *testing.T) {
	t.Parallel()
	started := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	plan := New("/r", 4, "plan")
	plan.Started = started
	f := &fakeChecks{changed: true}
	if ok, err := plan.Step().Done(f); !ok || err != nil || !f.since.Equal(started) {
		t.Errorf("plan Done = %v, %v, since %v", ok, err, f.since)
	}
	prompted := started.Add(time.Hour)
	plan.Prompt(prompted)
	if ok, _ := plan.Step().Done(&fakeChecks{}); ok {
		t.Error("plan without a changed draft is done")
	}
	closed := &fakeChecks{closed: true}
	if ok, err := plan.Step().Done(closed); !ok || err != nil || closed.asked != 4 {
		t.Errorf("plan with a closed issue: Done = %v, %v, asked about #%d", ok, err, closed.asked)
	}
	if _, _ = plan.Step().Done(f); !f.since.Equal(prompted) {
		t.Errorf("plan Done checked since %v, want %v", f.since, prompted)
	}

	build := New("/r", 4, "build").Step()
	for _, tc := range []struct {
		name string
		f    fakeChecks
		want bool
	}{
		{"detached", fakeChecks{reviewed: true}, false},
		{"detached with a closed issue", fakeChecks{closed: true}, true},
		{"before its reviews", fakeChecks{branch: "feat/x"}, false},
		{"before its reviews with a closed issue", fakeChecks{branch: "feat/x", closed: true}, true},
		{"after its reviews", fakeChecks{branch: "feat/x", reviewed: true}, true},
	} {
		if got, _ := build.Done(&tc.f); got != tc.want {
			t.Errorf("build %s: Done = %v, want %v", tc.name, got, tc.want)
		}
	}
	failed := &fakeChecks{branch: "feat/x", err: errors.New("roborev list: boom")}
	if ok, err := build.Done(failed); ok || err == nil || err.Error() != "roborev list: boom" {
		t.Errorf("build with a failing roborev: %v, %v", ok, err)
	}
	lookup := &fakeChecks{closedErr: errors.New("gh: boom")}
	if ok, err := build.Done(lookup); ok || err == nil || err.Error() != "gh: boom" {
		t.Errorf("detached build with a failing issue lookup: %v, %v", ok, err)
	}

	review := New("/r", 4, "review").Step()
	for _, tc := range []struct {
		name string
		f    fakeChecks
		want bool
	}{
		{"before its branch review", fakeChecks{branch: "feat/x", reviewed: true, merged: true}, false},
		{"before merge", fakeChecks{branch: "feat/x", reviewed: true, branchReviewed: true}, false},
		{"before merge with a closed issue", fakeChecks{branch: "feat/x", reviewed: true, branchReviewed: true, closed: true}, true},
		{"after merge", fakeChecks{branch: "feat/x", reviewed: true, branchReviewed: true, merged: true}, true},
	} {
		if got, _ := review.Done(&tc.f); got != tc.want {
			t.Errorf("review %s: Done = %v, want %v", tc.name, got, tc.want)
		}
	}

	draft := New("/r", 1, "draft")
	if ok, _ := draft.Step().Done(nil); !ok {
		t.Error("draft before filing isn't done")
	}

	if ok, err := New("/r", 0, "setup").Step().Done(nil); ok || err != nil {
		t.Errorf("setup Done = %v, %v, want false", ok, err)
	}
}

func TestPrepare(t *testing.T) {
	t.Parallel()
	f := &fakeChecks{}
	if err := New("/r", 9, "build").Step().Prepare(f); err != nil || f.saved != 9 {
		t.Errorf("build Prepare = %v, saved #%d", err, f.saved)
	}
	err := New("/r", 9, "review").Step().Prepare(&fakeChecks{})
	if err == nil || !strings.Contains(err.Error(), "#9 has no branch") {
		t.Errorf("review Prepare on a detached worktree = %v", err)
	}
	if err := New("/r", 9, "review").Step().Prepare(&fakeChecks{hasBranch: true}); err != nil {
		t.Errorf("review Prepare on a branch = %v", err)
	}
	if err := New("/r", 9, "plan").Step().Prepare(nil); err != nil {
		t.Errorf("plan Prepare = %v", err)
	}
}

func TestDenyIssueCreate(t *testing.T) {
	t.Parallel()
	if got := DenyIssueCreate("draft"); got != "" {
		t.Errorf("DenyIssueCreate(draft) = %q, want none", got)
	}
	want := `Only a session that bot-sessions draft opens can file an issue. Run bot-sessions draft "<the finding>", or bot-sessions draft --file <path>, and keep working.`
	for _, mode := range []string{"plan", "build", "review", "release", "setup", "", "unknown"} {
		if got := DenyIssueCreate(mode); got != want {
			t.Errorf("DenyIssueCreate(%q) = %q, want %q", mode, got, want)
		}
	}
}

var update = flag.Bool("update", false, "rewrite testdata/*.golden")

func TestRelease(t *testing.T) {
	t.Parallel()
	root := filepath.Join("/r", "app")
	s := NewRelease(root, "v1.2.0")
	if want := filepath.Join(root, filepath.FromSlash(WorktreesFolder), "release-v1.2.0"); s.Worktree != want || s.Issue != 0 {
		t.Errorf("NewRelease = %+v, want worktree %s", s, want)
	}
	st := s.Step()
	if _, ok := st.(Release); !ok {
		t.Fatalf("Step() = %T, want Release", st)
	}
	got := []any{st.HasIssue(), s.HasIssue(), st.Title("app"), s.Label(), st.Describe(), st.FirstPrompt(), st.StopHooks("p"), st.FilesIssues(), st.Replaces("build"), st.Issues(), st.Dir(root, 7)}
	want := []any{false, false, "app/release-v1.2.0 (release)", "release-v1.2.0", "the release session for v1.2.0", "", []string{"p review-gate"}, false, false, []int(nil), s.Worktree}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if reason, over := st.Over(fakeEnds{}); over || reason != "" {
		t.Errorf("Over = %q, %v, want the session to stay", reason, over)
	}
	for _, tc := range []struct {
		name string
		f    fakeChecks
		want bool
	}{
		{"detached", fakeChecks{reviewed: true}, false},
		{"before its reviews", fakeChecks{branch: "chore/release-v1.2.0"}, false},
		{"after its reviews", fakeChecks{branch: "chore/release-v1.2.0", reviewed: true}, true},
	} {
		if got, _ := st.Done(&tc.f); got != tc.want {
			t.Errorf("release %s: Done = %v, want %v", tc.name, got, tc.want)
		}
	}
	if b := ReleaseBranch("v1.2.0"); b != "chore/release-v1.2.0" {
		t.Errorf("ReleaseBranch = %q", b)
	}
}

func TestTagPrompt(t *testing.T) {
	t.Parallel()
	got := Release{NewRelease("/r/app", "v1.2.0")}.TagPrompt("/r/app", "upstream", "o/app")
	got = strings.ReplaceAll(got, ReleaseDir("/r/app", "v1.2.0"), "/r/app/.bot-sessions/worktrees/release-v1.2.0")
	path := filepath.Join("testdata", "tag-prompt.golden")
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s mismatch\n--- got\n%s\n--- want\n%s", path, got, want)
	}
}

func TestAgentRecord(t *testing.T) {
	t.Parallel()
	data, err := json.Marshal(Session{Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	var s Session
	if err := json.Unmarshal(data, &s); err != nil || s.Agent != "codex" {
		t.Errorf("agent = %q, error %v", s.Agent, err)
	}
}

func TestModelRecord(t *testing.T) {
	t.Parallel()
	data, err := json.Marshal(Session{Agent: "codex", Model: "gpt-5", Effort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	var s Session
	if err := json.Unmarshal(data, &s); err != nil || s.Model != "gpt-5" || s.Effort != "high" {
		t.Errorf("model = %q, effort = %q, error %v", s.Model, s.Effort, err)
	}
	data, err = json.Marshal(Session{Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if text := string(data); strings.Contains(text, `"model"`) || strings.Contains(text, `"effort"`) {
		t.Errorf("record = %s, want neither model nor effort", text)
	}
}

func TestLegacyAgentFlags(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ next, want []string }{
		{[]string{"build", "7", "--provider", "codex", "--provider-args=--model opus"}, []string{"build", "7", "--agent", "codex", "--agent-args=--model opus"}},
		{[]string{"review", "7", "--provider=codex", "--provider-args", "--model opus"}, []string{"review", "7", "--agent=codex", "--agent-args", "--model opus"}},
		{[]string{"build", "7", "--agent", "codex", "--agent-args", "--model opus"}, []string{"build", "7", "--agent", "codex", "--agent-args", "--model opus"}},
	} {
		data, err := json.Marshal(map[string]any{"issue": 7, "next": tc.next})
		if err != nil {
			t.Fatal(err)
		}
		var s Session
		if err := json.Unmarshal(data, &s); err != nil {
			t.Fatal(err)
		}
		if got := s.Next(); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Next() = %q, want %q", got, tc.want)
		}
	}
}

func TestRemindHandOff(t *testing.T) {
	t.Parallel()
	s := &Session{Issue: 7, Mode: "plan"}
	if !s.RemindHandOff() || s.RemindHandOff() {
		t.Fatal("RemindHandOff reminded other than once")
	}
	data, err := json.Marshal(s)
	if err != nil || !strings.Contains(string(data), `"handOffReminded":true`) {
		t.Fatalf("JSON %s: %v", data, err)
	}
	var back Session
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.RemindHandOff() {
		t.Error("RemindHandOff reminded again after a JSON round trip")
	}
	back.Prompt(time.Now())
	if !back.RemindHandOff() {
		t.Error("RemindHandOff stayed off after Prompt")
	}
	next := &Session{}
	next.RecordNext([]string{"end"})
	if next.RemindHandOff() {
		t.Error("RemindHandOff reminded a session with a next command")
	}
}

func TestAutoRecord(t *testing.T) {
	t.Parallel()
	for _, auto := range [][]string{nil, {}, {"plan", "merge"}} {
		data, err := json.Marshal(Session{Auto: auto})
		if err != nil {
			t.Fatal(err)
		}
		var s Session
		if err := json.Unmarshal(data, &s); err != nil {
			t.Fatal(err)
		}
		if (s.Auto == nil) != (auto == nil) || !slices.Equal(s.Auto, auto) {
			t.Errorf("auto %#v came back as %#v from %s", auto, s.Auto, data)
		}
	}
}
