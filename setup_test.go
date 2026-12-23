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
	if want := []string{"--model", "opus", setupText("claude")}; len(args) < 3 || !slices.Equal(args[len(args)-3:], want) {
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

func TestSetupRunsCodexWithoutClaude(t *testing.T) {
	installCodexHelper(t)
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, runtime.GOOS)
	e.lookPath = missingTool("claude")
	sub := filepath.Join(e.dir, "docs")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	e.moveTo(sub)
	file := filepath.Join(t.TempDir(), "args")
	t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
	t.Setenv("BOT_SESSIONS_ARGS", file)
	var stdout, stderr strings.Builder
	if code := e.run([]string{"setup", "--agent", "codex"}, &stdout, &stderr); code != 0 || stderr.String() != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr.String())
	}
	var args []string
	if err := json.Unmarshal([]byte(readFile(t, file)), &args); err != nil {
		t.Fatal(err)
	}
	if len(args) == 0 || args[len(args)-1] != setupText("codex") || !strings.Contains(args[len(args)-1], "Run `bot-sessions doctor --agent codex`.") {
		t.Errorf("args = %q, want them to end with the Codex setup prompt", args)
	}
	if got := readFile(t, file+".mode"); got != "setup" {
		t.Errorf("%s = %q, want setup", modeEnv, got)
	}
	if got := readFile(t, file+".worktree"); !e.samePath(got, sub) {
		t.Errorf("%s = %q, want %q", worktreeEnv, got, sub)
	}
}

func TestSetupPrompt(t *testing.T) {
	t.Parallel()
	for _, agent := range []string{"claude", "codex"} {
		assertGolden(t, "setup-prompt-"+agent, setupText(agent))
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

func TestSetupCodexAdvice(t *testing.T) {
	t.Parallel()
	const unix = "curl -fsSL https://chatgpt.com/codex/install.sh | sh"
	for system, fix := range map[string]string{
		"windows": `powershell -ExecutionPolicy ByPass -c "irm https://chatgpt.com/codex/install.ps1 | iex"`,
		"darwin":  unix,
		"linux":   unix,
	} {
		for _, tt := range []struct{ name, version, want string }{
			{"missing", "", "codex is not installed; install it with: " + fix},
			{"old", "codex-cli 0.175.0", "codex 0.175.0 is older than 0.176.0, the oldest version bot-sessions works with; update it with: " + fix},
		} {
			t.Run(system+" "+tt.name, func(t *testing.T) {
				e := testEnv(t, newStartRepo(t))
				fakeStart(t, e, system)
				if tt.version == "" {
					e.lookPath = missingTool("claude", "codex")
				} else {
					e.lookPath = missingTool("claude")
					e.toolVersion = fakeVersionOutput("codex", tt.version)
				}
				var stdout, stderr strings.Builder
				code := e.run([]string{"setup", "--agent", "codex"}, &stdout, &stderr)
				if want := "bot-sessions setup: " + tt.want + "\n"; code != 1 || stderr.String() != want {
					t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr.String(), want)
				}
			})
		}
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
