package main

import (
	"bytes"
	"slices"
	"testing"
)

const (
	readyList   = "label list --repo o/r --search bot-sessions --json name --jq .[].name"
	readyCreate = "label create bot-sessions --repo o/r --description Ready for bot-sessions to plan and build"
)

func runReadyArgs(t *testing.T, replies, failures map[string]string, args ...string) (int, string, string, []string) {
	t.Helper()
	e := testEnv(t, newStartRepo(t))
	stubGhRepo(t, e)
	calls := fakeGh(t, e, replies, failures)
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"ready"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String(), *calls
}

func TestReadyCreatesMissingLabel(t *testing.T) {
	t.Parallel()
	code, stdout, stderr, calls := runReadyArgs(t, map[string]string{readyList: "bot-sessions-old\n"}, nil, "12")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if want := "created the bot-sessions label in o/r\nadded the bot-sessions label to #12\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if want := []string{readyList, readyCreate, "issue edit 12 --repo o/r --add-label bot-sessions"}; !slices.Equal(calls, want) {
		t.Errorf("calls = %q, want %q", calls, want)
	}
}

func TestReadyKeepsExistingLabel(t *testing.T) {
	t.Parallel()
	code, stdout, stderr, calls := runReadyArgs(t, map[string]string{readyList: "Bot-Sessions\n"}, nil, "12", "14")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if want := "added the bot-sessions label to #12\nadded the bot-sessions label to #14\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	want := []string{readyList, "issue edit 12 --repo o/r --add-label bot-sessions", "issue edit 14 --repo o/r --add-label bot-sessions"}
	if !slices.Equal(calls, want) {
		t.Errorf("calls = %q, want %q", calls, want)
	}
}

func TestReadyFailedEditContinues(t *testing.T) {
	t.Parallel()
	code, stdout, stderr, calls := runReadyArgs(t, map[string]string{readyList: "bot-sessions\n"},
		map[string]string{"issue edit 12 --repo o/r --add-label bot-sessions": "gh: Not Found (HTTP 404)"}, "12", "14")
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if want := "bot-sessions ready: #12: gh: Not Found (HTTP 404)\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if want := "added the bot-sessions label to #14\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if last := calls[len(calls)-1]; last != "issue edit 14 --repo o/r --add-label bot-sessions" {
		t.Errorf("last call = %q, want the edit of #14", last)
	}
}

func TestReadyRefusesBadArguments(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{nil, {"abc"}, {"12", "0"}} {
		code, _, stderr, calls := runReadyArgs(t, nil, nil, args...)
		if code != 2 || !bytes.Contains([]byte(stderr), []byte(readyUsage)) {
			t.Errorf("%q: exit code = %d, stderr = %q, want 2 and the usage line", args, code, stderr)
		}
		if len(calls) != 0 {
			t.Errorf("%q: gh ran %q, want no run", args, calls)
		}
	}
}
