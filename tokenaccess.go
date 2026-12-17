package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
)

// access is one kind of access that a token can have to a repository, such
// as write access to issues, with the request that shows whether it has it.
type access struct {
	// area is what the access reaches, such as issues, and level is read
	// or write.
	area, level string
	// method and path form the request. %s in path stands for the
	// repository as OWNER/NAME.
	method, path string
}

// readAccesses and writeAccesses hold the access that the recommended
// BOT_SESSIONS_GH_TOKEN has. A write request sends a body that lacks a
// required field, and GitHub checks the token's permission before the
// body. Workflows have only a write permission.
var (
	readAccesses = []access{
		{"contents", "read", "GET", "repos/%s/commits?per_page=1"},
		{"issues", "read", "GET", "repos/%s/issues?per_page=1"},
		{"pull requests", "read", "GET", "repos/%s/pulls?per_page=1"},
	}
	writeAccesses = []access{
		{"contents", "write", "PUT", "repos/%s/contents/.bot-sessions-doctor"},
		{"issues", "write", "POST", "repos/%s/issues"},
		{"pull requests", "write", "POST", "repos/%s/pulls"},
		{"workflows", "write", "PUT", "repos/%s/contents/.github/workflows/bot-sessions-doctor.yml"},
	}
)

// repoAccess is what a token's requests to one repository showed.
type repoAccess struct {
	// repo is the repository as OWNER/NAME.
	repo string
	// has and lacks hold each access that the token has and lacks.
	has, lacks []access
	// unread holds the reason that doctor can't read an access, or is
	// empty when it read each one.
	unread string
}

// defaultProbe sends one request to GitHub with gh, as the session's
// credentials when session is set, and as gh.TokenEnv otherwise.
func defaultProbe(e *env, session bool, host, method, path string) (int, string, error) {
	return e.gh.Probe(context.Background(), host, method, path, session)
}

// readAccess sends each access's request to repo, as OWNER/NAME on host, at
// the same time, and reads each answer. A 2xx or 422 answer means the
// token has the access. A 403 or 404 answer means it lacks it, unless the
// 403 names a rate limit.
func readAccess(e *env, session bool, host, repo string, accesses []access) repoAccess {
	type answer struct {
		status  int
		message string
		err     error
	}
	answers := make([]answer, len(accesses))
	var wg sync.WaitGroup
	for i, a := range accesses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, message, err := e.probe(e, session, host, a.method, fmt.Sprintf(a.path, repo))
			answers[i] = answer{status, message, err}
		}()
	}
	wg.Wait()
	r := repoAccess{repo: repo}
	for i, a := range accesses {
		ans := answers[i]
		switch {
		case ans.err != nil:
			r.setUnread(ans.err.Error())
		case ans.status >= 200 && ans.status < 300, ans.status == http.StatusUnprocessableEntity:
			r.has = append(r.has, a)
		case ans.status == http.StatusForbidden && strings.Contains(strings.ToLower(ans.message), "rate limit"),
			ans.status != http.StatusForbidden && ans.status != http.StatusNotFound:
			r.setUnread(strings.TrimSpace(fmt.Sprintf("%s %s answered %d %s", a.method, fmt.Sprintf(a.path, repo), ans.status, ans.message)))
		default:
			r.lacks = append(r.lacks, a)
		}
	}
	return r
}

// setUnread keeps the first reason, because one reason, such as bad
// credentials, usually explains each failed request.
func (r *repoAccess) setUnread(reason string) {
	if r.unread == "" {
		r.unread = reason
	}
}
