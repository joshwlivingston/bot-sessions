package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// fakeGh makes runGh answer each call from replies, keyed by the call's
// arguments joined with spaces, and returns the calls it saw.
func fakeGh(t *testing.T, e *env, replies map[string]string, failures map[string]string) *[]string {
	t.Helper()
	fakeStatusTools(t, e)
	var calls []string
	e.runGh = func(_ *env, args ...string) ([]byte, error) {
		call := strings.Join(args, " ")
		calls = append(calls, call)
		if msg, ok := failures[call]; ok {
			return nil, errors.New(msg)
		}
		return []byte(replies[call]), nil
	}
	return &calls
}

func runIssueArgs(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"issue"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

var issueArgs = []string{"--repo", "o/r", "--title", "Fix it", "--body-file", "body.md", "--label", "bug", "--label", "docs", "--blocked-by", "84", "--blocked-by", "a/b#12", "--parent", "135"}

func TestIssueFilesAndLinks(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	calls := fakeGh(t, e, map[string]string{
		"api repos/o/r/issues/84 --jq .id":      "1084\n",
		"api repos/a/b/issues/12 --jq .id":      "2012\n",
		"api repos/o/r/issues/135 --jq .number": "135\n",
		"issue create --repo o/r --title Fix it --body-file body.md --label bug --label docs --label bot-sessions": "https://github.com/o/r/issues/140\n",
		"api repos/o/r/issues/140 --jq .id": "1140\n",
	}, nil)
	code, stdout, stderr := runIssueArgs(e, issueArgs...)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if want := "created #140 https://github.com/o/r/issues/140\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	want := []string{
		"api repos/o/r/issues/84 --jq .id",
		"api repos/a/b/issues/12 --jq .id",
		"api repos/o/r/issues/135 --jq .number",
		"issue create --repo o/r --title Fix it --body-file body.md --label bug --label docs --label bot-sessions",
		"api --method POST repos/o/r/issues/140/dependencies/blocked_by -F issue_id=1084",
		"api --method POST repos/o/r/issues/140/dependencies/blocked_by -F issue_id=2012",
		"api repos/o/r/issues/140 --jq .id",
		"api --method POST repos/o/r/issues/135/sub_issues -F sub_issue_id=1140",
	}
	if !slices.Equal(*calls, want) {
		t.Errorf("calls =\n%s\nwant\n%s", strings.Join(*calls, "\n"), strings.Join(want, "\n"))
	}
}

func TestIssueWithoutRepoUsesGhDefault(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	calls := fakeGh(t, e, map[string]string{
		"api repos/{owner}/{repo}/issues/84 --jq .id":                  "1084\n",
		"issue create --title T --body-file b.md --label bot-sessions": "https://github.com/o/r/issues/7\n",
	}, nil)
	if code, _, stderr := runIssueArgs(e, "--title", "T", "--body-file", "b.md", "--blocked-by", "84"); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if want := "api --method POST repos/{owner}/{repo}/issues/7/dependencies/blocked_by -F issue_id=1084"; (*calls)[len(*calls)-1] != want {
		t.Errorf("last call = %q, want %q", (*calls)[len(*calls)-1], want)
	}
}

func TestIssueMissingBlockerFilesNothing(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	calls := fakeGh(t, e, map[string]string{"api repos/o/r/issues/84 --jq .id": "1084\n"},
		map[string]string{"api repos/a/b/issues/12 --jq .id": "gh: Not Found (HTTP 404)"})
	code, stdout, stderr := runIssueArgs(e, issueArgs...)
	if code != 1 || stdout != "" {
		t.Fatalf("exit code = %d, stdout = %q", code, stdout)
	}
	if want := "bot-sessions issue: blocker a/b#12: gh: Not Found (HTTP 404)\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if slices.ContainsFunc(*calls, func(c string) bool { return strings.HasPrefix(c, "issue create") }) {
		t.Errorf("calls = %q, want no gh issue create", *calls)
	}
}

func TestIssueLinkFailureNamesTheLink(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	calls := fakeGh(t, e, map[string]string{
		"api repos/o/r/issues/84 --jq .id":      "1084\n",
		"api repos/a/b/issues/12 --jq .id":      "2012\n",
		"api repos/o/r/issues/135 --jq .number": "135\n",
		"issue create --repo o/r --title Fix it --body-file body.md --label bug --label docs --label bot-sessions": "https://github.com/o/r/issues/140\n",
		"api repos/o/r/issues/140 --jq .id": "1140\n",
	}, map[string]string{
		"api --method POST repos/o/r/issues/140/dependencies/blocked_by -F issue_id=1084": "gh: Validation Failed (HTTP 422)",
	})
	code, stdout, stderr := runIssueArgs(e, issueArgs...)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if want := "created #140 https://github.com/o/r/issues/140\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if want := "bot-sessions issue: created #140, but linking blocker #84 failed: gh: Validation Failed (HTTP 422)\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if last := (*calls)[len(*calls)-1]; last != "api --method POST repos/o/r/issues/135/sub_issues -F sub_issue_id=1140" {
		t.Errorf("last call = %q, want the parent link after the failed blocker", last)
	}
}

func TestIssueUsageErrors(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"missing title", []string{"--body-file", "b.md"}, "bot-sessions issue: --title is required\n"},
		{"missing body file", []string{"--title", "T"}, "bot-sessions issue: --body-file is required\n"},
		{"bad blocker", []string{"--title", "T", "--body-file", "b.md", "--blocked-by", "a/b"}, `bot-sessions issue: invalid argument "a/b" for "-B, --blocked-by" flag: "a/b" names no issue; use a number or owner/repo#number`},
		{"body from standard input", []string{"--title", "T", "--body-file", "-"}, "bot-sessions issue: --body-file can't read standard input; write the body to a file\n"},
		{"bad parent", []string{"--title", "T", "--body-file", "b.md", "--parent", "x"}, "bot-sessions issue: --parent \"x\" is not a number\n"},
		{"extra argument", []string{"--title", "T", "--body-file", "b.md", "extra"}, "bot-sessions issue: unexpected argument \"extra\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := fakeGh(t, e, nil, nil)
			code, _, stderr := runIssueArgs(e, tc.args...)
			if code != 2 || !strings.Contains(stderr, tc.want) {
				t.Errorf("exit code = %d, stderr = %q, want 2 and %q", code, stderr, tc.want)
			}
			if len(*calls) > 0 {
				t.Errorf("calls = %q, want none", *calls)
			}
		})
	}
}

func TestIssueRemovedSubcommandsFail(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"issue", "create", "--title", "T", "--body-file", "b.md"}, {"issue", "draft", "x"}} {
		t.Run(args[1], func(t *testing.T) {
			e := testEnv(t, newStartRepo(t))
			calls := fakeGh(t, e, nil, nil)
			argvs := fakeStart(t, e, "windows")
			var stdout, stderr bytes.Buffer
			code := e.run(args, &stdout, &stderr)
			want := fmt.Sprintf("bot-sessions issue: unexpected argument %q", args[1])
			if code != 2 || !strings.HasPrefix(stderr.String(), want) {
				t.Errorf("exit code = %d, stderr = %q, want 2 and %q", code, stderr.String(), want)
			}
			if len(*calls) > 0 || len(*argvs) > 0 {
				t.Errorf("gh calls = %q, tabs = %q, want none", *calls, *argvs)
			}
		})
	}
}

func runDraftCode(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"draft"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// draftPromptFile is the prompt file of draft n in the repository at root.
func draftPromptFile(root string, n int) string {
	return filepath.Join(root, ".git", "bot-sessions", "drafts", "draft-"+strconv.Itoa(n)+".md")
}

func TestIssueDraftOpensASession(t *testing.T) {
	t.Parallel()
	message := "The README skips install.\nIt needs a section."
	for name, args := range map[string]func(t *testing.T) []string{
		"message": func(*testing.T) []string { return []string{message} },
		"file": func(t *testing.T) []string {
			file := filepath.Join(t.TempDir(), "finding.md")
			writeFile(t, file, message+"\n")
			return []string{"--file", file}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := newStartRepo(t)
			e := testEnv(t, dir)
			argvs := fakeStart(t, e, "windows")
			code, stdout, stderr := runDraftCode(e, args(t)...)
			if code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			if want := "started " + filepath.Base(dir) + "/draft-1 (draft)\nattach with: bot-sessions attach draft-1\n"; stdout != want {
				t.Errorf("stdout = %q, want %q", stdout, want)
			}
			// The prompt file sits outside the worktrees folder, so its separators
			// vary by system.
			assertGolden(t, "issue-draft-start", strings.ReplaceAll(formatArgvs(t, e, *argvs), `\`, "/"))
			if got := readFile(t, draftPromptFile(dir, 1)); got != message {
				t.Errorf("prompt file = %q, want %q", got, message)
			}
			records, err := e.loadSessions()
			if err != nil || len(records) != 1 || records[0].Issue != 0 || records[0].Mode != "draft" || filepath.Base(records[0].Worktree) != "draft-1" {
				t.Errorf("records = %+v, %v, want one draft record in draft-1", records, err)
			}
		})
	}
}

func TestIssueDraftRunsAsDraft(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"draft", "x"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr.String())
	}
	if len(*argvs) != 1 {
		t.Errorf("commands = %q, want one tab", *argvs)
	}
	if got, want := readFile(t, draftPromptFile(dir, 1)), "x"; got != want {
		t.Errorf("prompt = %q, want %q", got, want)
	}
}

func TestIssueDraftRecordsAutoList(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	if code, _, stderr := runDraftCode(e, "--auto", "plan", "x"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	records, err := e.loadSessions()
	if err != nil || len(records) != 1 || !slices.Equal(records[0].Auto, []string{"plan"}) {
		t.Errorf("records = %+v, %v, want one draft record with auto [plan]", records, err)
	}
	bad := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, bad, "windows")
	code, _, stderr := runDraftCode(bad, "--auto", "bogus", "x")
	if want := checkAutoName("bogus").Error(); code == 0 || !strings.Contains(stderr, want) || len(*argvs) != 0 {
		t.Errorf("draft --auto bogus = %d %q with tabs %q, want a failure naming %q and no tab", code, stderr, *argvs, want)
	}
	if _, err := os.Stat(session.DraftDir(bad.dir, 1)); !os.IsNotExist(err) {
		t.Errorf("draft-1 exists after draft --auto bogus: %v", err)
	}
}

func TestIssueDraftInsideFiledDraftSessionOpensAtOnce(t *testing.T) {
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	wt := t.TempDir()
	addRecord(t, e, withState(session.Session{Mode: "draft", Worktree: wt}, recordState{filed: true, ready: true}))
	t.Setenv(worktreeEnv, wt)
	if code, _, stderr := runDraftCode(e, "x"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if len(*argvs) != 1 {
		t.Errorf("commands = %q, want one tab", *argvs)
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, wt) }); i < 0 || len(records[i].Next()) != 0 {
		t.Errorf("records = %+v, want the filed draft session without a next command", records)
	}
}

func TestIssueDraftUsesDraftDefault(t *testing.T) {
	for _, tt := range []struct {
		name, defaults, want, unwanted string
	}{
		{"built-in", "", "claude", "codex"},
		{"repository", `{"draft": {"agent": "codex", "model": "gpt-5"}}`, "codex", "claude"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := testEnv(t, newStartRepo(t))
			argvs := fakeStart(t, e, "windows")
			e.lookPath = missingTool(tt.unwanted)
			// A setup session's agent leaves the draft's default as it is.
			folder := t.TempDir()
			addRecord(t, e, session.Session{Mode: session.SetupMode, Worktree: folder, Agent: tt.unwanted})
			t.Setenv(worktreeEnv, folder)
			if tt.defaults != "" {
				writeDefaultsFile(t, repoDefaultsFile(e.dir), tt.defaults)
			}
			if code, _, stderr := runDraftCode(e, "x"); code != 0 {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			if len(*argvs) != 1 || !slices.Contains((*argvs)[0], tt.want) || slices.Contains((*argvs)[0], tt.unwanted) {
				t.Errorf("commands = %q, want one tab that opens %s", *argvs, tt.want)
			}
		})
	}
}

func TestIssueDraftTakesTheNextFreeNumber(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	argvs := fakeStart(t, e, "windows")
	for _, want := range []string{"draft-1", "draft-2"} {
		if code, stdout, stderr := runDraftCode(e, "x"); code != 0 || !strings.Contains(stdout, "/"+want+" (draft)") {
			t.Fatalf("exit code = %d, stdout = %q, stderr:\n%s", code, stdout, stderr)
		}
	}
	if len(*argvs) != 2 || filepath.Base((*argvs)[1][6]) != "draft-2" {
		t.Errorf("second command = %q, want it in draft-2", (*argvs)[1])
	}
}

func TestIssueDraftKeepsAPromptFileLeftFromAFailedStart(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	argvs := fakeStart(t, e, "windows")
	kept := draftPromptFile(dir, 1)
	if err := os.MkdirAll(filepath.Dir(kept), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, kept, "kept message")
	if code, _, stderr := runDraftCode(e, "x"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got := readFile(t, kept); got != "kept message" {
		t.Errorf("draft-1.md = %q, want it kept", got)
	}
	if len(*argvs) != 1 || filepath.Base((*argvs)[0][6]) != "draft-2" {
		t.Errorf("commands = %q, want one in draft-2", *argvs)
	}
}

func TestIssueDraftRefusesBadArguments(t *testing.T) {
	t.Parallel()
	const usage = "usage: bot-sessions draft \"MESSAGE\"\n       bot-sessions draft --file PATH\n"
	empty := filepath.Join(t.TempDir(), "empty.md")
	writeFile(t, empty, " \n")
	for name, c := range map[string]struct {
		args []string
		msg  string
	}{
		"both":       {[]string{"--file", empty, "x"}, "give a message or --file, not both"},
		"neither":    {nil, "give a message or --file"},
		"two words":  {[]string{"a", "b"}, "quote the message, so it is one argument"},
		"empty":      {[]string{" "}, "the message is empty"},
		"empty file": {[]string{"--file", empty}, "the message is empty"},
	} {
		t.Run(name, func(t *testing.T) {
			e := testEnv(t, newStartRepo(t))
			argvs := fakeStart(t, e, "windows")
			code, _, stderr := runDraftCode(e, c.args...)
			if want := "bot-sessions draft: " + c.msg + "\n" + usage; code != 2 || stderr != want {
				t.Errorf("exit code = %d, stderr = %q, want 2 and %q", code, stderr, want)
			}
			if len(*argvs) != 0 {
				t.Errorf("ran %q, want nothing", *argvs)
			}
		})
	}
	t.Run("missing file", func(t *testing.T) {
		e := testEnv(t, newStartRepo(t))
		argvs := fakeStart(t, e, "windows")
		code, _, stderr := runDraftCode(e, "--file", filepath.Join(t.TempDir(), "missing.md"))
		if code != 1 || !strings.Contains(stderr, "missing.md") || len(*argvs) != 0 {
			t.Errorf("exit code = %d, stderr = %q, ran %q", code, stderr, *argvs)
		}
	})
}

func TestIssueDraftRemovesThePromptWhenTheTabFails(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	fakeRunnerOf(t, e).fail = func([]string) error { return errors.New("exit status 1") }
	if code, _, stderr := runDraftCode(e, "x"); code != 1 || stderr != "bot-sessions draft: tmux: exit status 1\n" {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	for _, path := range []string{draftPromptFile(dir, 1), filepath.Join(dir, ".bot-sessions", "worktrees", "draft-1")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s stays after the tab failed: %v", path, err)
		}
	}
}

func TestIssueDraftRemovesTheWorktreeWhenTheWrapperFails(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	fakeStart(t, e, "windows")
	// The wrapper moves the message out of the prompt file before it
	// records the error.
	wrapperRun(t, e, time.Minute, func(r *session.Session) {
		if err := os.Remove(draftPromptFile(dir, 1)); err != nil {
			t.Error(err)
		}
		r.Error, r.Started = "boom", time.Now()
	})
	if code, _, stderr := runDraftCode(e, "x"); code != 1 || stderr != "bot-sessions draft: draft-1's draft session failed to start: boom\n" {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	for _, path := range []string{draftPromptFile(dir, 1), filepath.Join(dir, ".bot-sessions", "worktrees", "draft-1")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s stays after the wrapper failed: %v", path, err)
		}
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 0 {
		t.Errorf("records = %+v, %v, want none", records, err)
	}
}

// fileFrom files an issue from folder sub of one of two draft sessions'
// worktrees, with mode in the mode variable and extra arguments before the
// command, and returns the records and stderr afterward. With stubRepo,
// every remote names github.com/o/r.
func fileFrom(t *testing.T, stubRepo bool, mode, sub string, before ...string) ([]session.Session, string) {
	t.Helper()
	_, records, stderr := fileFromURL(t, stubRepo, "https://github.com/o/r/issues/7", mode, sub, before...)
	return records, stderr
}

// fileFromURL is fileFrom with gh printing url for the created issue.
func fileFromURL(t *testing.T, stubRepo bool, url, mode, sub string, before ...string) (*env, []session.Session, string) {
	t.Helper()
	root := newRepo(t)
	e := testEnv(t, root)
	setSessionsDir(t, e)
	if stubRepo {
		stubGhRepo(t, e)
	}
	here, other := filepath.Join(root, "draft-1"), filepath.Join(root, "draft-2")
	addRecord(t, e, session.Session{Mode: "draft", Worktree: here})
	addRecord(t, e, session.Session{Mode: "draft", Worktree: other})
	dir := filepath.Join(root, sub)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	e.moveTo(dir)
	t.Setenv(modeEnv, mode)
	fakeGh(t, e, map[string]string{"issue create --title T --body-file b.md --label bot-sessions": url + "\n"}, nil)
	var stdout, stderr bytes.Buffer
	args := append(before, "issue", "--title", "T", "--body-file", "b.md")
	if code := e.run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	return e, records, stderr.String()
}

func TestIssueInDraftSessionRecordsFiled(t *testing.T) {
	records, stderr := fileFrom(t, true, "draft", filepath.Join("draft-1", "docs"), "-C", filepath.Join("..", ".."))
	if len(records) != 2 || !isFiled(records[0]) || isFiled(records[1]) || stderr != "" {
		t.Errorf("records = %+v, stderr = %q, want only draft-1 filed", records, stderr)
	}
	if len(records) == 2 && (!slices.Equal(filedOf(records[0]), []int{7}) || filedOf(records[1]) != nil) {
		t.Errorf("filed issues = %v and %v, want [7] for draft-1 and none for draft-2", filedOf(records[0]), filedOf(records[1]))
	}
}

func TestIssueRecordsFiledOnLiveSessionWorktree(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	e := testEnv(t, root)
	setSessionsDir(t, e)
	here, other := filepath.Join(root, "draft-1"), filepath.Join(root, "draft-2")
	addRecord(t, e, session.Session{Mode: "draft", Worktree: here})
	addRecord(t, e, session.Session{Mode: "draft", Worktree: other})
	e.moveTo(root)
	var stderr bytes.Buffer
	e.markFiled(&stderr, "7", true)
	if !strings.HasPrefix(stderr.String(), "bot-sessions issue: warning: recording the filed issue for bot-sessions wait: no draft session's worktree holds ") {
		t.Errorf("stderr without a live worktree = %q, want the warning", stderr.String())
	}
	e.liveSession, e.liveMode, e.liveWorktree = true, "draft", here
	stderr.Reset()
	e.markFiled(&stderr, "7", true)
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || !slices.Equal(filedOf(records[0]), []int{7}) || isFiled(records[1]) || stderr.String() != "" {
		t.Errorf("records = %+v, stderr = %q, want only draft-1 filed with #7", records, stderr.String())
	}
}

func TestIssueInDraftSessionWritesAutoFile(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		auto []string
		here bool
		want string
	}{
		{"auto list", []string{"plan", "build"}, true, "plan\nbuild\n"},
		{"without auto list", nil, true, ""},
		{"elsewhere", []string{"plan", "build"}, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := newRepo(t)
			e := testEnv(t, root)
			setSessionsDir(t, e)
			wt := filepath.Join(root, "draft-1")
			addRecord(t, e, session.Session{Mode: "draft", Worktree: wt, Auto: c.auto})
			e.liveSession, e.liveMode, e.liveWorktree = true, "draft", wt
			var stderr bytes.Buffer
			e.markFiled(&stderr, "7", c.here)
			data, err := os.ReadFile(filepath.Join(root, "plans", "7.auto"))
			if c.want == "" {
				if !os.IsNotExist(err) {
					t.Errorf("plans/7.auto = %q, %v, want it missing", data, err)
				}
			} else if err != nil || string(data) != c.want {
				t.Errorf("plans/7.auto = %q, %v, want %q", data, err, c.want)
			}
			if stderr.String() != "" {
				t.Errorf("stderr = %q, want none", stderr.String())
			}
		})
	}
}

func TestIssueInDraftSessionLeavesOutIssueInAnotherRepository(t *testing.T) {
	_, records, stderr := fileFromURL(t, true, "https://github.com/o/other/issues/7", "draft", "draft-1")
	if len(records) != 2 || !isFiled(records[0]) || filedOf(records[0]) != nil || stderr != "" {
		t.Errorf("records = %+v, stderr = %q, want draft-1 filed without a number", records, stderr)
	}
}

func TestIssueInDraftSessionWarnsWhenRepositoryCheckFails(t *testing.T) {
	// The repository has no remote, so the check fails.
	records, stderr := fileFrom(t, false, "draft", "draft-1")
	if want := "bot-sessions issue: warning: checking #7's repository for bot-sessions N: "; !strings.HasPrefix(stderr, want) {
		t.Errorf("stderr = %q, want it to start with %q", stderr, want)
	}
	if len(records) != 2 || !isFiled(records[0]) || filedOf(records[0]) != nil {
		t.Errorf("records = %+v, want draft-1 filed without a number", records)
	}
}

func TestIssueOutsideDraftSessionLeavesRecords(t *testing.T) {
	records, stderr := fileFrom(t, false, "", "draft-1")
	if len(records) != 2 || isFiled(records[0]) || isFiled(records[1]) || stderr != "" {
		t.Errorf("records = %+v, stderr = %q, want neither filed", records, stderr)
	}
}

func TestIssueOutsideDraftWorktreeWarns(t *testing.T) {
	records, stderr := fileFrom(t, true, "draft", "elsewhere")
	if len(records) != 2 || isFiled(records[0]) || isFiled(records[1]) {
		t.Errorf("records = %+v, want neither filed", records)
	}
	if !strings.HasPrefix(stderr, "bot-sessions issue: warning: recording the filed issue for bot-sessions wait: no draft session's worktree holds ") {
		t.Errorf("stderr = %q, want the warning", stderr)
	}
}

func TestFiledHere(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	stubGhRepo(t, e)
	for url, want := range map[string]bool{
		"https://github.com/o/r/issues/7":     true,
		"https://github.com/O/R/issues/7":     true,
		"https://github.com/o/other/issues/7": false,
		"https://github.com/o/r2/issues/7":    false,
	} {
		if got, err := e.filedHere(url); err != nil || got != want {
			t.Errorf("e.filedHere(%q) = %v, %v, want %v", url, got, err, want)
		}
	}
}
