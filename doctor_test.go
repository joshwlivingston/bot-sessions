package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/codex"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	// main.go's version variable holds the build's own version.
	vers "github.com/joshwlivingston/bot-sessions/internal/version"
)

// versionOutputs holds each tool's real version output, at or above the
// version bot-sessions needs.
var versionOutputs = map[string]string{
	"git":     "git version 2.49.0.windows.1\n",
	"gh":      "gh version 2.86.0 (2026-01-21)\nhttps://github.com/cli/cli/releases/tag/v2.86.0\n",
	"roborev": "roborev v0.69.0\n",
	"claude":  "2.1.332 (Claude Code)\n",
	"codex":   "codex-cli 0.176.0\n",
	"tmux":    "tmux 3.4\n",
}

// fakeVersions makes each tool print its real version output.
func fakeVersions(_ *env, name string) (vers.Info, error) {
	return vers.Parse(versionOutputs[name]), nil
}

func ghSignedIn(*env) error { return nil }

func ghSignedOut(*env) error { return errors.New("exit status 1") }

func runDoctorCode(t *testing.T, e *env) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := e.run([]string{"doctor"}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// withoutRepo replaces the repository's folder in doctor's output with
// <repo>, so goldens match on every machine.
func withoutRepo(t *testing.T, e *env, out string) string {
	t.Helper()
	root, err := e.git.Root(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(out, filepath.FromSlash(root), "<repo>")
}

func TestDoctorOptIn(t *testing.T) {
	t.Parallel()
	outdated := `{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "bot-sessions guard"}]}]}}`
	tests := []struct{ name, settings, want string }{
		{"missing", "", "warn opt-in: bot-sessions hooks not found in .claude/settings.json\n     -> bot-sessions opt-in\n"},
		{"foreign hooks only", `{"hooks": {}}`, "warn opt-in: bot-sessions hooks not found in .claude/settings.json\n     -> bot-sessions opt-in\n"},
		{"outdated", outdated, "warn opt-in: .claude/settings.json is out of date\n     -> bot-sessions opt-in\n"},
		{"without added topics", oldRepoSettings(true, builtInRulesCalls()...), "warn opt-in: .claude/settings.json is out of date\n     -> bot-sessions opt-in\n"},
		{"broken", `{"hooks": [`, "warn opt-in: .claude/settings.json: unexpected EOF; fix the file\n"},
		{"retired guard", strings.ReplaceAll(string(claude.ProjectSettings(optInHooks())), "bot-sessions approval", "bot-sessions guard"), "warn opt-in: .claude/settings.json is out of date\n     -> bot-sessions opt-in\n"},
		{"old shell hook", oldRepoSettings(true, rulesCalls()...), "warn opt-in: .claude/settings.json is out of date\n     -> bot-sessions opt-in\n"},
		{"current", string(claude.ProjectSettings(optInHooks())), "ok   opt-in: .claude/settings.json is current\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := newRepo(t)
			e := testEnv(t, dir)
			if tt.settings != "" {
				_ = os.MkdirAll(filepath.Join(dir, ".claude"), 0o755)
				writeFile(t, filepath.Join(dir, ".claude", "settings.json"), tt.settings)
			}
			// A repository with bot-sessions hooks also holds the current server.
			if strings.Contains(tt.settings, "bot-sessions") {
				writeFile(t, filepath.Join(dir, ".mcp.json"), readFile(t, filepath.Join(testdataDir, "opt-in-mcp.json.golden")))
			}
			fakeStart(t, e, "linux")
			e.toolVersion = fakeVersions
			code, stdout, stderr := runDoctorCode(t, e)
			if code != 0 || stderr != "" {
				t.Fatalf("exit code = %d, stderr = %q, want 0 and empty", code, stderr)
			}
			if got := withoutRepo(t, e, stdout); !strings.Contains(got, "\n"+tt.want) {
				t.Errorf("stdout = %q, want it to contain %q", got, tt.want)
			}
		})
	}
}

func TestDoctorOptInMissingServer(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	_ = os.MkdirAll(filepath.Join(dir, ".claude"), 0o755)
	writeFile(t, filepath.Join(dir, ".claude", "settings.json"), string(claude.ProjectSettings(optInHooks())))
	fakeStart(t, e, "linux")
	e.toolVersion = fakeVersions
	code, stdout, stderr := runDoctorCode(t, e)
	got := withoutRepo(t, e, stdout)
	if want := "warn opt-in: .mcp.json is out of date\n     -> bot-sessions opt-in\n"; code != 0 || stderr != "" || !strings.Contains(got, "\n"+want) {
		t.Errorf("exit code = %d, stderr = %q, stdout = %q, want it to contain %q", code, stderr, got, want)
	}
}

func TestDoctorAllTools(t *testing.T) {
	t.Parallel()
	for _, system := range []string{"linux", "windows"} {
		t.Run(system, func(t *testing.T) {
			dir := newRepo(t)
			e := testEnv(t, dir)
			if _, err := writeOptIn(dir, claude.Claude{}); err != nil {
				t.Fatal(err)
			}
			fakeStart(t, e, system)
			e.toolVersion = fakeVersions
			code, stdout, stderr := runDoctorCode(t, e)
			if code != 0 || stderr != "" || strings.Contains(stdout, "->") {
				t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0, no fixes and empty stderr", code, stdout, stderr)
			}
			assertGolden(t, "doctor-ok-"+system, withoutRepo(t, e, stdout))
		})
	}
}

func TestDoctorCodexOnly(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	fakeStart(t, e, "linux")
	e.lookPath = missingTool("claude")
	code, out, stderr := runDoctorCode(t, e)
	if code != 0 || !strings.Contains(out, "ok   codex: codex-cli 0.176.0") || strings.Contains(out, "fail claude:") {
		t.Fatalf("doctor: %d %s %s", code, out, stderr)
	}
}

func TestDoctorAgent(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ agent, missing, want, unwanted string }{
		{"codex", "", "ok   codex: codex-cli 0.176.0\n", "claude:"},
		{"codex", "claude", "ok   codex: codex-cli 0.176.0\n", "claude:"},
		{"claude", "codex", "ok   claude: 2.1.332 (Claude Code)\n", "codex:"},
	} {
		t.Run(tt.agent+" without "+tt.missing, func(t *testing.T) {
			e := testEnv(t, newRepo(t))
			fakeStart(t, e, "linux")
			e.lookPath = missingTool(tt.missing)
			var stdout, stderr bytes.Buffer
			code := e.run([]string{"doctor", "--agent", tt.agent}, &stdout, &stderr)
			if out := stdout.String(); code != 0 || stderr.Len() != 0 || !strings.Contains(out, tt.want) || strings.Contains(out, tt.unwanted) {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0, %q and no %q line", code, out, stderr.String(), tt.want, tt.unwanted)
			}
		})
	}
	t.Run("unknown", func(t *testing.T) {
		e := testEnv(t, newRepo(t))
		var stdout, stderr bytes.Buffer
		code := e.run([]string{"doctor", "--agent", "gemini"}, &stdout, &stderr)
		if want := "bot-sessions doctor: unknown agent \"gemini\"; choose claude or codex\n"; code != 2 || stderr.String() != want || stdout.Len() != 0 {
			t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 2 and %q", code, stdout.String(), stderr.String(), want)
		}
	})
}

func TestDoctorCodexOptIn(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, want string }{
		{"missing", "warn opt-in: bot-sessions hooks not found in .codex/hooks.json\n     -> bot-sessions opt-in --agent codex\n"},
		{"current", "ok   opt-in: .codex/hooks.json is current\n"},
		{"without config", "warn opt-in: .codex/config.toml is out of date\n     -> bot-sessions opt-in --agent codex\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := newRepo(t)
			e := testEnv(t, dir)
			fakeStart(t, e, "linux")
			if tt.name != "missing" {
				if _, err := writeOptIn(dir, codex.Codex{}); err != nil {
					t.Fatal(err)
				}
			}
			if tt.name == "without config" {
				if err := os.Remove(filepath.Join(dir, ".codex", "config.toml")); err != nil {
					t.Fatal(err)
				}
			}
			var stdout, stderr bytes.Buffer
			e.run([]string{"doctor", "--agent", "codex"}, &stdout, &stderr)
			if got := withoutRepo(t, e, stdout.String()); !strings.Contains(got, "\n"+tt.want) {
				t.Errorf("stdout = %q, want it to contain %q", got, tt.want)
			}
		})
	}
}

func TestDoctorCodexHooks(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name                string
		problems, untrusted []string
		code                int
		want                string
	}{
		{"ok", nil, nil, 0, "ok   codex hooks: each session hook loads and has trust\n"},
		{"failing", []string{"couldn't load the worktree's Codex hooks, check /hooks"}, nil, 1, "fail codex hooks: Codex can't start a bot-sessions session with its hooks\n     -> couldn't load the worktree's Codex hooks, check /hooks\n"},
		{"untrusted", nil, []string{"Codex lacks trust for the bot-sessions hooks k", "Before:\n  1. Trust."}, 0, "warn codex hooks: Codex skips the repository's bot-sessions hooks\n     -> Codex lacks trust for the bot-sessions hooks k\n     -> Before:\n          1. Trust.\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := newRepo(t)
			e := testEnv(t, dir)
			fakeStart(t, e, "linux")
			if _, err := writeOptIn(dir, codex.Codex{}); err != nil {
				t.Fatal(err)
			}
			e.codexHooks = func(*env, string) ([]string, []string, error) { return tt.problems, tt.untrusted, nil }
			e.codexSandbox = func(*env, string) ([]string, error) { return []string{"temp"}, nil }
			var stdout, stderr bytes.Buffer
			code := e.run([]string{"doctor", "--agent", "codex"}, &stdout, &stderr)
			want := "ok   codex: codex-cli 0.176.0\n" + tt.want + "ok   codex sandbox: sessions can save their drafts in temp\n"
			if out := stdout.String(); code != tt.code || !strings.Contains(out, want) {
				t.Errorf("exit code = %d, stdout = %q, want %d and %q", code, out, tt.code, want)
			}
		})
	}
}

func TestDoctorCodexDaemon(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		check doctorCheck
		ok    bool
		want  string
	}{
		{"stale", doctorCheck{mark: markWarn, name: "codex daemon", text: "Codex's background server runs /old/bot-sessions, and PATH has /new/bot-sessions", fixes: []string{codex.RestartDaemon}}, true, "ok   codex sandbox: sessions can save their drafts in temp\nwarn codex daemon: Codex's background server runs /old/bot-sessions, and PATH has /new/bot-sessions\n     -> codex app-server daemon restart\n"},
		{"current", doctorCheck{}, false, "ok   codex sandbox: sessions can save their drafts in temp\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := newRepo(t)
			e := testEnv(t, dir)
			fakeStart(t, e, "linux")
			if _, err := writeOptIn(dir, codex.Codex{}); err != nil {
				t.Fatal(err)
			}
			e.codexSandbox = func(*env, string) ([]string, error) { return []string{"temp"}, nil }
			e.codexDaemon = func(*env) (doctorCheck, bool) { return tt.check, tt.ok }
			var stdout, stderr bytes.Buffer
			code := e.run([]string{"doctor", "--agent", "codex"}, &stdout, &stderr)
			out := stdout.String()
			if code != 0 || !strings.Contains(out, tt.want) {
				t.Errorf("exit code = %d, stdout = %q, want 0 and %q", code, out, tt.want)
			}
			if !tt.ok && strings.Contains(out, "codex daemon") {
				t.Errorf("stdout = %q, want no codex daemon line", out)
			}
		})
	}
}

func TestStaleDaemonPrograms(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := func(name string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, nil, 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	daemon, old, current := file("codex"), file("bot-sessions"), filepath.Join(t.TempDir(), "bot-sessions")
	if err := os.WriteFile(current, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(dir, "gone", "bot-sessions")
	server := runner.Process{PID: 10, Parent: 1, Start: 100, Name: daemon}
	node := runner.Process{PID: 11, Parent: 10, Start: 110, Name: file("node")}
	for _, tt := range []struct {
		name  string
		procs []runner.Process
		want  []string
	}{
		{"old program under the server", []runner.Process{server, node, {PID: 12, Parent: 11, Start: 120, Name: old}, {PID: 13, Parent: 10, Start: 130, Name: old}}, []string{old}},
		{"deleted program under the server", []runner.Process{server, {PID: 12, Parent: 10, Start: 120, Name: gone}}, []string{gone}},
		{"replaced program on Linux", []runner.Process{server, {PID: 12, Parent: 10, Start: 120, Name: current + " (deleted)"}}, []string{current + " (deleted)"}},
		{"program on PATH under the server", []runner.Process{server, {PID: 12, Parent: 10, Start: 120, Name: current}}, nil},
		{"old program outside the server", []runner.Process{server, {PID: 12, Parent: 1, Start: 120, Name: old}}, nil},
		{"parent started after its child", []runner.Process{server, {PID: 12, Parent: 10, Start: 90, Name: old}}, nil},
		{"no processes", nil, nil},
	} {
		if got := staleDaemonPrograms(tt.procs, daemon, current); !slices.Equal(got, tt.want) {
			t.Errorf("%s: staleDaemonPrograms = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestDoctorCodexSandbox(t *testing.T) {
	installCodexHelper(t)
	config := filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")
	fix := "Check the [permissions] tables in the file, then retry."
	if runtime.GOOS == "windows" {
		fix = "Check windows.sandbox and the [permissions] tables in the file, then retry."
	}
	for _, tt := range []struct {
		name, user, failure string
		code                int
		// prefix and suffix are the start and end of the codex sandbox
		// lines.
		prefix, suffix string
	}{
		{"trusted", "", "", 0, "ok   codex sandbox: sessions can save their drafts in ", "\n"},
		// Each session starts with --approve-for-me, whose sandbox_mode wins
		// over the project's trust_level.
		{"untrusted", `{"windows":{"sandbox":"elevated"}}`, "", 0, "ok   codex sandbox: sessions can save their drafts in ", "\n"},
		{"managed", "", "permissions", 1, "fail codex sandbox: A device policy replaces the session's permissions profile.\n     -> Fix:    Ask the administrator who manages it.\n", ""},
		{"denied", "", "denied", 1, "fail codex sandbox: Codex's sandbox refused a test file in ", ".\n     -> File:   " + config + "\n     -> Fix:    " + fix + "\n     -> Output: Access is denied.\n"},
		{"provisioning", "", "provisioning", 1, "fail codex sandbox: Codex's Windows sandbox runtime is unavailable.\n     -> Output: windows sandbox failed: app runtime provisioning service is unavailable; refusing helper fallback\n", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := newRepo(t)
			e := testEnv(t, dir)
			fakeStart(t, e, "linux")
			e.codexSandbox = defaultCodexSandbox
			temp := t.TempDir()
			for _, name := range []string{"TMP", "TEMP", "TMPDIR"} {
				t.Setenv(name, temp)
			}
			plans := filepath.Join(dir, "plans")
			if err := os.MkdirAll(plans, 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, config, "model = \"test\"\n")
			t.Setenv("BOT_SESSIONS_FAKE_CODEX_USER", tt.user)
			t.Setenv("BOT_SESSIONS_HOOK_FAILURE", tt.failure)
			var stdout, stderr bytes.Buffer
			code := e.run([]string{"doctor", "--agent", "codex"}, &stdout, &stderr)
			out := stdout.String()
			start := strings.Index(out, "codex sandbox:")
			if start < 0 {
				t.Fatalf("stdout = %q, want a codex sandbox line", out)
			}
			start = strings.LastIndex(out[:start], "\n") + 1
			lines := out[start:]
			end := strings.Index(lines, "\n") + 1
			for strings.HasPrefix(lines[end:], "     ") {
				end += strings.Index(lines[end:], "\n") + 1
			}
			lines = lines[:end]
			if !strings.HasPrefix(lines, tt.prefix) || !strings.HasSuffix(lines, tt.suffix) {
				t.Errorf("codex sandbox lines = %q, want %q and %q", lines, tt.prefix, tt.suffix)
			}
			if code != tt.code {
				t.Errorf("exit code = %d, want %d; stdout = %q", code, tt.code, out)
			}
			if want := filepath.Join("<repo>", "plans"); tt.name == "trusted" && !strings.Contains(withoutRepo(t, e, lines), want) {
				t.Errorf("codex sandbox line = %q, want the plan folder %s", lines, want)
			}
			if got := readFile(t, config); got != "model = \"test\"\n" {
				t.Errorf("config.toml changed: %q", got)
			}
			if left, err := os.ReadDir(plans); err != nil || len(left) != 0 {
				t.Errorf("plan folder holds %v, %v, want it empty", left, err)
			}
		})
	}
}

func TestDoctorCodexSandboxTemp(t *testing.T) {
	installCodexHelper(t)
	for _, refused := range []bool{false, true} {
		t.Run(fmt.Sprintf("refused=%t", refused), func(t *testing.T) {
			dir := newRepo(t)
			e := testEnv(t, dir)
			fakeStart(t, e, "linux")
			e.codexSandbox = defaultCodexSandbox
			temp := t.TempDir()
			for _, name := range []string{"TMP", "TEMP", "TMPDIR"} {
				t.Setenv(name, temp)
			}
			cache := t.TempDir()
			t.Setenv("LOCALAPPDATA", cache)
			t.Setenv("XDG_CACHE_HOME", cache)
			if runtime.GOOS == "darwin" {
				// macOS keeps the cache folder in HOME.
				t.Setenv("HOME", cache)
			}
			grant := codex.CanGrant
			t.Cleanup(func() { codex.CanGrant = grant })
			codex.CanGrant = func(folder string) bool { return !refused || !e.samePath(folder, temp) }
			want := temp
			if refused {
				cacheDir, err := os.UserCacheDir()
				if err != nil {
					t.Fatal(err)
				}
				want = filepath.Join(cacheDir, "Temp")
			}
			file := filepath.Join(t.TempDir(), "args")
			t.Setenv("BOT_SESSIONS_ARGS", file)
			var stdout, stderr bytes.Buffer
			e.run([]string{"doctor", "--agent", "codex"}, &stdout, &stderr)
			if line := "ok   codex sandbox: sessions can save their drafts in " + want + "\n"; !strings.Contains(stdout.String(), line) {
				t.Fatalf("stdout = %q, want %q", stdout.String(), line)
			}
			if got, vars := readFile(t, file+".probe-temp"), "TEMP="+want+" TMP="+want; got != vars {
				t.Errorf("test file's command got %q, want %q", got, vars)
			}
			if got := os.Getenv("TEMP"); got != temp {
				t.Errorf("doctor changed TEMP to %q, want %q", got, temp)
			}
		})
	}
}

func TestDoctorProblems(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	fakeStart(t, e, "darwin")
	e.lookPath = missingTool("claude", "codex", "git")
	e.ghAuth = ghSignedOut
	code, stdout, stderr := runDoctorCode(t, e)
	if code != 1 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q, want 1 and empty", code, stderr)
	}
	assertGolden(t, "doctor-problems", stdout)
}

func TestDoctorToken(t *testing.T) {
	clearTokens(t)
	for _, tc := range []struct {
		name    string
		remotes []string
	}{
		{"doctor-token-set", []string{"origin", "https://github.com/o/r.git"}},
		{"doctor-token-ssh", []string{"origin", "git@github.com:me/r.git", "upstream", "ssh://git@ghe.example.com/o/r.git", "fork", "git@github-work:me/r.git"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(gh.TokenEnv, "bot")
			dir := newRepo(t)
			for i := 0; i < len(tc.remotes); i += 2 {
				mustGit(t, dir, "remote", "add", tc.remotes[i], tc.remotes[i+1])
			}
			e := testEnv(t, dir)
			e.probe = answerProbes(readOnlySession)
			e.sshHostname = func(alias string) string {
				if alias == "github-work" {
					return "github.com"
				}
				return alias
			}
			if _, err := writeOptIn(dir, claude.Claude{}); err != nil {
				t.Fatal(err)
			}
			fakeStart(t, e, "linux")
			e.toolVersion = fakeVersions
			if _, stdout, stderr := runDoctorCode(t, e); stderr != "" {
				t.Fatalf("stderr = %q, want empty", stderr)
			} else {
				assertGolden(t, tc.name, withoutRepo(t, e, stdout))
			}
		})
	}
}

// fakeOutputs makes each tool print the given version output.
func fakeOutputs(outputs map[string]string) func(*env, string) (vers.Info, error) {
	return func(_ *env, name string) (vers.Info, error) {
		return vers.Parse(outputs[name]), nil
	}
}

func TestDoctorOldTools(t *testing.T) {
	t.Parallel()
	for _, system := range []string{"linux", "windows"} {
		t.Run(system, func(t *testing.T) {
			e := testEnv(t, newRepo(t))
			fakeStart(t, e, system)
			e.toolVersion = fakeOutputs(map[string]string{
				"git":     "git version 2.30.2\n",
				"gh":      "gh version 2.16.1 (2022-09-28)\n",
				"roborev": "roborev v0.43.0\n",
				"claude":  "2.1.331 (Claude Code)\n",
				"tmux":    "tmux 3.4\n",
			})
			code, stdout, stderr := runDoctorCode(t, e)
			if code != 1 || stderr != "" {
				t.Fatalf("exit code = %d, stderr = %q, want 1 and empty", code, stderr)
			}
			assertGolden(t, "doctor-too-old-"+system, withoutRepo(t, e, stdout))
		})
	}
}

func TestDoctorUnreadableVersion(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	fakeStart(t, e, "linux")
	e.toolVersion = fakeVersionOutput("roborev", "roborev dev\n")
	code, stdout, _ := runDoctorCode(t, e)
	want := "fail roborev: roborev version printed \"roborev dev\", which lacks a version number\n     -> roborev update\n"
	if code != 1 || !strings.Contains(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q; want 1 and a line %q", code, stdout, want)
	}
}

func TestDoctorFailedVersionCommand(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	fakeStart(t, e, "linux")
	e.toolVersion = func(e *env, name string) (vers.Info, error) {
		if name == "claude" {
			return vers.Info{}, errors.New("exit status 1")
		}
		return fakeVersions(e, name)
	}
	code, stdout, _ := runDoctorCode(t, e)
	want := "\nfail claude: claude --version failed: exit status 1\n     -> claude update\nok   tmux: tmux 3.4\n"
	if code != 1 || !strings.Contains(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q; want 1 and %q", code, stdout, want)
	}
}

func TestDoctorMinimumVersions(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	if _, err := writeOptIn(dir, claude.Claude{}); err != nil {
		t.Fatal(err)
	}
	fakeStart(t, e, "linux")
	outputs := map[string]string{"tmux": "tmux 3.4\n"}
	for _, tl := range tools {
		if tl.minVersion != "" {
			outputs[tl.name] = tl.name + " " + tl.minVersion + "\n"
		}
	}
	e.toolVersion = fakeOutputs(outputs)
	code, stdout, stderr := runDoctorCode(t, e)
	if code != 0 || stderr != "" || strings.Contains(stdout, "->") {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q; want 0, no fixes and empty stderr", code, stdout, stderr)
	}
}

func TestDoctorOutsideRepository(t *testing.T) {
	e := testEnv(t, t.TempDir())
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	e.moveTo(dir)
	fakeStart(t, e, "linux")
	// fakeStart writes a hook into .git/hooks, which must not exist here.
	if err := os.RemoveAll(filepath.Join(e.dir, ".git")); err != nil {
		t.Fatal(err)
	}
	e.toolVersion = fakeVersions
	code, stdout, stderr := runDoctorCode(t, e)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q, want 0 and empty", code, stderr)
	}
	if want := "\nok   roborev: roborev v0.69.0, outside a Git repository\n"; !strings.Contains(stdout, want) {
		t.Errorf("stdout = %q, want it to contain %q", stdout, want)
	}
	if strings.Contains(stdout, "repository:") {
		t.Errorf("stdout = %q, want it without a repository line", stdout)
	}
}

func TestDoctorRepository(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, sub, want string
		link            bool
	}{
		{"root", "", "repository: <repo>\nok   git:", false},
		{"subfolder", "sub", "repository: <repo>\nfolder: " + filepath.Join("<repo>", "sub") + "\nok   git:", false},
		{"root through a symlink", "", "repository: <repo>\nok   git:", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := newRepo(t)
			e := testEnv(t, dir)
			if _, err := writeOptIn(dir, claude.Claude{}); err != nil {
				t.Fatal(err)
			}
			fakeStart(t, e, "linux")
			e.toolVersion = fakeVersions
			if tt.sub != "" {
				sub := filepath.Join(dir, tt.sub)
				if err := os.Mkdir(sub, 0o755); err != nil {
					t.Fatal(err)
				}
				e.moveTo(sub)
			}
			if tt.link {
				link := filepath.Join(t.TempDir(), "link")
				if err := os.Symlink(dir, link); err != nil {
					t.Skipf("os.Symlink: %v", err)
				}
				e.moveTo(link)
			}
			code, stdout, stderr := runDoctorCode(t, e)
			got := withoutRepo(t, e, stdout)
			if code != 0 || stderr != "" || !strings.HasPrefix(got, tt.want) {
				t.Errorf("exit code = %d, stderr = %q, stdout = %q, want 0, empty stderr and a stdout that starts with %q", code, stderr, got, tt.want)
			}
			if want := "\nok   opt-in: .claude/settings.json is current\n"; !strings.Contains(got, want) {
				t.Errorf("stdout = %q, want it to contain %q", got, want)
			}
			if tt.sub == "" && strings.Contains(got, "folder:") {
				t.Errorf("stdout = %q, want it without a folder line", got)
			}
		})
	}
}

func TestBinariesOnPath(t *testing.T) {
	name := "bot-sessions"
	file := name
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	first, second, empty := t.TempDir(), t.TempDir(), t.TempDir()
	for _, dir := range []string{first, second} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("binary"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", strings.Join([]string{empty, second, "", first, second}, string(os.PathListSeparator)))
	got := binariesOnPath(name)
	want := []string{filepath.Join(second, file), filepath.Join(first, file)}
	if !slices.Equal(got, want) {
		t.Errorf("binariesOnPath = %q, want %q", got, want)
	}
}

func TestDoctorWarnsAboutSeveralBinaries(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	fakeStart(t, e, "linux")
	e.toolVersion = fakeVersions
	e.pathBinaries = func(string) []string {
		return []string{"/home/me/go/bin/bot-sessions", "/home/me/.local/bin/bot-sessions"}
	}
	code, stdout, stderr := runDoctorCode(t, e)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q, want 0 and empty", code, stderr)
	}
	assertGolden(t, "doctor-several-binaries", withoutRepo(t, e, stdout))
}

func TestDoctorOneBinary(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	fakeStart(t, e, "linux")
	e.toolVersion = fakeVersions
	code, stdout, _ := runDoctorCode(t, e)
	if code != 0 || strings.Contains(stdout, "binaries on PATH") {
		t.Errorf("exit code = %d, stdout = %q; want 0 and no warning about binaries", code, stdout)
	}
}

// clearTokens unsets each variable that holds a GitHub token, so that the
// developer's own tokens leave doctor's output as it is.
func clearTokens(t *testing.T) {
	t.Helper()
	for _, v := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", gh.TokenEnv} {
		t.Setenv(v, "")
	}
}

// answerProbes answers each probe with the status that status returns.
func answerProbes(status func(session bool, method, path string) int) func(*env, bool, string, string, string) (int, string, error) {
	return func(_ *env, session bool, _, method, path string) (int, string, error) {
		return status(session, method, path), "", nil
	}
}

// readOnlySession answers as GitHub does to a read-only session token and
// to a BOT_SESSIONS_GH_TOKEN with the recommended access.
func readOnlySession(session bool, method, _ string) int {
	switch {
	case method == "GET":
		return 200
	case session:
		return 403
	}
	return 422
}

// doctorWithRemotes runs doctor in a new repository whose origin and fork
// remotes name o/r and me/r on github.com.
func doctorWithRemotes(t *testing.T, probe func(session bool, method, path string) int) (int, string) {
	t.Helper()
	dir := newRepo(t)
	mustGit(t, dir, "remote", "add", "origin", "https://github.com/o/r.git")
	mustGit(t, dir, "remote", "add", "fork", "https://github.com/me/r.git")
	e := testEnv(t, dir)
	e.probe = answerProbes(probe)
	if _, err := writeOptIn(dir, claude.Claude{}); err != nil {
		t.Fatal(err)
	}
	fakeStart(t, e, "linux")
	e.toolVersion = fakeVersions
	code, stdout, stderr := runDoctorCode(t, e)
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
	return code, stdout
}

func TestDoctorSessionToken(t *testing.T) {
	for _, tc := range []struct {
		name, ghToken string
		probe         func(session bool, method, path string) int
		want          string
	}{
		{"read-only", "", readOnlySession, "\nok   session token: the gh login can't write to o/r or me/r\n"},
		{"can write", "session", func(session bool, method, path string) int {
			if session && method == "POST" && path == "repos/me/r/issues" {
				return 422
			}
			return readOnlySession(session, method, path)
		}, "\nwarn session token: GH_TOKEN has write access to issues on me/r\n     -> bot-sessions doctor -h\n"},
		{"writes to some areas", "session", func(session bool, method, path string) int {
			if session && (path == "repos/me/r/issues" || path == "repos/me/r/pulls" || path == "repos/o/r/contents/.bot-sessions-doctor") {
				return 422
			}
			return readOnlySession(session, method, path)
		}, "\nwarn session token: GH_TOKEN has write access to contents on o/r, and write access to issues and pull requests on me/r\n     -> bot-sessions doctor -h\n"},
		{"unreadable", "", func(session bool, method, path string) int {
			if session {
				return 401
			}
			return readOnlySession(session, method, path)
		}, "\nwarn session token: can't read the access of the gh login: PUT repos/o/r/contents/.bot-sessions-doctor answered 401\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearTokens(t)
			t.Setenv("GH_TOKEN", tc.ghToken)
			code, stdout := doctorWithRemotes(t, tc.probe)
			if code != 0 || !strings.Contains(stdout, tc.want) {
				t.Errorf("exit code = %d, stdout = %q; want 0 and %q", code, stdout, tc.want)
			}
		})
	}
}

func TestDoctorBotToken(t *testing.T) {
	for _, tc := range []struct {
		name  string
		probe func(session bool, method, path string) int
		code  int
		want  string
	}{
		{"full access", readOnlySession, 0, "\nok   bot token: BOT_SESSIONS_GH_TOKEN has read and write access to contents, issues and pull requests, and write access to workflows, on o/r and me/r\n"},
		{"lacks workflows", func(session bool, method, path string) int {
			if !session && path == "repos/o/r/contents/.github/workflows/bot-sessions-doctor.yml" {
				return 403
			}
			return readOnlySession(session, method, path)
		}, 1, "\nfail bot token: BOT_SESSIONS_GH_TOKEN lacks write access to workflows on o/r\n     -> bot-sessions doctor -h\n"},
		{"lacks read and write", func(session bool, method, path string) int {
			if !session && strings.HasPrefix(path, "repos/me/r/issues") {
				return 404
			}
			return readOnlySession(session, method, path)
		}, 1, "\nfail bot token: BOT_SESSIONS_GH_TOKEN lacks read and write access to issues on me/r\n"},
		{"lacks a repository", func(session bool, method, path string) int {
			if !session && strings.HasPrefix(path, "repos/me/r/") {
				return 404
			}
			return readOnlySession(session, method, path)
		}, 1, "\nfail bot token: BOT_SESSIONS_GH_TOKEN lacks read and write access to contents, issues and pull requests, and write access to workflows, on me/r\n"},
		{"unreadable", func(session bool, method, path string) int {
			if !session && method == "GET" {
				return 500
			}
			return readOnlySession(session, method, path)
		}, 0, "\nwarn bot token: can't read the access of BOT_SESSIONS_GH_TOKEN: GET repos/o/r/commits?per_page=1 answered 500\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearTokens(t)
			t.Setenv(gh.TokenEnv, "bot")
			code, stdout := doctorWithRemotes(t, tc.probe)
			if code != tc.code || !strings.Contains(stdout, tc.want) {
				t.Errorf("exit code = %d, stdout = %q; want %d and %q", code, stdout, tc.code, tc.want)
			}
		})
	}
}

func TestSessionTokenSource(t *testing.T) {
	clearTokens(t)
	t.Setenv("GH_TOKEN", "session")
	for host, want := range map[string]string{
		"github.com":      "GH_TOKEN",
		"acme.ghe.com":    "GH_TOKEN",
		"ghe.example.com": "the gh login",
	} {
		if got := sessionTokenSource(host); got != want {
			t.Errorf("sessionTokenSource(%q) = %q, want %q", host, got, want)
		}
	}
	t.Setenv("GH_ENTERPRISE_TOKEN", "enterprise")
	if got := sessionTokenSource("ghe.example.com"); got != "GH_ENTERPRISE_TOKEN" {
		t.Errorf("sessionTokenSource(ghe.example.com) = %q, want GH_ENTERPRISE_TOKEN", got)
	}
}

func TestDoctorAutoFiles(t *testing.T) {
	t.Parallel()
	doctor := func(t *testing.T, files map[string]string) (int, string, string, string) {
		t.Helper()
		dir := newRepo(t)
		e := testEnv(t, dir)
		if _, err := writeOptIn(dir, claude.Claude{}); err != nil {
			t.Fatal(err)
		}
		user := filepath.Join(t.TempDir(), "auto")
		e.userAutoFile = func() (string, error) { return user, nil }
		root, err := e.startRoot()
		if err != nil {
			t.Fatal(err)
		}
		repo := filepath.Join(root, ".bot-sessions", "auto")
		issue := filepath.Join(root, "plans", "7.auto")
		for path, text := range map[string]string{user: files["user"], repo: files["repo"], issue: files["issue"]} {
			if text == "" {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, path, text)
		}
		fakeStart(t, e, "linux")
		e.toolVersion = fakeVersions
		code, stdout, stderr := runDoctorCode(t, e)
		if stderr != "" {
			t.Fatalf("stderr = %q, want empty", stderr)
		}
		return code, stdout, repo, user
	}
	t.Run("errors", func(t *testing.T) {
		code, stdout, repo, user := doctor(t, map[string]string{"repo": "merge\nmerg\n", "issue": "plan\n", "user": "nope\n"})
		for _, want := range []string{
			"\nfail auto: " + repo + ` line 2: "merg" isn't a command that approval asks about`,
			"\nfail auto: " + user + ` line 1: "nope" isn't a command that approval asks about`,
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("stdout = %q, want it to contain %q", stdout, want)
			}
		}
		if code != 1 || strings.Count(stdout, "fail auto:") != 2 || strings.Contains(stdout, "ok   auto:") {
			t.Errorf("exit code = %d, stdout = %q, want 1 and two failed auto checks", code, stdout)
		}
	})
	t.Run("valid", func(t *testing.T) {
		code, stdout, repo, _ := doctor(t, map[string]string{"repo": "merge\n", "issue": "plan\n"})
		issue := filepath.Join(filepath.Dir(filepath.Dir(repo)), "plans", "7.auto")
		want := "\nok   auto: " + repo + " and " + issue + " list only commands that approval asks about\n"
		if code != 0 || !strings.Contains(stdout, want) || strings.Count(stdout, "auto:") != 1 {
			t.Errorf("exit code = %d, stdout = %q, want 0 and %q", code, stdout, want)
		}
	})
	t.Run("missing", func(t *testing.T) {
		code, stdout, _, _ := doctor(t, nil)
		if want := "\nok   auto: no auto file exists\n"; code != 0 || !strings.Contains(stdout, want) {
			t.Errorf("exit code = %d, stdout = %q, want 0 and %q", code, stdout, want)
		}
	})
}

func TestDoctorDefaultsFiles(t *testing.T) {
	t.Parallel()
	doctor := func(t *testing.T, repoText, accountText string) (int, string, string, string) {
		t.Helper()
		dir := newRepo(t)
		e := testEnv(t, dir)
		if _, err := writeOptIn(dir, claude.Claude{}); err != nil {
			t.Fatal(err)
		}
		account := filepath.Join(t.TempDir(), "defaults.json")
		e.userDefaultsFile = func() (string, error) { return account, nil }
		root, err := e.startRoot()
		if err != nil {
			t.Fatal(err)
		}
		repo := repoDefaultsFile(root)
		for path, text := range map[string]string{repo: repoText, account: accountText} {
			if text != "" {
				writeDefaultsFile(t, path, text)
			}
		}
		fakeStart(t, e, "linux")
		e.toolVersion = fakeVersions
		code, stdout, stderr := runDoctorCode(t, e)
		if stderr != "" {
			t.Fatalf("stderr = %q, want empty", stderr)
		}
		return code, stdout, repo, account
	}
	t.Run("errors", func(t *testing.T) {
		code, stdout, repo, account := doctor(t, `{"deploy": {"agent": "aider"}}`, `{"build": {"agent": "codex", "effort": "turbo"}}`)
		for _, want := range []string{
			"\nfail defaults: " + repo + ":\n  unknown step or reviewer \"deploy\"",
			"\nfail defaults: " + account + ":\n  build: unknown effort \"turbo\" for codex",
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("stdout = %q, want it to contain %q", stdout, want)
			}
		}
		if code != 1 || strings.Count(stdout, "fail defaults:") != 2 {
			t.Errorf("exit code = %d, stdout = %q, want 1 and two failed defaults checks", code, stdout)
		}
	})
	t.Run("valid", func(t *testing.T) {
		code, stdout, repo, account := doctor(t, `{"build": {"agent": "codex"}}`, `{"plan": {"model": "opus"}}`)
		want := "\nok   defaults: " + repo + " and " + account + " name only known steps, reviewers, agents and efforts\n"
		if code != 0 || !strings.Contains(stdout, want) {
			t.Errorf("exit code = %d, stdout = %q, want 0 and %q", code, stdout, want)
		}
	})
}

func TestDoctorMissingMultiplexer(t *testing.T) {
	t.Parallel()
	for system, fix := range map[string]string{
		"windows": "winget install psmux",
		"linux":   "https://github.com/tmux/tmux/wiki/Installing",
		"darwin":  "brew install tmux",
	} {
		t.Run(system, func(t *testing.T) {
			e := testEnv(t, newRepo(t))
			fakeStart(t, e, system)
			e.lookPath = missingTool("tmux")
			code, out, stderr := runDoctorCode(t, e)
			if want := "fail tmux: tmux is not installed\n     -> " + fix + "\n"; code != 1 || !strings.Contains(out, want) {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 1 and %q", code, out, stderr, want)
			}
		})
	}
}
