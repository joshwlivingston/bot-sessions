package codex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestRename(t *testing.T) {
	t.Parallel()
	replies := `{"id":1,"result":{}}
{"method":"thread/started","params":{}}
{"id":2,"result":{}}
`
	var sent bytes.Buffer
	a, err := newAppServer(strings.NewReader(replies), &sent)
	if err != nil {
		t.Fatal(err)
	}
	if err := rename(a, "019a-thread", "bot-sessions/617 (build)"); err != nil {
		t.Fatal(err)
	}
	want := `{"id":1,"method":"initialize","params":{"capabilities":{"experimentalApi":true},"clientInfo":{"name":"bot-sessions","version":"1"}}}
{"method":"initialized"}
{"id":2,"method":"thread/name/set","params":{"name":"bot-sessions/617 (build)","threadId":"019a-thread"}}
`
	if sent.String() != want {
		t.Fatalf("sent\n%s\nwant\n%s", sent.String(), want)
	}
}

func TestRenameError(t *testing.T) {
	t.Parallel()
	replies := `{"id":1,"result":{}}
{"id":2,"error":{"code":-32600,"message":"no rollout found for thread id 019a-thread"}}
`
	a, err := newAppServer(strings.NewReader(replies), &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	err = rename(a, "019a-thread", "bot-sessions/617 (build)")
	if want := "codex thread/name/set: no rollout found for thread id 019a-thread"; err == nil || err.Error() != want {
		t.Fatalf("error %v, want %q", err, want)
	}
}

type sentCall struct {
	Method string
	Params map[string]any
}

// startScripted runs startThread against replies, which follow the reply
// to initialize, and returns the calls it sent after initialized.
func startScripted(t *testing.T, replies, dir, root string) ([]sentCall, string, error) {
	t.Helper()
	var sent bytes.Buffer
	a, err := newAppServer(strings.NewReader(`{"id":1,"result":{}}`+"\n"+replies), &sent)
	if err != nil {
		t.Fatal(err)
	}
	thread, _, err := startThread(a, dir, root, "go", map[string]any{})
	var calls []sentCall
	dec := json.NewDecoder(&sent)
	for {
		var c sentCall
		if dec.Decode(&c) != nil {
			break
		}
		if c.Method != "initialize" && c.Method != "initialized" {
			calls = append(calls, c)
		}
	}
	return calls, thread, err
}

func methods(calls []sentCall) []string {
	var names []string
	for _, c := range calls {
		names = append(names, c.Method)
	}
	return names
}

func TestStartThreadFindsProjectOnLaterPage(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"/repos/app/.bot-sessions/worktrees/issue-1", "/repos/app/.bot-sessions/worktrees/issue-2"} {
		replies := `{"id":2,"result":{"data":[{"id":"p-other","name":"other","roots":[{"path":"/repos/other"}]}],"nextCursor":"c2"}}
{"id":3,"result":{"data":[{"id":"p-app","name":"My app","roots":[{"path":"/repos/app"}]}],"nextCursor":null}}
{"id":4,"result":{"thread":{"id":"t1","projectId":"p-app"}}}
{"id":5,"result":{"turn":{"id":"u1"}}}
`
		calls, thread, err := startScripted(t, replies, dir, "/repos/app")
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"project/list", "project/list", "thread/start", "turn/start"}; !slices.Equal(methods(calls), want) || thread != "t1" {
			t.Fatalf("calls %v and thread %q, want %v and t1", methods(calls), thread, want)
		}
		if got := calls[1].Params["cursor"]; got != "c2" {
			t.Errorf("second project/list cursor %v, want c2", got)
		}
		if p := calls[2].Params; p["projectId"] != "p-app" || p["cwd"] != dir {
			t.Errorf("thread/start params %v, want projectId p-app and cwd %s", p, dir)
		}
	}
}

func TestStartThreadCreatesProject(t *testing.T) {
	t.Parallel()
	start := func(dir, root string) []sentCall {
		replies := `{"id":2,"result":{"data":[{"id":"p-one","name":"app","roots":[{"path":"/one/app"}]}]}}
{"id":3,"result":{"project":{"id":"p-new","name":"app","roots":[{"path":"` + root + `"}]}}}
{"id":4,"result":{"thread":{"id":"t1","projectId":"p-new"}}}
{"id":5,"result":{"turn":{"id":"u1"}}}
`
		calls, _, err := startScripted(t, replies, dir, root)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"project/list", "project/create", "thread/start", "turn/start"}; !slices.Equal(methods(calls), want) {
			t.Fatalf("calls %v, want %v", methods(calls), want)
		}
		if p := calls[2].Params; p["projectId"] != "p-new" || p["cwd"] != dir {
			t.Errorf("thread/start params %v, want projectId p-new and cwd %s", p, dir)
		}
		return calls
	}
	first := start("/two/app/.bot-sessions/worktrees/issue-1", "/two/app")
	create := first[1].Params
	if create["name"] != "app" || fmt.Sprint(create["roots"]) != "[map[path:/two/app]]" {
		t.Errorf("project/create params %v, want name app and the root /two/app", create)
	}
	second := start("/two/app/.bot-sessions/worktrees/issue-2", "/two/app")
	other := start("/three/app/.bot-sessions/worktrees/issue-1", "/three/app")
	key := create["idempotencyKey"]
	if key != second[1].Params["idempotencyKey"] || key == other[1].Params["idempotencyKey"] {
		t.Errorf("idempotency keys %v, %v and %v, want the first two equal and the third different", key, second[1].Params["idempotencyKey"], other[1].Params["idempotencyKey"])
	}
}

func TestStartThreadStopsBeforeFirstTurn(t *testing.T) {
	t.Parallel()
	const dir, root = "/repos/app/.bot-sessions/worktrees/issue-1", "/repos/app"
	tests := []struct {
		name, replies, err string
		sent               []string
	}{
		{
			name:    "list fails",
			replies: `{"id":2,"error":{"code":-32600,"message":"database locked"}}`,
			err:     "finding the Codex project of /repos/app: codex project/list: database locked",
			sent:    []string{"project/list"},
		},
		{
			name: "create fails",
			replies: `{"id":2,"result":{"data":[]}}
{"id":3,"error":{"code":-32600,"message":"invalid root"}}`,
			err:  "creating the Codex project of /repos/app: codex project/create: invalid root",
			sent: []string{"project/list", "project/create"},
		},
		{
			name: "create lacks an ID",
			replies: `{"id":2,"result":{"data":[]}}
{"id":3,"result":{"project":{}}}`,
			err:  "creating the Codex project of /repos/app: codex project/create: the reply lacks a project ID",
			sent: []string{"project/list", "project/create"},
		},
		{
			name: "thread lacks the project",
			replies: `{"id":2,"result":{"data":[{"id":"p-app","roots":[{"path":"/repos/app"}]}]}}
{"id":3,"result":{"thread":{"id":"t1","projectId":null}}}`,
			err:  `codex thread/start put the thread in the project "" instead of "p-app", the Codex project of /repos/app`,
			sent: []string{"project/list", "thread/start"},
		},
		{
			name: "thread in another project",
			replies: `{"id":2,"result":{"data":[{"id":"p-app","roots":[{"path":"/repos/app"}]}]}}
{"id":3,"result":{"thread":{"id":"t1","projectId":"p-other"}}}`,
			err:  `codex thread/start put the thread in the project "p-other" instead of "p-app", the Codex project of /repos/app`,
			sent: []string{"project/list", "thread/start"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			calls, _, err := startScripted(t, tt.replies+"\n", dir, root)
			if err == nil || err.Error() != tt.err {
				t.Errorf("error %v, want %q", err, tt.err)
			}
			if !slices.Equal(methods(calls), tt.sent) {
				t.Errorf("calls %v, want %v", methods(calls), tt.sent)
			}
		})
	}
}

// assignScripted runs assignThread against replies, which follow the reply
// to initialize, and returns the calls it sent after initialized.
func assignScripted(t *testing.T, replies string) ([]sentCall, error) {
	t.Helper()
	var sent bytes.Buffer
	a, err := newAppServer(strings.NewReader(`{"id":1,"result":{}}`+"\n"+replies), &sent)
	if err != nil {
		t.Fatal(err)
	}
	err = assignThread(a, "/repos/app", "t1")
	var calls []sentCall
	dec := json.NewDecoder(&sent)
	for {
		var c sentCall
		if dec.Decode(&c) != nil {
			break
		}
		if c.Method != "initialize" && c.Method != "initialized" {
			calls = append(calls, c)
		}
	}
	return calls, err
}

func TestAssignThread(t *testing.T) {
	t.Parallel()
	const list = `{"id":3,"result":{"data":[{"id":"p-app","roots":[{"path":"/repos/app"}]}]}}`
	tests := []struct {
		name, replies, err string
		sent               []string
	}{
		{
			name:    "thread in a project",
			replies: `{"id":2,"result":{"thread":{"id":"t1","projectId":"p-old"}}}`,
			sent:    []string{"thread/read"},
		},
		{
			name: "new thread",
			replies: `{"id":2,"result":{"thread":{"id":"t1","projectId":null}}}
` + list + `
{"id":4,"result":{"thread":{"id":"t1","projectId":"p-app"}}}`,
			sent: []string{"thread/read", "project/list", "thread/metadata/update"},
		},
		{
			name: "update fails",
			replies: `{"id":2,"result":{"thread":{"id":"t1"}}}
` + list + `
{"id":4,"error":{"code":-32600,"message":"thread not found"}}`,
			err:  "codex thread/metadata/update: thread not found",
			sent: []string{"thread/read", "project/list", "thread/metadata/update"},
		},
		{
			name: "update unconfirmed",
			replies: `{"id":2,"result":{"thread":{"id":"t1"}}}
` + list + `
{"id":4,"result":{"thread":{"id":"t1","projectId":null}}}`,
			err:  `codex thread/metadata/update put the thread in the project "" instead of "p-app"`,
			sent: []string{"thread/read", "project/list", "thread/metadata/update"},
		},
		{
			name:    "read fails",
			replies: `{"id":2,"error":{"code":-32600,"message":"no thread t1"}}`,
			err:     "codex thread/read: no thread t1",
			sent:    []string{"thread/read"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			calls, err := assignScripted(t, tt.replies+"\n")
			if got := fmt.Sprint(err); tt.err == "" && err != nil || tt.err != "" && got != tt.err {
				t.Errorf("error %v, want %q", err, tt.err)
			}
			if !slices.Equal(methods(calls), tt.sent) {
				t.Fatalf("calls %v, want %v", methods(calls), tt.sent)
			}
			if tt.name == "new thread" {
				if p := calls[2].Params; p["threadId"] != "t1" || p["projectId"] != "p-app" || len(p) != 2 {
					t.Errorf("thread/metadata/update params %v, want only threadId t1 and projectId p-app", p)
				}
			}
		})
	}
}

func TestAssignThreadRetries(t *testing.T) {
	t.Parallel()
	failed := `{"id":2,"result":{"thread":{"id":"t1"}}}
{"id":3,"error":{"code":-32600,"message":"database locked"}}
`
	for range 2 {
		if _, err := assignScripted(t, failed); err == nil {
			t.Fatal("assignThread succeeded, want the project/list error")
		}
	}
	retry := `{"id":2,"result":{"thread":{"id":"t1"}}}
{"id":3,"result":{"data":[{"id":"p-app","roots":[{"path":"/repos/app"}]}]}}
{"id":4,"result":{"thread":{"id":"t1","projectId":"p-app"}}}
`
	if _, err := assignScripted(t, retry); err != nil {
		t.Fatal(err)
	}
}

func TestAssignPromptBlocks(t *testing.T) {
	t.Parallel()
	for input, want := range map[string]string{
		"not json":                               `{"decision":"block","reason":"bot-sessions couldn't put this conversation in the Codex project of /repos/app: reading the hook input: invalid character 'o' in literal null (expecting 'u'). Send the prompt again to retry."}` + "\n",
		`{"hook_event_name":"UserPromptSubmit"}`: `{"decision":"block","reason":"bot-sessions couldn't put this conversation in the Codex project of /repos/app: the hook input lacks a session_id. Send the prompt again to retry."}` + "\n",
	} {
		if got := string(AssignPrompt("/repos/app", strings.NewReader(input))); got != want {
			t.Errorf("AssignPrompt(%q) = %s, want %s", input, got, want)
		}
	}
}
