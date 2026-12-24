package gh

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseWrite(t *testing.T) {
	t.Parallel()
	tests := []struct {
		line, envRepo string
		want          Write
	}{
		{"issue comment 12 --body-file c.md", "", Write{IsWrite: true, Numbers: []string{"12"},
			Files: []FileArg{{Flag: "--body-file", Path: "c.md", Index: 4}}}},
		{"issue edit 12 13 --title T", "", Write{IsWrite: true, Numbers: []string{"12", "13"}, Titles: []string{"T"}}},
		{"issue close https://github.com/o/r/issues/7 --comment x", "o/env", Write{IsWrite: true, Repo: "github.com/o/r", Numbers: []string{"7"}, Bodies: []string{"x"}}},
		{"pr edit 3 --body-file=b.md", "", Write{IsWrite: true, Numbers: []string{"3"},
			Files: []FileArg{{Flag: "--body-file", Path: "b.md", Prefix: "--body-file=", Index: 3}}}},
		{"pr edit --title T", "", Write{IsWrite: true, CurrentPR: true, Titles: []string{"T"}}},
		{"pr review -c -b x", "", Write{IsWrite: true, CurrentPR: true, Bodies: []string{"x"}}},
		{"pr create -f --title T -d --body B", "", Write{IsWrite: true, Created: true, Titles: []string{"T"}, Bodies: []string{"B"}}},
		{"pr merge -d -s 12", "", Write{IsWrite: true, Numbers: []string{"12"}}},
		{"pr review -r -F body.md", "", Write{IsWrite: true, CurrentPR: true,
			Files: []FileArg{{Flag: "-F", Path: "body.md", Index: 4}}}},
		{"pr review -a 12", "", Write{IsWrite: true, Numbers: []string{"12"}}},
		{"pr merge feat/x", "", Write{IsWrite: true, PRBranch: "feat/x"}},
		{"api graphql --input q.json", "", Write{IsWrite: true, Files: []FileArg{{Flag: "--input", Path: "q.json", Index: 3}}}},
		{"api graphql --input q.json -f query={viewer{login}}", "", Write{IsWrite: true, Files: []FileArg{{Flag: "--input", Path: "q.json", Index: 3}},
			Bodies: []string{"query={viewer{login}}"}}},
		{"issue develop -c 12", "", Write{IsWrite: true, Numbers: []string{"12"}}},
		{"issue develop 12 -b main", "", Write{IsWrite: true, Numbers: []string{"12"}}},
		{"issue transfer 4 o/other", "", Write{IsWrite: true, Numbers: []string{"4"}}},
		{"api --method POST repos/o/r/issues/5/dependencies/blocked_by -F issue_id=9", "", Write{IsWrite: true, Repo: "o/r", Numbers: []string{"5"}, Bodies: []string{"issue_id=9"}}},
		{"api repos/{owner}/{repo}/issues/5/comments -F body=@c.md", "o/env", Write{IsWrite: true, Repo: "o/env", Numbers: []string{"5"},
			Files: []FileArg{{Flag: "-F", Path: "c.md", Prefix: "body=@", Index: 3}}}},
		{"api graphql -f query=mutation{closeIssue(input:{issueId:\"x\"}){clientMutationId}}", "", Write{IsWrite: true,
			Bodies: []string{"query=mutation{closeIssue(input:{issueId:\"x\"}){clientMutationId}}"}}},
		{"label create x", "", Write{IsWrite: true}},
		{"issue comment 12 --repo o/flag -b x", "o/env", Write{IsWrite: true, Repo: "o/flag", Numbers: []string{"12"}, Bodies: []string{"x"}}},
		{"issue comment 12 -b x", "o/env", Write{IsWrite: true, Repo: "o/env", Numbers: []string{"12"}, Bodies: []string{"x"}}},
		{"issue view 12", "", Write{}},
		{"pr checks 3", "", Write{}},
		{"api repos/o/r/issues/5", "", Write{}},
		{"api --method GET repos/o/r/issues/5 -F per_page=1", "", Write{}},
		{"api graphql -f query={viewer{login}}", "", Write{}},
		{"issue close 12 --help", "", Write{}},
		{"auth git-credential get", "", Write{}},
	}
	for _, tt := range tests {
		fields := strings.Fields(tt.line)
		got := ParseWrite(fields, tt.envRepo)
		if tt.want.Repo == "" {
			tt.want.Repo = tt.envRepo
		}
		if tt.want.Command == "" {
			tt.want.Command = fields[0] + " " + fields[1]
			if fields[0] == "api" {
				tt.want.Command = "api"
			}
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("ParseWrite(%q) = %+v, want %+v", tt.line, got, tt.want)
		}
	}
}

func TestParseRead(t *testing.T) {
	t.Parallel()
	tests := []struct {
		line, envRepo string
		want          Read
		ok            bool
	}{
		{"issue view 9", "", Read{Command: "issue view", Arg: "9"}, true},
		{"issue view #9", "o/env", Read{Command: "issue view", Repo: "o/env", Arg: "9"}, true},
		{"issue view 9 --repo o/r", "o/env", Read{Command: "issue view", Repo: "o/r", Arg: "9", Flags: map[string][]string{"--repo": {"o/r"}}}, true},
		{"issue view -R o/r 9", "", Read{Command: "issue view", Repo: "o/r", Arg: "9", Flags: map[string][]string{"--repo": {"o/r"}}}, true},
		{"issue view --repo=o/r 9", "", Read{Command: "issue view", Repo: "o/r", Arg: "9", Flags: map[string][]string{"--repo": {"o/r"}}}, true},
		{"issue view https://github.com/o/r/issues/9", "o/env", Read{Command: "issue view", Repo: "github.com/o/r", Arg: "9"}, true},
		{"issue view 9 --json title", "", Read{}, false},
		{"issue view 9 --jq .title", "", Read{}, false},
		{"issue view 9 --web", "", Read{}, false},
		{"issue view 9 --comments", "", Read{}, false},
		{"issue view 9 -c", "", Read{}, false},
		{"issue view 9 --help", "", Read{}, false},
		{"issue view 9 --repo", "", Read{}, false},
		{"issue view", "", Read{}, false},
		{"issue view 9 10", "", Read{}, false},
		{"issue view feat/x", "", Read{}, false},
		{"pr view", "", Read{}, false},
		{"pr view feat/x", "", Read{Command: "pr view", Arg: "feat/x"}, true},
		{"pr view https://github.com/o/r/pull/30", "", Read{Command: "pr view", Repo: "github.com/o/r", Arg: "30"}, true},
		{"pr view 30 --web", "", Read{}, false},
		{"pr view 30 31", "", Read{}, false},
		{"issue list -s closed -L 5", "", Read{Command: "issue list", Flags: map[string][]string{"--state": {"closed"}, "--limit": {"5"}}}, true},
		{"pr list --state=merged", "", Read{Command: "pr list", Flags: map[string][]string{"--state": {"merged"}}}, true},
		{"issue list 9", "", Read{}, false},
		{"issue list --label bug", "", Read{}, false},
		{"pr list --search x", "", Read{}, false},
		{"pr checks 30", "", Read{Command: "pr checks", Arg: "30"}, true},
		{"pr checks 30 --watch", "", Read{}, false},
		{"run view 77 --log-failed", "", Read{Command: "run view", Arg: "77", Flags: map[string][]string{"--log-failed": {""}}}, true},
		{"run view 77 --log-failed=true", "", Read{}, false},
		{"run view 77 --job 5 --log-failed", "", Read{}, false},
		{"issue comment 9 --body x", "", Read{}, false},
		{"api repos/o/r/issues/9", "", Read{}, false},
		{"search issues x", "", Read{}, false},
	}
	for _, tt := range tests {
		got, ok := ParseRead(strings.Fields(tt.line), tt.envRepo)
		if ok != tt.ok || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("ParseRead(%q) = %+v, %v, want %+v, %v", tt.line, got, ok, tt.want, tt.ok)
		}
	}
}
