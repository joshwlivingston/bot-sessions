package main

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
)

// fakeGh makes runGh answer each call from replies, keyed by the call's
// arguments joined with spaces, and returns the calls it saw.
func fakeGh(t *testing.T, replies map[string]string, failures map[string]string) *[]string {
	t.Helper()
	fakeStatusTools(t)
	old := runGh
	t.Cleanup(func() { runGh = old })
	var calls []string
	runGh = func(args ...string) ([]byte, error) {
		call := strings.Join(args, " ")
		calls = append(calls, call)
		if msg, ok := failures[call]; ok {
			return nil, errors.New(msg)
		}
		return []byte(replies[call]), nil
	}
	return &calls
}

func runIssueArgs(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"issue", "create"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

var issueArgs = []string{"--repo", "o/r", "--title", "Fix it", "--body-file", "body.md", "--label", "bug", "--label", "docs", "--blocked-by", "84", "--blocked-by", "a/b#12", "--parent", "135"}

func TestIssueFilesAndLinks(t *testing.T) {
	calls := fakeGh(t, map[string]string{
		"api repos/o/r/issues/84 --jq .id":                                                    "1084\n",
		"api repos/a/b/issues/12 --jq .id":                                                    "2012\n",
		"api repos/o/r/issues/135 --jq .number":                                               "135\n",
		"issue create --repo o/r --title Fix it --body-file body.md --label bug --label docs": "https://github.com/o/r/issues/140\n",
		"api repos/o/r/issues/140 --jq .id":                                                   "1140\n",
	}, nil)
	code, stdout, stderr := runIssueArgs(issueArgs...)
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
		"issue create --repo o/r --title Fix it --body-file body.md --label bug --label docs",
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
	calls := fakeGh(t, map[string]string{
		"api repos/{owner}/{repo}/issues/84 --jq .id": "1084\n",
		"issue create --title T --body-file b.md":     "https://github.com/o/r/issues/7\n",
	}, nil)
	if code, _, stderr := runIssueArgs("--title", "T", "--body-file", "b.md", "--blocked-by", "84"); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if want := "api --method POST repos/{owner}/{repo}/issues/7/dependencies/blocked_by -F issue_id=1084"; (*calls)[len(*calls)-1] != want {
		t.Errorf("last call = %q, want %q", (*calls)[len(*calls)-1], want)
	}
}

func TestIssueMissingBlockerFilesNothing(t *testing.T) {
	calls := fakeGh(t, map[string]string{"api repos/o/r/issues/84 --jq .id": "1084\n"},
		map[string]string{"api repos/a/b/issues/12 --jq .id": "gh: Not Found (HTTP 404)"})
	code, stdout, stderr := runIssueArgs(issueArgs...)
	if code != 1 || stdout != "" {
		t.Fatalf("exit code = %d, stdout = %q", code, stdout)
	}
	if want := "bot-sessions issue create: blocker a/b#12: gh: Not Found (HTTP 404)\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if slices.ContainsFunc(*calls, func(c string) bool { return strings.HasPrefix(c, "issue create") }) {
		t.Errorf("calls = %q, want no gh issue create", *calls)
	}
}

func TestIssueLinkFailureNamesTheLink(t *testing.T) {
	calls := fakeGh(t, map[string]string{
		"api repos/o/r/issues/84 --jq .id":                                                    "1084\n",
		"api repos/a/b/issues/12 --jq .id":                                                    "2012\n",
		"api repos/o/r/issues/135 --jq .number":                                               "135\n",
		"issue create --repo o/r --title Fix it --body-file body.md --label bug --label docs": "https://github.com/o/r/issues/140\n",
		"api repos/o/r/issues/140 --jq .id":                                                   "1140\n",
	}, map[string]string{
		"api --method POST repos/o/r/issues/140/dependencies/blocked_by -F issue_id=1084": "gh: Validation Failed (HTTP 422)",
	})
	code, stdout, stderr := runIssueArgs(issueArgs...)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if want := "created #140 https://github.com/o/r/issues/140\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if want := "bot-sessions issue create: created #140, but linking blocker #84 failed: gh: Validation Failed (HTTP 422)\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if last := (*calls)[len(*calls)-1]; last != "api --method POST repos/o/r/issues/135/sub_issues -F sub_issue_id=1140" {
		t.Errorf("last call = %q, want the parent link after the failed blocker", last)
	}
}

func TestIssueUsageErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"missing title", []string{"--body-file", "b.md"}, "bot-sessions issue create: --title is required\n"},
		{"missing body file", []string{"--title", "T"}, "bot-sessions issue create: --body-file is required\n"},
		{"bad blocker", []string{"--title", "T", "--body-file", "b.md", "--blocked-by", "a/b"}, `bot-sessions issue create: invalid argument "a/b" for "-B, --blocked-by" flag: "a/b" names no issue; use a number or owner/repo#number`},
		{"body from standard input", []string{"--title", "T", "--body-file", "-"}, "bot-sessions issue create: --body-file can't read standard input; write the body to a file\n"},
		{"bad parent", []string{"--title", "T", "--body-file", "b.md", "--parent", "x"}, "bot-sessions issue create: --parent \"x\" is not a number\n"},
		{"extra argument", []string{"--title", "T", "--body-file", "b.md", "extra"}, "bot-sessions issue create: unexpected argument \"extra\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := fakeGh(t, nil, nil)
			code, _, stderr := runIssueArgs(tc.args...)
			if code != 2 || !strings.Contains(stderr, tc.want) {
				t.Errorf("exit code = %d, stderr = %q, want 2 and %q", code, stderr, tc.want)
			}
			if len(*calls) > 0 {
				t.Errorf("calls = %q, want none", *calls)
			}
		})
	}
}

func TestIssueWithoutSubcommandFilesNothing(t *testing.T) {
	calls := fakeGh(t, nil, nil)
	var stdout, stderr bytes.Buffer
	code := run([]string{"issue", "--title", "T", "--body-file", "b.md"}, &stdout, &stderr)
	want := "bot-sessions issue: name a subcommand before its flags, as in bot-sessions issue create --title ...\n"
	if code != 2 || !strings.HasPrefix(stderr.String(), want) {
		t.Errorf("exit code = %d, stderr = %q, want 2 and %q", code, stderr.String(), want)
	}
	if len(*calls) > 0 {
		t.Errorf("calls = %q, want none", *calls)
	}
}

func TestIssueAlonePrintsHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"issue"}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	assertGolden(t, "help-issue", stdout.String())
}
