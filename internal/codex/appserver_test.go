package codex

import (
	"bytes"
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
