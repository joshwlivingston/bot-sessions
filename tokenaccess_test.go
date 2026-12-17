package main

import (
	"errors"
	"testing"
)

func TestReadAccess(t *testing.T) {
	t.Parallel()
	issuesWrite := []access{{"issues", "write", "POST", "repos/%s/issues"}}
	for _, tc := range []struct {
		name       string
		status     int
		message    string
		err        error
		has, lacks int
		unread     string
	}{
		{name: "200", status: 200, has: 1},
		{name: "422", status: 422, message: "Invalid request.", has: 1},
		{name: "403", status: 403, message: "Resource not accessible by personal access token", lacks: 1},
		{name: "404", status: 404, message: "Not Found", lacks: 1},
		{name: "rate limit", status: 403, message: "API rate limit exceeded for user ID 1.", unread: "POST repos/o/r/issues answered 403 API rate limit exceeded for user ID 1."},
		{name: "401", status: 401, message: "Bad credentials", unread: "POST repos/o/r/issues answered 401 Bad credentials"},
		{name: "500", status: 500, unread: "POST repos/o/r/issues answered 500"},
		{name: "gh error", err: errors.New("gh api repos/o/r/issues: exit status 1: error connecting to api.github.com"), unread: "gh api repos/o/r/issues: exit status 1: error connecting to api.github.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := testEnv(t, t.TempDir())
			var sent string
			e.probe = func(_ *env, session bool, host, method, path string) (int, string, error) {
				sent = host + " " + method + " " + path
				return tc.status, tc.message, tc.err
			}
			r := readAccess(e, true, "github.com", "o/r", issuesWrite)
			if sent != "github.com POST repos/o/r/issues" {
				t.Errorf("request = %q, want github.com POST repos/o/r/issues", sent)
			}
			if r.repo != "o/r" || len(r.has) != tc.has || len(r.lacks) != tc.lacks || r.unread != tc.unread {
				t.Errorf("readAccess = %+v, want %d has, %d lacks and unread %q", r, tc.has, tc.lacks, tc.unread)
			}
		})
	}
}
