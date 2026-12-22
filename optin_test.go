package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
)

func runOptInCode(t *testing.T, e *env, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"opt-in"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestOptInWritesHooks(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	code, stdout, stderr := runOptInCode(t, e)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if want := "wrote .claude/settings.json; review and commit it\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	assertGolden(t, "opt-in-settings.json", readFile(t, filepath.Join(dir, ".claude", "settings.json")))
	if got := mustGit(t, dir, "status", "--porcelain"); got != "?? .claude/\n" {
		t.Errorf("git status = %q, want the folder untracked", got)
	}
}

func TestOptInAgentClaudeWritesTheDefaultFile(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	code, stdout, stderr := runOptInCode(t, e, "--agent", "claude")
	if code != 0 || stdout != "wrote .claude/settings.json; review and commit it\n" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	assertGolden(t, "opt-in-settings.json", readFile(t, filepath.Join(dir, ".claude", "settings.json")))
	if _, err := os.Stat(filepath.Join(dir, ".codex")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".codex: %v, want it missing", err)
	}
}

func TestOptInRefusesUnknownAgent(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	code, stdout, stderr := runOptInCode(t, e, "--agent", "gemini")
	if want := "bot-sessions opt-in: unknown agent \"gemini\"; choose claude or codex\n"; code != 2 || stdout != "" || stderr != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 2 and %q", code, stdout, stderr, want)
	}
	if _, err := os.Stat(filepath.Join(dir, ".claude")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".claude: %v, want it missing", err)
	}
}

func TestOptInKeepsOtherSettingsAndReplacesOldHooks(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".claude", "settings.json")
	writeFile(t, path, `{
  "permissions": {"allow": ["Bash(go test *)"]},
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [
        {"type": "command", "command": "lint-hook"},
        {"type": "command", "command": "bot-sessions guard"}
      ]}
    ],
    "SessionStart": [
      {"hooks": [{"type": "command", "command": "bot-sessions rules writing-style"}]}
    ]
  }
}
`)
	commitAll(t, dir, "settings")
	if code, _, stderr := runOptInCode(t, e); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(readFile(t, path)), &got); err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	_ = json.Unmarshal(claude.ProjectSettings(optInHooks()), &want)
	want["permissions"] = map[string]any{"allow": []any{"Bash(go test *)"}}
	hooks := want["hooks"].(map[string]any)
	lint := map[string]any{"matcher": "Bash", "hooks": []any{map[string]any{"type": "command", "command": "lint-hook"}}}
	hooks["PreToolUse"] = append([]any{lint}, hooks["PreToolUse"].([]any)...)
	gotJSON, _ := json.MarshalIndent(got, "", "  ")
	wantJSON, _ := json.MarshalIndent(want, "", "  ")
	if string(gotJSON) != string(wantJSON) {
		t.Errorf("settings =\n%s\nwant\n%s", gotJSON, wantJSON)
	}
	if got := mustGit(t, dir, "status", "--porcelain"); got != " M .claude/settings.json\n" {
		t.Errorf("git status = %q, want the file modified and unstaged", got)
	}
}

func TestOptInTwiceChangesNothing(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	runOptInCode(t, e)
	path := filepath.Join(dir, ".claude", "settings.json")
	first := readFile(t, path)
	code, stdout, _ := runOptInCode(t, e)
	if code != 0 || stdout != ".claude/settings.json already holds the current hooks; nothing changed\n" {
		t.Errorf("second run: exit code = %d, stdout = %q", code, stdout)
	}
	if got := readFile(t, path); got != first {
		t.Errorf("file changed on the second run:\n%s", got)
	}
}

func TestOptInKeepsCurrentHooksBeforeOtherGroups(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	runOptInCode(t, e)
	path := filepath.Join(dir, ".claude", "settings.json")
	var settings map[string]any
	_ = json.Unmarshal([]byte(readFile(t, path)), &settings)
	hooks := settings["hooks"].(map[string]any)
	own := map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "echo hi"}}}
	hooks["SessionStart"] = append(hooks["SessionStart"].([]any), own)
	data, _ := json.Marshal(settings)
	writeFile(t, path, string(data))
	code, stdout, _ := runOptInCode(t, e)
	if code != 0 || stdout != ".claude/settings.json already holds the current hooks; nothing changed\n" {
		t.Errorf("exit code = %d, stdout = %q, want nothing changed", code, stdout)
	}
	if got := readFile(t, path); got != string(data) {
		t.Errorf("file =\n%s\nwant it left as it was", got)
	}
}

func TestOptInRefusesBrokenSettings(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	_ = os.MkdirAll(filepath.Join(dir, ".claude"), 0o755)
	path := filepath.Join(dir, ".claude", "settings.json")
	writeFile(t, path, `{"hooks": [`)
	code, _, stderr := runOptInCode(t, e)
	if code != 1 || !strings.HasPrefix(stderr, "bot-sessions opt-in: .claude/settings.json: ") {
		t.Errorf("exit code = %d, stderr = %q, want the parse error", code, stderr)
	}
	if got := readFile(t, path); got != `{"hooks": [` {
		t.Errorf("file = %q, want it left as it was", got)
	}
}

// optInHooks returns the hooks that opt-in writes into Claude Code's
// settings.
func optInHooks() claude.Hooks {
	return claude.OptInHooks(rulesCalls())
}

// optInCommands lists every hook command that opt-in writes.
func optInCommands() []string {
	h := optInHooks()
	return append([]string{h.Shell}, h.Start...)
}

// hookBash finds the shell that Claude Code runs hooks with. On Windows that is
// Git Bash, because the bash.exe in system32 starts WSL instead. The search
// climbs from git.exe because Git for Windows puts git.exe in cmd or in
// mingw64/bin, one or two folders below bin/bash.exe.
func hookBash(t *testing.T) string {
	if runtime.GOOS != "windows" {
		bash, err := exec.LookPath("bash")
		if err != nil {
			t.Skip("bash is not installed")
		}
		return bash
	}
	if bash := os.Getenv("CLAUDE_CODE_GIT_BASH_PATH"); bash != "" {
		return bash
	}
	if git, err := exec.LookPath("git"); err == nil {
		dir := filepath.Dir(git)
		for range 3 {
			bash := filepath.Join(dir, "bin", "bash.exe")
			if _, err := os.Stat(bash); err == nil {
				return bash
			}
			dir = filepath.Dir(dir)
		}
	}
	t.Skip("Git Bash is not installed; Claude Code runs hooks with it on Windows")
	return ""
}

func TestOptInHooksDoNothingWithoutBotSessions(t *testing.T) {
	t.Parallel()
	bash := hookBash(t)
	stubs := t.TempDir()
	writeFile(t, filepath.Join(stubs, "bot-sessions"), "#!/bin/sh\necho \"ran $*\"\n")
	_ = os.Chmod(filepath.Join(stubs, "bot-sessions"), 0o755)
	runHook := func(command, path string) string {
		cmd := exec.Command(bash, "-c", command)
		cmd.Env = append(os.Environ(), "PATH="+path, "BOT_SESSIONS_PROGRAM=")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s with PATH=%s: %v\n%s", command, path, err, out)
		}
		return string(out)
	}
	for _, c := range optInCommands() {
		if out := runHook(c, t.TempDir()); out != "" {
			t.Errorf("%s without bot-sessions printed %q, want nothing", c, out)
		}
		if out := runHook(c, stubs); !strings.HasPrefix(out, "ran ") {
			t.Errorf("%s with bot-sessions printed %q, want the stub's line", c, out)
		}
	}
}

func TestRepositoryApprovalUsesSessionProgram(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	program := filepath.Join(dir, "session program")
	for path, message := range map[string]string{program: "session", filepath.Join(dir, "bot-sessions"): "other"} {
		if err := os.WriteFile(path, []byte("#!/bin/sh\necho "+message+" \"$@\"\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	bash := hookBash(t)
	for _, tc := range []struct{ self, path, want string }{
		{program, dir, "session approval"},
		{program + ".moved", dir, "other approval"},
		{program + ".moved", t.TempDir(), ""},
	} {
		cmd := exec.Command(bash, "-c", optInHooks().Shell)
		cmd.Env = append(os.Environ(), "PATH="+tc.path, "BOT_SESSIONS_PROGRAM="+filepath.ToSlash(tc.self))
		out, err := cmd.CombinedOutput()
		if tc.want == "" {
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 127 {
				t.Fatalf("missing approval program: %s, %v", out, err)
			}
		} else if err != nil || strings.TrimSpace(string(out)) != tc.want {
			t.Fatalf("repository approval: %s, %v, want %s", out, err, tc.want)
		}
	}
}

func TestRepoHooksFindsOptInHooks(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	runOptInCode(t, e)
	self := filepath.Join(t.TempDir(), "bot-sessions")
	e.lookPath = func(file string) (string, error) {
		if file == "bot-sessions" {
			return self, nil
		}
		return "", errors.New("not found")
	}
	if rules := e.repoRules(dir); len(rules) != len(rulesCalls()) {
		t.Errorf("repoRules = %v, want every rules call", rules)
	}
}
