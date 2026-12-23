package main

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// cmdLineLimit is the most characters that cmd.exe runs in one command line.
const cmdLineLimit = 8191

func TestCodexCommandLinesFitCmd(t *testing.T) {
	installCodexHelper(t)
	e, wt := startedSession(t)
	rules := filepath.Join(wt, ".bot-sessions", "rules")
	for n := 1; n <= addedSlots; n++ {
		writeRule(t, rules, "added", fmt.Sprintf("topic%02d", n), fmt.Sprintf("# Added topic %d\n\nFollow added rule %d.", n, n))
	}
	if texts, err := e.sessionRules(wt); err != nil || len(texts) != len(rulesCalls()) {
		t.Fatalf("%d rule texts, %v, want one for each of %d calls", len(texts), err, len(rulesCalls()))
	}
	log := filepath.Join(t.TempDir(), "codex.log")
	t.Setenv("BOT_SESSIONS_CODEX_LOG", log)
	t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
	t.Setenv("BOT_SESSIONS_ARGS", filepath.Join(t.TempDir(), "args"))
	s := opening{Session: &session.Session{Agent: "codex", Mode: "build", Issue: 14, Worktree: wt}}
	args := sessionArgs(e.dir, sessionSelf, s)
	e.moveTo(wt)
	var stderr strings.Builder
	if code := e.run(args[1:], io.Discard, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	// The npm shim runs Node with the script, then the arguments as Go
	// quoted them, under a user folder of 20 characters.
	npm := `C:\Users\` + strings.Repeat("u", 20) + `\AppData\Roaming\npm`
	shim := `"` + npm + `\node.exe" "` + npm + `\node_modules\@openai\codex\bin\codex.js" `
	var stateChecked, launched bool
	for _, line := range strings.Split(strings.TrimSpace(readFile(t, log)), "\n") {
		var argv []string
		if err := json.Unmarshal([]byte(line), &argv); err != nil {
			t.Fatal(err)
		}
		quoted := make([]string, len(argv))
		for i, arg := range argv {
			quoted[i] = syscall.EscapeArg(arg)
		}
		command := shim + strings.Join(quoted, " ")
		run := strings.Join(argv[:min(len(argv), 1)], " ")
		switch {
		case slices.Contains(argv, "--remote-control"):
			run = "session server"
			launched = true
		case slices.Contains(argv, "app-server"):
			run = "app-server"
			stateChecked = stateChecked || strings.Contains(command, "hooks.state=")
		}
		if len(command) >= cmdLineLimit {
			t.Errorf("the %s command line has %d characters after cmd.exe expands the npm shim, want fewer than %d", run, len(command), cmdLineLimit)
		}
	}
	if !stateChecked || !launched {
		t.Fatalf("log lacks an app-server run with hooks.state (%v) or the session server (%v)", stateChecked, launched)
	}
}
