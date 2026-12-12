package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// fakeClaude stands in for Claude Code in a session's tab. It waits until
// the wrapper records it. claude-copy then writes the records to args[0];
// claude-closing marks the session as closing, as prune does.
func fakeClaude(mode string, args []string) int {
	wd, _ := os.Getwd()
	deadline := time.Now().Add(10 * time.Second)
	for {
		records, err := loadSessions()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		for _, r := range records {
			if samePath(r.Worktree, wd) && r.ClaudePID == os.Getpid() {
				if mode == "claude-closing" {
					// The test process stays alive, like a prune that is
					// still cleaning up.
					err := updateSessions(func(records []sessionRecord) ([]sessionRecord, error) {
						for i := range records {
							if samePath(records[i].Worktree, wd) {
								records[i].ClosingPID, records[i].ClosingStarted = os.Getppid(), time.Now()
							}
						}
						return records, nil
					})
					if err != nil {
						fmt.Fprintln(os.Stderr, err)
						return 1
					}
					return 0
				}
				data, _ := json.Marshal(records)
				// The wrapper puts --settings and its JSON first.
				if err := os.WriteFile(args[len(args)-1], data, 0o644); err != nil {
					fmt.Fprintln(os.Stderr, err)
					return 1
				}
				return 0
			}
		}
		if time.Now().After(deadline) {
			fmt.Fprintln(os.Stderr, "the wrapper never recorded this process")
			return 1
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// startedSession runs start for issue 14 and returns its worktree, the
// working directory that the tab would get.
func startedSession(t *testing.T) string {
	t.Helper()
	newStartRepo(t)
	fakeStart(t, "windows")
	if code, _, stderr := runStartCode("14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	return worktreeOf(t, 14)
}

func runSessionCode(t *testing.T, wt, mode string, args ...string) (int, string, string) {
	t.Helper()
	t.Chdir(wt)
	t.Setenv("BOT_SESSIONS_HELPER", mode)
	var stdout, stderr strings.Builder
	argv := append([]string{"session", "--issue", "14", "--mode", "plan", "--", os.Args[0]}, args...)
	code := run(argv, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestSessionRecordsAndCleansUp(t *testing.T) {
	wt := startedSession(t)
	copied := filepath.Join(t.TempDir(), "records.json")
	code, stdout, stderr := runSessionCode(t, wt, "claude-copy", copied)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	var during []sessionRecord
	if err := json.Unmarshal([]byte(readFile(t, copied)), &during); err != nil {
		t.Fatal(err)
	}
	if len(during) != 1 || during[0].Issue != 14 || during[0].Mode != "plan" || during[0].WrapperPID != os.Getpid() || during[0].ClaudePID == 0 || !samePath(during[0].Worktree, wt) {
		t.Errorf("records while Claude Code ran = %+v, want issue 14 with both PIDs", during)
	}
	if want := "removed " + wt + "\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("worktree still exists: %v", err)
	}
	if after, err := loadSessions(); err != nil || len(after) != 0 {
		t.Errorf("records after = %+v, %v, want none", after, err)
	}
}

func TestSessionSkipsCleanupWhenClosing(t *testing.T) {
	wt := startedSession(t)
	code, stdout, stderr := runSessionCode(t, wt, "claude-closing")
	if code != 0 || stdout != "left "+wt+" to the process that is closing it\n" || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("worktree removed while another process closes the session: %v", err)
	}
	if records, err := loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != os.Getpid() {
		t.Errorf("records = %+v, %v, want one closing record", records, err)
	}
}

// sessionArgv runs a session in mode and returns the arguments Claude Code
// received.
func sessionArgv(t *testing.T, mode string) []string {
	t.Helper()
	return sessionArgvWith(t, mode, func(string) {})
}

// sessionArgvWith runs setup on the session's worktree before the session
// starts.
func sessionArgvWith(t *testing.T, mode string, setup func(wt string)) []string {
	t.Helper()
	wt := startedSession(t)
	setup(wt)
	t.Chdir(wt)
	t.Setenv("BOT_SESSIONS_HELPER", "claude-args")
	file := filepath.Join(t.TempDir(), "args.json")
	t.Setenv("BOT_SESSIONS_ARGS", file)
	old := selfPath
	t.Cleanup(func() { selfPath = old })
	selfPath = func() (string, error) { return sessionSelf, nil }
	var stdout, stderr strings.Builder
	argv := []string{"session", "--issue", "14", "--mode", mode, "--", os.Args[0], "--name", "x", "execute 14"}
	if code := run(argv, &stdout, &stderr); code != 0 || stderr.String() != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr.String())
	}
	var got []string
	if err := json.Unmarshal([]byte(readFile(t, file)), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

type sessionHooks struct {
	Permissions struct{ Ask []string }
	Hooks       map[string][]struct {
		Matcher string
		Hooks   []struct{ Command, Shell string }
	}
}

// parseSessionArgv checks that got starts with --settings and ends with the
// arguments that start passed, and returns the settings.
func parseSessionArgv(t *testing.T, got []string) sessionHooks {
	t.Helper()
	if len(got) != 5 || got[0] != "--settings" || !slices.Equal(got[2:], []string{"--name", "x", "execute 14"}) {
		t.Fatalf("args = %q, want --settings JSON, then the start arguments", got)
	}
	var s sessionHooks
	if err := json.Unmarshal([]byte(got[1]), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// sessionSelf fakes the bot-sessions path in a form native to the running
// system, because filepath.ToSlash converts backslashes only on Windows.
var sessionSelf, sessionProgram = func() (string, string) {
	if runtime.GOOS == "windows" {
		return `C:\Program Files\bot-sessions\bot-sessions.exe`, `"C:/Program Files/bot-sessions/bot-sessions.exe"`
	}
	return "/opt/bot sessions/bot-sessions", `"/opt/bot sessions/bot-sessions"`
}()

func TestExecuteSessionRunsReviewGate(t *testing.T) {
	s := parseSessionArgv(t, sessionArgv(t, "execute"))
	if stop := s.Hooks["Stop"]; len(stop) != 1 || stop[0].Hooks[0].Command != sessionProgram+" review-gate" {
		t.Errorf("Stop hooks = %+v, want review-gate", stop)
	}
}

func TestSessionsRunGuard(t *testing.T) {
	for _, mode := range []string{"plan", "execute"} {
		t.Run(mode, func(t *testing.T) {
			s := parseSessionArgv(t, sessionArgvWith(t, mode, func(wt string) {
				if err := os.Remove(filepath.Join(wt, ".claude", "settings.json")); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
			}))
			for _, event := range []string{"PreToolUse", "PreSkillShellCommand"} {
				g := s.Hooks[event]
				if len(g) != 1 || g[0].Hooks[0].Command != sessionProgram+" guard" || g[0].Hooks[0].Shell != "bash" {
					t.Errorf("%s hooks = %+v, want guard by its absolute path", event, g)
				}
			}
			if s.Permissions.Ask != nil {
				t.Errorf("ask rules = %q, want none", s.Permissions.Ask)
			}
			if mode == "plan" && s.Hooks["Stop"] != nil {
				t.Errorf("plan session has a Stop hook: %+v", s.Hooks["Stop"])
			}
		})
	}
}

// sessionWithRepoCheck runs an execute session in a worktree that holds the
// current GitHub check, with lookPath finding bot-sessions at onPath.
func sessionWithRepoCheck(t *testing.T, onPath string) sessionHooks {
	t.Helper()
	return sessionWithRepoSettings(t, onPath, func(map[string]any) {})
}

// sessionWithRepoSettings is sessionWithRepoCheck with edit applied to the
// worktree's settings first.
func sessionWithRepoSettings(t *testing.T, onPath string, edit func(map[string]any)) sessionHooks {
	t.Helper()
	old := lookPath
	t.Cleanup(func() { lookPath = old })
	return parseSessionArgv(t, sessionArgvWith(t, "execute", func(wt string) {
		lookPath = func(file string) (string, error) {
			if file == "bot-sessions" && onPath != "" {
				return onPath, nil
			}
			return "", errors.New("not found")
		}
		settings := repoSettings()
		edit(settings)
		writeFile(t, settingsPath(t, wt), string(indentJSON(settings)))
	}))
}

func TestSessionKeepsGuardWhenRepositoryCheckIsPartial(t *testing.T) {
	s := sessionWithRepoSettings(t, sessionSelf, func(settings map[string]any) {
		delete(settings["hooks"].(map[string]any), "PreSkillShellCommand")
	})
	for _, event := range []string{"PreToolUse", "PreSkillShellCommand"} {
		if g := s.Hooks[event]; len(g) != 1 || g[0].Hooks[0].Command != sessionProgram+" guard" {
			t.Errorf("%s hooks = %+v, want the session's guard", event, g)
		}
	}
}

func TestSessionSkipsGuardWhenRepositoryRunsIt(t *testing.T) {
	s := sessionWithRepoCheck(t, sessionSelf)
	if s.Hooks["PreToolUse"] != nil || s.Hooks["PreSkillShellCommand"] != nil {
		t.Errorf("hooks = %+v, want the repository's guard hooks only", s.Hooks)
	}
	if len(s.Hooks["Stop"]) != 1 {
		t.Errorf("settings = %+v, want the Stop hook kept", s)
	}
}

func TestSessionKeepsGuardWhenRepositoryHookCantRunIt(t *testing.T) {
	for name, onPath := range map[string]string{"missing from the PATH": "", "another build": `C:\old\bot-sessions.exe`} {
		t.Run(name, func(t *testing.T) {
			s := sessionWithRepoCheck(t, onPath)
			if g := s.Hooks["PreToolUse"]; len(g) != 1 || g[0].Hooks[0].Command != sessionProgram+" guard" {
				t.Errorf("PreToolUse hooks = %+v, want the session's guard", g)
			}
		})
	}
}

func TestPlanSessionAddsNoSettingsWhenRepositoryRunsGuard(t *testing.T) {
	old := lookPath
	t.Cleanup(func() { lookPath = old })
	got := sessionArgvWith(t, "plan", func(wt string) {
		lookPath = func(string) (string, error) { return sessionSelf, nil }
		writeFile(t, settingsPath(t, wt), string(indentJSON(repoSettings())))
	})
	if want := []string{"--name", "x", "execute 14"}; !slices.Equal(got, want) {
		t.Errorf("args = %q, want %q", got, want)
	}
}

func TestSessionSettingsHoldOnlyHooks(t *testing.T) {
	var settings map[string]map[string]json.RawMessage
	if err := json.Unmarshal([]byte(sessionSettings("x guard", "x review-gate")), &settings); err != nil {
		t.Fatal(err)
	}
	if len(settings) != 1 || len(settings["hooks"]) != 3 {
		t.Errorf("settings = %s, want only three hook events", sessionSettings("x guard", "x review-gate"))
	}
	if _, ok := settings["hooks"]["SessionStart"]; ok {
		t.Errorf("settings = %s, want the rules hooks left to the repository", sessionSettings("x guard", "x review-gate"))
	}
}

// stopSettings holds one Stop hook that runs command.
func stopSettings(command string) string {
	data, _ := json.Marshal(map[string]any{
		"hooks": map[string]any{"Stop": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": command}},
		}}},
	})
	return string(data)
}

const (
	managedKey        = `HKCU\SOFTWARE\Policies\ClaudeCode`
	managedKeyMachine = `HKLM\SOFTWARE\Policies\ClaudeCode`
)

// TestGateKeepsClaudeSettings runs real Claude Code, a paid model call, so
// it runs only when BOT_SESSIONS_CLAUDE_TEST is 1.
func TestGateKeepsClaudeSettings(t *testing.T) {
	if os.Getenv("BOT_SESSIONS_CLAUDE_TEST") != "1" {
		t.Skip("set BOT_SESSIONS_CLAUDE_TEST=1 to run Claude Code")
	}
	managed := canSetManaged(t)
	t.Run("every level", func(t *testing.T) {
		got := runClaudeWithGate(t, managed, false)
		want := []string{"gate ", "local local-env", "project project-env", "user user-env"}
		if managed {
			want = append(want, "managed managed-env")
		}
		sort.Strings(want)
		if !slices.Equal(got, want) {
			t.Errorf("hooks that ran = %q, want %q", got, want)
		}
	})
	t.Run("managed hooks only", func(t *testing.T) {
		if !managed {
			t.Skip("needs managed settings, which this system can't set")
		}
		if got, want := runClaudeWithGate(t, true, true), []string{"managed managed-env"}; !slices.Equal(got, want) {
			t.Errorf("hooks that ran = %q, want %q", got, want)
		}
	})
}

// canSetManaged reports whether the test can write managed settings without
// replacing a real policy. Only Windows lets a user write them.
func canSetManaged(t *testing.T) bool {
	if runtime.GOOS != "windows" {
		t.Log("managed settings need root here; that level stays unchecked")
		return false
	}
	if out, err := exec.Command("reg", "query", managedKey, "/v", "Settings").Output(); err == nil {
		// A value holding the test's own env key is left over from an
		// interrupted run, which skipped t.Cleanup.
		if !strings.Contains(string(out), "BOT_SESSIONS_LEVEL_managed") {
			t.Logf("%s has a Settings value; the managed level stays unchecked", managedKey)
			return false
		}
		if out, err := exec.Command("reg", "delete", managedKey, "/v", "Settings", "/f").CombinedOutput(); err != nil {
			t.Fatalf("reg delete: %v: %s", err, out)
		}
	}
	if exec.Command("reg", "query", managedKeyMachine, "/v", "Settings").Run() == nil {
		t.Logf("%s has a Settings value; the managed level stays unchecked", managedKeyMachine)
		return false
	}
	if _, err := os.Stat(`C:\Program Files\ClaudeCode\managed-settings.json`); err == nil {
		t.Log("a managed-settings.json exists; the managed level stays unchecked")
		return false
	}
	return true
}

// runClaudeWithGate sets a Stop hook and an env value at each settings
// level, runs Claude Code with sessionSettings, and returns the sorted lines
// that the hooks wrote.
func runClaudeWithGate(t *testing.T, managed, managedOnly bool) []string {
	t.Helper()
	repo := gateRepo(t, "feat/x")
	configDir := t.TempDir()
	copyLogin(t, configDir)
	marker := filepath.Join(t.TempDir(), "marker")
	t.Setenv("BOT_SESSIONS_HELPER", "mark")
	t.Setenv("BOT_SESSIONS_MARKER", marker)
	t.Setenv("CLAUDE_CONFIG_DIR", configDir)
	levels := map[string]string{
		"user":    filepath.Join(configDir, "settings.json"),
		"project": filepath.Join(repo, ".claude", "settings.json"),
		"local":   filepath.Join(repo, ".claude", "settings.local.json"),
	}
	for level, path := range levels {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(levelSettings(level, false)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if managed {
		if out, err := exec.Command("reg", "add", managedKey, "/v", "Settings", "/t", "REG_SZ", "/d", levelSettings("managed", managedOnly), "/f").CombinedOutput(); err != nil {
			t.Fatalf("reg add: %v: %s", err, out)
		}
		t.Cleanup(func() {
			if out, err := exec.Command("reg", "delete", managedKey, "/v", "Settings", "/f").CombinedOutput(); err != nil {
				t.Errorf("reg delete: %v: %s", err, out)
			}
		})
	}
	// A deadline lets t.Cleanup delete the managed policy before go test's
	// own timeout panics past it.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "-p", "Reply with ok.", "--model", "haiku", "--settings", sessionSettings(markCommand("guard"), markCommand("gate")))
	cmd.Dir = repo
	// An npm shim's node child can outlive the kill and hold the pipes open.
	cmd.WaitDelay = 10 * time.Second
	// The run uses the maintainer's login and never bills an API key.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(strings.ToUpper(kv), "ANTHROPIC_API_KEY=")
	})
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("claude: %v: %s", err, out)
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("no hook ran: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\r\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], "\r")
	}
	sort.Strings(lines)
	return lines
}

// copyLogin copies the maintainer's login into configDir, since the run
// uses a temp CLAUDE_CONFIG_DIR to keep the real user settings untouched.
func copyLogin(t *testing.T, configDir string) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(home, ".claude", ".credentials.json")
	data, err := os.ReadFile(original)
	if err != nil {
		t.Skipf("needs a Claude Code login: %v", err)
	}
	copied := filepath.Join(configDir, ".credentials.json")
	if err := os.WriteFile(copied, data, 0o600); err != nil {
		t.Fatal(err)
	}
	// Claude Code may refresh the token in the copy and retire the old
	// one, which would sign the maintainer out.
	t.Cleanup(func() {
		refreshed, err := os.ReadFile(copied)
		if err != nil || string(refreshed) == string(data) || !json.Valid(refreshed) {
			return
		}
		// Another session may have refreshed the original during the run.
		if now, err := os.ReadFile(original); err != nil || string(now) != string(data) {
			t.Logf("%s changed during the run; the test's refreshed login is dropped", original)
			return
		}
		if err := os.WriteFile(original, refreshed, 0o600); err != nil {
			t.Errorf("restore refreshed login: %v", err)
		}
	})
}

func markCommand(level string) string {
	return fmt.Sprintf("%q %s", filepath.ToSlash(os.Args[0]), level)
}

func levelSettings(level string, managedOnly bool) string {
	var settings map[string]any
	if err := json.Unmarshal([]byte(stopSettings(markCommand(level))), &settings); err != nil {
		panic(err)
	}
	settings["env"] = map[string]string{"BOT_SESSIONS_LEVEL_" + level: level + "-env"}
	if managedOnly {
		settings["allowManagedHooksOnly"] = true
	}
	data, _ := json.Marshal(settings)
	return string(data)
}
