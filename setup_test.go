package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestSetupRunsSessionInCallersFolder(t *testing.T) {
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, runtime.GOOS)
	// The session's bot-sessions doctor check reports gh.
	e.lookPath = missingTool("gh")
	sub := filepath.Join(e.dir, "docs")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	e.moveTo(sub)
	e.claude.NewCmd = func(ctx context.Context, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, os.Args[0], args...)
	}
	t.Setenv("BOT_SESSIONS_HELPER", "claude-args")
	file := filepath.Join(t.TempDir(), "args.json")
	t.Setenv("BOT_SESSIONS_ARGS", file)
	var stdout, stderr strings.Builder
	if code := e.run([]string{"setup", "--agent-args", "--model opus"}, &stdout, &stderr); code != 0 || stderr.String() != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr.String())
	}
	var args []string
	if err := json.Unmarshal([]byte(readFile(t, file)), &args); err != nil {
		t.Fatal(err)
	}
	if want := []string{"--model", "opus", setupPrompt}; len(args) < 3 || !slices.Equal(args[len(args)-3:], want) {
		t.Errorf("args = %q, want them to end with --model opus and the setup prompt", args)
	}
	if got := readFile(t, file+".mode"); got != "setup" {
		t.Errorf("%s = %q, want setup", modeEnv, got)
	}
	if got := readFile(t, file+".worktree"); !e.samePath(got, sub) {
		t.Errorf("%s = %q, want %q", worktreeEnv, got, sub)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 0 {
		t.Errorf("records after = %+v, %v, want none", records, err)
	}
}

func TestSetupStopsWithoutClaude(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, runtime.GOOS)
	e.lookPath = missingTool("claude")
	var stdout, stderr strings.Builder
	if code := e.run([]string{"setup"}, &stdout, &stderr); code != 1 || !strings.HasPrefix(stderr.String(), "bot-sessions setup: ") || !strings.Contains(stderr.String(), "claude") {
		t.Errorf("exit code = %d, stderr = %q, want 1 and the missing claude", code, stderr.String())
	}
}

func TestSetupRefusesArguments(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	var stdout, stderr strings.Builder
	if code := e.run([]string{"setup", "extra"}, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "Usage:\n  bot-sessions setup") {
		t.Errorf("exit code = %d, stderr = %q, want 2 and the usage", code, stderr.String())
	}
}
