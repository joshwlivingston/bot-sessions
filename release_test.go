package main

import (
	"errors"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
)

func TestCICheck(t *testing.T) {
	t.Parallel()
	green := gh.Run{ID: 1, Workflow: "ci", Status: "completed", Conclusion: "success", URL: "https://x/runs/1"}
	tests := []struct {
		name string
		runs []gh.Run
		want string
	}{
		{"green", []gh.Run{green}, ""},
		{"skipped next to green", []gh.Run{green, {ID: 2, Workflow: "docs", Status: "completed", Conclusion: "skipped", URL: "https://x/runs/2"}}, ""},
		{"failed", []gh.Run{green, {ID: 3, Workflow: "lint", Status: "completed", Conclusion: "failure", URL: "https://x/runs/3"}},
			"commit 0123456 has CI runs that failed or are still running:\n  lint run 3 is failure: https://x/runs/3"},
		{"pending", []gh.Run{{ID: 4, Workflow: "ci", Status: "in_progress", URL: "https://x/runs/4"}},
			"commit 0123456 has CI runs that failed or are still running:\n  ci run 4 is in_progress: https://x/runs/4"},
		{"only skipped", []gh.Run{{ID: 5, Workflow: "ci", Status: "completed", Conclusion: "skipped", URL: "https://x/runs/5"}},
			"commit 0123456 lacks a CI run that succeeded; each of its runs was skipped or neutral"},
		{"without runs", nil, "commit 0123456 lacks CI runs from a push; a release waits until one passes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := &env{fetchCommitRuns: func(_ *env, root, remote, sha string) ([]gh.Run, error) {
				if root != "/r" || remote != "upstream" || sha != "0123456789" {
					t.Errorf("fetchCommitRuns(%q, %q, %q)", root, remote, sha)
				}
				return tt.runs, nil
			}}
			err := e.ciCheck("/r", "upstream", "0123456789")
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != tt.want {
				t.Errorf("ciCheck = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCICheckFetchFails(t *testing.T) {
	t.Parallel()
	e := &env{fetchCommitRuns: func(*env, string, string, string) ([]gh.Run, error) {
		return nil, errors.New("HTTP 401")
	}}
	if err := e.ciCheck("/r", "origin", "0123456789"); err == nil || err.Error() != "listing the CI runs of commit 0123456: HTTP 401" {
		t.Errorf("ciCheck = %v", err)
	}
}
