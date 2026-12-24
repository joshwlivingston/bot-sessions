package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
	vers "github.com/joshwlivingston/bot-sessions/internal/version"
)

var infoRepo = ghcopy.Repo{Host: "github.com", Name: "o/r"}

func infoAt(hour, minute int) time.Time {
	return time.Date(2026, 1, 2, hour, minute, 0, 0, time.UTC)
}

func infoCheck(name, conclusion, url string) gh.Check {
	return gh.Check{Name: name, Workflow: "ci", StartedAt: "2026-01-02T05:00:00Z", Status: "COMPLETED", Conclusion: conclusion, URL: url}
}

// fillInfoCopy fills the copy with issue #9, which has a parent, blockers,
// a sub-issue, labels and comments, and pull request #30, which closes #9
// and has failed checks in runs 77 and 78. The copy holds run 77's log.
func fillInfoCopy(t *testing.T, e *env) {
	t.Helper()
	edited := infoAt(5, 0)
	fillCopy(t, e, infoRepo,
		ghcopy.Item{Number: 9, ID: "1009", State: "OPEN", Title: "Nine", Labels: []string{"bot-sessions", "feat"}, Body: "Body of nine.\n",
			Parent:    &gh.IssueRef{Number: 2, State: "OPEN"},
			BlockedBy: []gh.IssueRef{ref(3, "CLOSED"), refIn("o/lib", 4, "OPEN")},
			SubIssues: []gh.IssueRef{ref(5, "OPEN")},
			Comments: []gh.ItemComment{
				{Author: "ann", Body: "First.", CreatedAt: infoAt(3, 4)},
				{Body: "Second.\n", CreatedAt: infoAt(4, 0), LastEditedAt: &edited},
			}},
		ghcopy.Item{Number: 30, ID: "2030", IsPR: true, State: "OPEN", Title: "Fix nine", Labels: []string{"feat"}, Body: "Closes #9.",
			Closes:   []gh.IssueRef{ref(9, "OPEN")},
			Comments: []gh.ItemComment{{Author: "bob", Body: "Looks good.", CreatedAt: infoAt(6, 0)}},
			Head: gh.Head{Branch: "feat/nine", SHA: "abc123", Repo: "me/r", Base: "main", Mergeable: "MERGEABLE", Checks: []gh.Check{
				infoCheck("test (ubuntu)", "FAILURE", "https://github.com/o/r/actions/runs/77/job/1"),
				infoCheck("lint", "SUCCESS", "https://github.com/o/r/actions/runs/77/job/2"),
				infoCheck("vet", "FAILURE", "https://github.com/o/r/actions/runs/78/job/3"),
				{Name: "cla", State: "SUCCESS", URL: "https://cla.example/1"},
			}}},
	)
	if err := openTestCopy(t, e).SaveLog(infoRepo, "77", ghcopy.RunLog{Attempt: "2026-01-02T05:00:00Z", Text: "test (ubuntu)\tgo test\tFAIL TestNine\n"}); err != nil {
		t.Fatal(err)
	}
}

func runInfo(t *testing.T, e *env, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"info"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestInfoIssue(t *testing.T) {
	t.Parallel()
	e, _ := localStatusEnv(t, "https://github.com/o/r.git")
	fillInfoCopy(t, e)
	code, stdout, stderr := runInfo(t, e, "9")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	assertGolden(t, "info-issue", stdout)
}

func TestInfoPullRequest(t *testing.T) {
	t.Parallel()
	e, _ := localStatusEnv(t, "https://github.com/o/r.git")
	fillInfoCopy(t, e)
	code, stdout, stderr := runInfo(t, e, "--log-failed", "30")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	assertGolden(t, "info-pr-log-failed", stdout)
}

func TestInfoErrors(t *testing.T) {
	t.Parallel()
	e, _ := localStatusEnv(t, "https://github.com/o/r.git")
	fillInfoCopy(t, e)
	for _, tc := range []struct {
		args   []string
		code   int
		stderr string
	}{
		{[]string{"99"}, 1, "bot-sessions info: the local copy of github.com/o/r lacks #99; the background refresh reads it at its next pass\n"},
		{[]string{"--watch", "9"}, 2, "bot-sessions info: --watch needs a pull request, and #9 is an issue\nusage: " + infoUsage + "\n"},
		{[]string{"--log-failed", "9"}, 2, "bot-sessions info: --log-failed needs a pull request, and #9 is an issue\nusage: " + infoUsage + "\n"},
		{[]string{"x"}, 2, "bot-sessions info: \"x\" is not an issue or pull request number\nusage: " + infoUsage + "\n"},
		{nil, 2, "bot-sessions info: needs one issue or pull request number\nusage: " + infoUsage + "\n"},
	} {
		code, stdout, stderr := runInfo(t, e, tc.args...)
		if code != tc.code || stdout != "" || stderr != tc.stderr {
			t.Errorf("info %v = %d, %q, %q, want %d and stderr %q", tc.args, code, stdout, stderr, tc.code, tc.stderr)
		}
	}
}

func TestInfoWatchWaitsForChecks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		conclusion string
		code       int
		summary    string
	}{
		{"SUCCESS", 0, "CI on the head passed.\n"},
		{"FAILURE", 1, "CI on the head failed: test.\n"},
	} {
		t.Run(tc.conclusion, func(t *testing.T) {
			t.Parallel()
			e, _ := localStatusEnv(t, "https://github.com/o/r.git")
			pr := func(check gh.Check) ghcopy.Item {
				return ghcopy.Item{Number: 31, IsPR: true, State: "OPEN", Title: "PR", Head: gh.Head{Branch: "b", SHA: "abc", Repo: "o/r", Base: "main", Mergeable: "MERGEABLE", Checks: []gh.Check{check}}}
			}
			fillCopy(t, e, infoRepo, pr(gh.Check{Name: "test", Workflow: "ci", Status: "IN_PROGRESS", URL: "https://github.com/o/r/actions/runs/7/job/1"}))
			sleeps := 0
			e.sleep = func(context.Context, time.Duration) bool {
				sleeps++
				if sleeps == 2 {
					fillCopy(t, e, infoRepo, pr(infoCheck("test", tc.conclusion, "https://github.com/o/r/actions/runs/7/job/1")))
				}
				return sleeps < 10
			}
			code, stdout, stderr := runInfo(t, e, "--watch", "31")
			if code != tc.code || stderr != "" || !strings.HasSuffix(stdout, tc.summary) {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want %d and %q", code, stdout, stderr, tc.code, tc.summary)
			}
			if sleeps != 2 {
				t.Errorf("sleeps = %d, want 2", sleeps)
			}
		})
	}
}

func TestInfoStartsNoProgram(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"info", "9"}, {"info", "--log-failed", "30"}} {
		e, _ := localStatusEnv(t, "https://github.com/o/r.git")
		fillInfoCopy(t, e)
		var gitCalls [][]string
		e.git.Command = func(_ context.Context, _ string, args ...string) *exec.Cmd {
			gitCalls = append(gitCalls, args)
			return helperCommand("stderr", "tests run no git")
		}
		failGitHub(t, e)
		e.runGh = func(_ *env, args ...string) ([]byte, error) {
			t.Errorf("ran gh %v", args)
			return nil, errors.New("tests run no gh")
		}
		e.lookPath = func(file string) (string, error) {
			t.Errorf("looked up %s", file)
			return "", errors.New("tests look up no program")
		}
		e.toolVersion = func(_ *env, name string) (vers.Info, error) {
			t.Errorf("read %s's version", name)
			return vers.Info{}, errors.New("tests run no program")
		}
		e.ghAuth = func(*env) error {
			t.Error("checked gh's sign-in")
			return errors.New("tests run no gh")
		}
		e.sshHostname = func(alias string) string {
			t.Errorf("resolved %s with ssh", alias)
			return alias
		}
		e.startRefresher = func(*env, bool) (int, time.Time, error) {
			t.Error("started the background refresh")
			return 0, time.Time{}, errors.New("tests start no background refresh")
		}
		var stdout, stderr bytes.Buffer
		if code := e.run(args, &stdout, &stderr); code != 0 || !strings.HasPrefix(stdout.String(), "#") {
			t.Errorf("%v: exit code = %d, stdout = %q, stderr = %q", args, code, stdout.String(), stderr.String())
		}
		if len(gitCalls) > 0 {
			t.Errorf("%v ran git %q", args, gitCalls)
		}
		// The control: refresh runs git through the same stub.
		fakeStatusTools(t, e)
		e.run([]string{"refresh"}, io.Discard, io.Discard)
		if len(gitCalls) == 0 {
			t.Error("refresh ran no git through the stub")
		}
	}
}

func TestInfoWatchWaitsForFailedLog(t *testing.T) {
	t.Parallel()
	e, _ := localStatusEnv(t, "https://github.com/o/r.git")
	url := "https://github.com/o/r/actions/runs/7/job/1"
	pr := func(check gh.Check) ghcopy.Item {
		return ghcopy.Item{Number: 31, IsPR: true, State: "OPEN", Title: "PR", Head: gh.Head{Branch: "b", SHA: "abc", Repo: "o/r", Base: "main", Mergeable: "MERGEABLE", Checks: []gh.Check{check}}}
	}
	fillCopy(t, e, infoRepo, pr(gh.Check{Name: "test", Workflow: "ci", Status: "IN_PROGRESS", URL: url}))
	sleeps := 0
	e.sleep = func(context.Context, time.Duration) bool {
		sleeps++
		switch sleeps {
		case 2:
			fillCopy(t, e, infoRepo, pr(infoCheck("test", "FAILURE", url)))
		case 4:
			if err := openTestCopy(t, e).SaveLog(infoRepo, "7", ghcopy.RunLog{Attempt: "2026-01-02T05:00:00Z", Text: "FAIL TestSeven\n"}); err != nil {
				t.Fatal(err)
			}
		}
		return sleeps < 10
	}
	code, stdout, stderr := runInfo(t, e, "--watch", "--log-failed", "31")
	if want := "CI on the head failed: test.\n\nLog of failed run 7:\nFAIL TestSeven\n"; code != 1 || stderr != "" || !strings.HasSuffix(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1 and %q", code, stdout, stderr, want)
	}
	if sleeps != 4 {
		t.Errorf("sleeps = %d, want 4", sleeps)
	}
}

func TestInfoFailedLogNotes(t *testing.T) {
	t.Parallel()
	e, _ := localStatusEnv(t, "https://github.com/o/r.git")
	rerun := infoCheck("test", "FAILURE", "https://github.com/o/r/actions/runs/7/job/1")
	rerun.StartedAt = "2026-01-02T06:00:00Z"
	fillCopy(t, e, infoRepo,
		ghcopy.Item{Number: 31, IsPR: true, State: "OPEN", Title: "rerun", Head: gh.Head{SHA: "a", Checks: []gh.Check{rerun}}},
		ghcopy.Item{Number: 32, IsPR: true, State: "OPEN", Title: "running", Head: gh.Head{SHA: "b", Checks: []gh.Check{
			infoCheck("test", "FAILURE", "https://github.com/o/r/actions/runs/8/job/1"),
			{Name: "lint", Workflow: "ci", Status: "IN_PROGRESS", URL: "https://github.com/o/r/actions/runs/8/job/2"},
		}}},
		ghcopy.Item{Number: 33, IsPR: true, State: "CLOSED", Title: "closed", Head: gh.Head{SHA: "c", Checks: []gh.Check{
			infoCheck("test", "FAILURE", "https://github.com/o/r/actions/runs/9/job/1"),
		}}},
	)
	// The saved log is the first attempt's, before the rerun.
	if err := openTestCopy(t, e).SaveLog(infoRepo, "7", ghcopy.RunLog{Attempt: "2026-01-02T05:00:00Z", Text: "old failure\n"}); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[string]string{
		"31": "\nThe local copy lacks the log of failed run 7; the background refresh saves it at its next pass.\n",
		"32": "\nFailed run 8 is still running; the background refresh saves its log after it finishes.\n",
		"33": "\nThe local copy lacks the log of failed run 9; the background refresh saves logs only for open pull requests.\n",
	} {
		code, stdout, stderr := runInfo(t, e, "--log-failed", n)
		if code != 0 || stderr != "" || !strings.HasSuffix(stdout, want) {
			t.Errorf("info --log-failed %s = %d, %q, %q, want it to end with %q", n, code, stdout, stderr, want)
		}
	}
	// A closed pull request's watch ends when its checks finish, because the
	// refresh saves no log for it.
	e.sleep = func(context.Context, time.Duration) bool {
		t.Error("the watch of a closed pull request waited")
		return false
	}
	if code, stdout, _ := runInfo(t, e, "--watch", "--log-failed", "33"); code != 1 || !strings.Contains(stdout, "only for open pull requests") {
		t.Errorf("info --watch --log-failed 33 = %d, %q, want 1 and the note on open pull requests", code, stdout)
	}
}
