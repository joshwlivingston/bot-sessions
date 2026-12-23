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
	if want := claudeWrote(dir); stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	assertGolden(t, "opt-in-settings.json", readFile(t, filepath.Join(dir, ".claude", "settings.json")))
	assertGolden(t, "opt-in-mcp.json", readFile(t, filepath.Join(dir, ".mcp.json")))
	if got := mustGit(t, dir, "status", "--porcelain"); got != "?? .claude/\n?? .mcp.json\n" {
		t.Errorf("git status = %q, want the folder and .mcp.json untracked", got)
	}
}

func TestOptInFromSubfolder(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, sub, answer, agent string
		terminal                 bool
		code                     int
		written                  bool
	}{
		{"root", "", "", "claude", false, 0, true},
		{"yes", "sub", "y", "claude", true, 0, true},
		{"no", "sub", "n", "claude", true, 0, false},
		{"without a terminal", "sub", "", "claude", false, 1, false},
		{"codex without a terminal", "sub", "", "codex", false, 1, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := newRepo(t)
			e := testEnv(t, dir)
			sub := filepath.Join(dir, tt.sub)
			if tt.sub != "" {
				if err := os.Mkdir(sub, 0o755); err != nil {
					t.Fatal(err)
				}
				e.moveTo(sub)
			}
			e.stdinIsTerminal = func() bool { return tt.terminal }
			setStdin(e, tt.answer+"\n")
			code, stdout, stderr := runOptInCode(t, e, "--agent", tt.agent)
			question := sub + " is inside the Git repository " + dir + ". Write the hooks into " + dir + "? [y/N] "
			var wantOut, wantErr string
			switch tt.name {
			case "root":
				wantOut = claudeWrote(dir)
			case "yes":
				wantOut = question + claudeWrote(dir)
			case "no":
				wantOut = question + "nothing changed\n"
			case "without a terminal":
				wantErr = "bot-sessions opt-in: " + sub + " is inside the Git repository " + dir + ". To write the hooks there, run bot-sessions -C " + shellQuote(dir) + " opt-in. To make " + sub + " its own repository, run git init there.\n"
			default:
				wantErr = "bot-sessions opt-in: " + sub + " is inside the Git repository " + dir + ". To write the hooks there, run bot-sessions -C " + shellQuote(dir) + " opt-in --agent codex. To make " + sub + " its own repository, run git init there.\n"
			}
			if code != tt.code || stdout != wantOut || stderr != wantErr {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want %d, %q and %q", code, stdout, stderr, tt.code, wantOut, wantErr)
			}
			_, err := os.Stat(filepath.Join(dir, ".claude", "settings.json"))
			if written := err == nil; written != tt.written {
				t.Errorf("settings written = %v, want %v", written, tt.written)
			}
			if _, err := os.Stat(filepath.Join(sub, ".claude")); tt.sub != "" && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s: %v, want it missing", filepath.Join(sub, ".claude"), err)
			}
		})
	}
}

func TestOptInAgentClaudeWritesTheDefaultFile(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	code, stdout, stderr := runOptInCode(t, e, "--agent", "claude")
	if code != 0 || stdout != claudeWrote(dir) {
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
	if got := mustGit(t, dir, "status", "--porcelain"); got != " M .claude/settings.json\n?? .mcp.json\n" {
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
	if code != 0 || stdout != ".claude/settings.json and .mcp.json in "+dir+" already hold the current hooks; nothing changed\n" {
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
	if code != 0 || stdout != ".claude/settings.json and .mcp.json in "+dir+" already hold the current hooks; nothing changed\n" {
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
	return append([]string{h.Tool}, h.Start...)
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
		cmd := exec.Command(bash, "-c", optInHooks().Tool)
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

// claudeWrote is what opt-in prints when it writes both of Claude Code's
// files into root.
func claudeWrote(root string) string {
	return "wrote .claude/settings.json in " + root + "; review and commit it\nwrote .mcp.json in " + root + "; review and commit it\n" + claudeTrustSteps
}

const claudeTrustSteps = `Before Claude Code starts the bot-sessions MCP server:
  1. Approve the bot-sessions server from .mcp.json when Claude Code asks at its next start, or in /mcp.
  2. Keep bot-sessions on PATH.
`

func TestOptInKeepsOtherMCPServers(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	path := filepath.Join(dir, ".mcp.json")
	writeFile(t, path, `{"mcpServers": {"other": {"command": "other"}, "bot-sessions": {"command": "old"}}}`)
	if code, _, stderr := runOptInCode(t, e); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	var got struct{ MCPServers map[string]map[string]any }
	if err := json.Unmarshal([]byte(readFile(t, path)), &got); err != nil {
		t.Fatal(err)
	}
	if got.MCPServers["other"]["command"] != "other" || got.MCPServers["bot-sessions"]["command"] != "bot-sessions" {
		t.Errorf(".mcp.json servers = %v, want other kept and bot-sessions current", got.MCPServers)
	}
	for _, broken := range []string{`{"mcpServers": [`, "null", `{"mcpServers": []}`} {
		writeFile(t, path, broken)
		if code, _, stderr := runOptInCode(t, e); code != 1 || !strings.HasPrefix(stderr, "bot-sessions opt-in: .mcp.json: ") {
			t.Errorf(".mcp.json %s: exit code = %d, stderr = %q", broken, code, stderr)
		}
	}
	writeFile(t, path, " \n")
	if code, _, stderr := runOptInCode(t, e); code != 0 || !strings.Contains(readFile(t, path), `"bot-sessions"`) {
		t.Errorf("blank .mcp.json: exit code = %d, stderr = %q, want a new file", code, stderr)
	}
}

const codexTrustSteps = `Before Codex runs these hooks:
  1. Trust this project in Codex.
  2. Open /hooks in Codex and trust each bot-sessions hook. Trust them again after each change to .codex/hooks.json.
  3. Keep bot-sessions on PATH.
`

func TestOptInCodexWritesFiles(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	code, stdout, stderr := runOptInCode(t, e, "--agent", "codex")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if want := "wrote .codex/config.toml in " + dir + "; review and commit it\nwrote .codex/hooks.json in " + dir + "; review and commit it\n" + codexTrustSteps; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	assertGolden(t, "opt-in-codex-config.toml", readFile(t, filepath.Join(dir, ".codex", "config.toml")))
	assertGolden(t, "opt-in-codex-hooks.json", readFile(t, filepath.Join(dir, ".codex", "hooks.json")))
	if got := mustGit(t, dir, "status", "--porcelain"); got != "?? .codex/\n" {
		t.Errorf("git status = %q, want only .codex untracked", got)
	}
	code, stdout, _ = runOptInCode(t, e, "--agent", "codex")
	if want := ".codex/config.toml and .codex/hooks.json in " + dir + " already hold the current hooks; nothing changed\n"; code != 0 || stdout != want {
		t.Errorf("second run: exit code = %d, stdout = %q, want %q", code, stdout, want)
	}
}

func TestOptInCodexKeepsOtherSettings(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	for _, d := range []string{".codex", ".claude"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	config := "# The project's model.\nmodel = \"o3\"\n\n[mcp_servers.other]\ncommand = \"other\" # kept\n"
	hooks := `{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "lint-hook"}]}]}}`
	claudeSettings := `{"permissions": {"allow": ["Bash(go test *)"]}}`
	writeFile(t, filepath.Join(dir, ".codex", "config.toml"), config)
	writeFile(t, filepath.Join(dir, ".codex", "hooks.json"), hooks)
	writeFile(t, filepath.Join(dir, ".claude", "settings.json"), claudeSettings)
	if code, _, stderr := runOptInCode(t, e, "--agent", "codex"); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	want := config + "\n" + readFile(t, filepath.Join(testdataDir, "opt-in-codex-config.toml.golden"))
	if got := readFile(t, filepath.Join(dir, ".codex", "config.toml")); got != want {
		t.Errorf("config.toml =\n%s\nwant\n%s", got, want)
	}
	var got struct {
		Hooks map[string][]map[string]any
	}
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join(dir, ".codex", "hooks.json"))), &got); err != nil {
		t.Fatal(err)
	}
	if pre := got.Hooks["PreToolUse"]; len(pre) != 2 || pre[0]["matcher"] != "Bash" || len(got.Hooks["SessionStart"]) != 1 {
		t.Errorf("hooks = %v, want the repository's hook, then the approval hook", got.Hooks)
	}
	if got := readFile(t, filepath.Join(dir, ".claude", "settings.json")); got != claudeSettings {
		t.Errorf(".claude/settings.json = %s, want it left as it was", got)
	}
}

func TestOptInCodexReplacesOutdatedServer(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	if err := os.MkdirAll(filepath.Join(dir, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".codex", "config.toml")
	writeFile(t, path, "model = \"o3\"\n\n[mcp_servers.bot_sessions]\ncommand = \"old\"\n# The server's arguments.\nargs = [\"x\"]\n\n[mcp_servers.bot_sessions.env]\nKEY = \"value\"\n\n# Other server\n[mcp_servers.other]\ncommand = \"other\"\n")
	if code, _, stderr := runOptInCode(t, e, "--agent", "codex"); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	want := "model = \"o3\"\n\n" + readFile(t, filepath.Join(testdataDir, "opt-in-codex-config.toml.golden")) + "# The server's arguments.\n\n\n# Other server\n[mcp_servers.other]\ncommand = \"other\"\n"
	if got := readFile(t, path); got != want {
		t.Errorf("config.toml =\n%s\nwant\n%s", got, want)
	}
}

func TestOptInCodexRefusesBrokenFiles(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, config, hooks, want string }{
		{"broken config", "model = ", `{}`, "bot-sessions opt-in: .codex/config.toml: "},
		{"broken hooks", "", `{"hooks": [`, "bot-sessions opt-in: .codex/hooks.json: "},
		{"inline servers", "mcp_servers = { other = { command = \"x\" } }\n", `{}`, "bot-sessions opt-in: .codex/config.toml: couldn't add the [mcp_servers.bot_sessions] table; write each MCP server in the file as its own [mcp_servers.<name>] table and run opt-in again\n"},
		{"dotted server", "mcp_servers.bot_sessions.command = \"old\"\n", `{}`, "bot-sessions opt-in: .codex/config.toml defines mcp_servers.bot_sessions outside a [mcp_servers.bot_sessions] table; remove mcp_servers.bot_sessions from the file and run opt-in again\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newRepo(t)
			e := testEnv(t, dir)
			if err := os.MkdirAll(filepath.Join(dir, ".codex"), 0o755); err != nil {
				t.Fatal(err)
			}
			config, hooks := filepath.Join(dir, ".codex", "config.toml"), filepath.Join(dir, ".codex", "hooks.json")
			writeFile(t, config, tc.config)
			writeFile(t, hooks, tc.hooks)
			code, _, stderr := runOptInCode(t, e, "--agent", "codex")
			if code != 1 || !strings.HasPrefix(stderr, tc.want) {
				t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, tc.want)
			}
			if got := readFile(t, config); got != tc.config {
				t.Errorf("config.toml = %q, want it left as it was", got)
			}
			if got := readFile(t, hooks); got != tc.hooks {
				t.Errorf("hooks.json = %q, want it left as it was", got)
			}
		})
	}
}

func TestOptInCodexReplacesShellHooks(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	if err := os.MkdirAll(filepath.Join(dir, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := `{"hooks": {"PermissionRequest": [{"matcher": "\\ABash\\z", "hooks": [{"type": "mcp_tool", "server": "bot_sessions", "tool": "check", "input": {"event": "PermissionRequest"}}]}]}}`
	writeFile(t, filepath.Join(dir, ".codex", "hooks.json"), old)
	writeFile(t, filepath.Join(dir, ".codex", "config.toml"), "[mcp_servers.bot_sessions]\ncommand = \"bot-sessions\"\nargs = [\"approval\", \"serve\"]\nstartup_readiness = \"connection\"\nomit_tools_from = [\"direct\", \"deferred\", \"code_mode\"]\n")
	if code, _, stderr := runOptInCode(t, e, "--agent", "codex"); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	assertGolden(t, "opt-in-codex-hooks.json", readFile(t, filepath.Join(dir, ".codex", "hooks.json")))
	assertGolden(t, "opt-in-codex-config.toml", readFile(t, filepath.Join(dir, ".codex", "config.toml")))
}
