package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/codex"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/roborev"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// fakeClaude stands in for Claude Code in a session's tab. It waits until
// the wrapper records it. claude-copy then writes the records to args[0];
// claude-closing marks the session as closing, as prune does; claude-dirty
// leaves an uncommitted file in the worktree.
func fakeClaude(mode string, args []string) int {
	e, err := newEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	wd := e.dir
	records, err := waitRecorded(e, wd)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if mode == "claude-dirty" {
		if err := os.WriteFile(filepath.Join(wd, "notes.txt"), []byte("draft\n"), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	if mode == "claude-closing" {
		// The test process stays alive, like a prune that is
		// still cleaning up.
		err := e.updateSessions(func(records []session.Session) ([]session.Session, error) {
			for i := range records {
				if e.samePath(records[i].Worktree, wd) {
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
	// The wrapper puts --settings and its JSON first. A session whose last
	// argument is its prompt, such as setup, names the file in
	// BOT_SESSIONS_RECORDS.
	path := os.Getenv("BOT_SESSIONS_RECORDS")
	if path == "" {
		path = args[len(args)-1]
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// waitRecorded waits until the wrapper records this process as Claude Code
// in wd, and returns the records.
func waitRecorded(e *env, wd string) ([]session.Session, error) {
	deadline := time.Now().Add(10 * time.Second)
	for {
		records, err := e.loadSessions()
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, wd) && r.AgentPID == os.Getpid() }) {
			return records, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("the wrapper never recorded this process")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// startedSession runs start for issue 14 and returns its worktree, the
// working directory that the tab would get.
func startedSession(t *testing.T) (*env, string) {
	t.Helper()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	if code, _, stderr := runPlanCode(e, "14"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	return e, worktreeOf(t, e, 14)
}

func runSessionCode(t *testing.T, e *env, wt, mode string, args ...string) (int, string, string) {
	t.Helper()
	return runAgentSession(t, e, wt, mode, os.Args[0], args...)
}

// runAgentSession runs a session whose agent is program, with the helper
// mode, from wt.
func runAgentSession(t *testing.T, e *env, wt, mode, program string, args ...string) (int, string, string) {
	t.Helper()
	// The session removes wt, and e stays in the main worktree for the
	// test's later commands.
	inside := *e
	inside.moveTo(wt)
	t.Setenv("BOT_SESSIONS_HELPER", mode)
	var stdout, stderr strings.Builder
	argv := append([]string{"session", "--issue", "14", "--mode", "plan", "--", program}, args...)
	code := inside.run(argv, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func installCodexHelper(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	program := filepath.Join(dir, "codex")
	if runtime.GOOS == "windows" {
		program += ".exe"
	}
	data, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, data, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CODEX_HOME", t.TempDir())
	if path, err := exec.LookPath("codex"); err != nil || path != program {
		t.Fatalf("stand-in path %q, %v", path, err)
	}
}

// rpcCall is a call that a session sent through codex app-server proxy.
type rpcCall struct {
	Method string
	Params json.RawMessage
}

// codexCalls returns the calls that the session whose stand-in writes to
// file sent through codex app-server proxy, in order.
func codexCalls(t *testing.T, file string) []rpcCall {
	t.Helper()
	var calls []rpcCall
	for _, line := range strings.Split(strings.TrimSpace(readFile(t, file+".rpc")), "\n") {
		var c rpcCall
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatalf("call %s: %v", line, err)
		}
		calls = append(calls, c)
	}
	return calls
}

// codexThread returns the cwd and the config of the thread that the session
// whose stand-in writes to file started.
func codexThread(t *testing.T, file string) (cwd string, config map[string]any) {
	t.Helper()
	for _, c := range codexCalls(t, file) {
		if c.Method != "thread/start" {
			continue
		}
		var params struct {
			Cwd    string
			Config map[string]any
		}
		if err := json.Unmarshal(c.Params, &params); err != nil {
			t.Fatal(err)
		}
		return params.Cwd, params.Config
	}
	t.Fatal("the session sent no thread/start")
	return "", nil
}

func codexPermissions(t *testing.T, file string) (argv, folders []string) {
	t.Helper()
	if err := json.Unmarshal([]byte(readFile(t, file)), &argv); err != nil {
		t.Fatal(err)
	}
	_, config := codexThread(t, file)
	if config["default_permissions"] != nil || config["permissions"] != nil || config["sandbox_mode"] != "workspace-write" {
		t.Fatalf("thread mode %v, profile %v, permissions %v", config["sandbox_mode"], config["default_permissions"], config["permissions"])
	}
	write, _ := config["sandbox_workspace_write"].(map[string]any)
	roots, _ := write["writable_roots"].([]any)
	for _, root := range roots {
		folders = append(folders, root.(string))
	}
	return argv, folders
}

func TestCodexSessionDraftPermissions(t *testing.T) {
	installCodexHelper(t)
	for _, own := range [][]string{nil, {"--model", "test"}} {
		e, wt := startedSession(t)
		root := e.dir
		file := filepath.Join(t.TempDir(), "args")
		t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
		t.Setenv("BOT_SESSIONS_ARGS", file)
		e.moveTo(wt)
		var stderr strings.Builder
		args := append(append([]string{"session", "--issue", "14", "--mode", "plan", "--", "codex"}, own...), "plan 14")
		if code := e.run(args, io.Discard, &stderr); code != 0 || stderr.Len() != 0 {
			t.Fatalf("%q: exit %d, stderr %q", own, code, stderr.String())
		}
		argv, folders := codexPermissions(t, file)
		plans, _ := filepath.EvalSymlinks(filepath.Join(root, "plans"))
		if len(folders) != 1 {
			t.Fatalf("%q: folders %q", own, folders)
		}
		if folder, err := filepath.EvalSymlinks(folders[0]); err != nil || !e.samePath(folder, plans) {
			t.Errorf("%q: folder %q, %v, want the plan folder in %s", own, folders[0], err, root)
		}
		if _, config := codexThread(t, file); own != nil && (config["model"] != "test" || slices.Contains(argv, "--model")) {
			t.Errorf("args %q and model %v, want the maintainer's model in the thread", argv, config["model"])
		}
	}
}

func TestCodexSessionWithoutDraftAccess(t *testing.T) {
	installCodexHelper(t)
	for _, tc := range []struct{ mode, draft, failure string }{
		{"plan", "14.draft.md", "denied"}, {"build", "14.pr.md", "denied"}, {"review", "14.pr.md", "denied"}, {"draft", "", "denied"}, {"draft", "", "provisioning"},
	} {
		t.Run(tc.mode+"/"+tc.failure, func(t *testing.T) {
			e, wt := startedSession(t)
			root := e.dir
			s := opening{Session: &session.Session{Agent: "codex", Mode: tc.mode, Issue: 14, Worktree: wt}}
			retry := "bot-sessions -C " + quoteWords([]string{root}) + " restart 14"
			// A failed draft moves its message to a new file in the
			// temporary folder.
			temp := t.TempDir()
			for _, name := range []string{"TMP", "TEMP", "TMPDIR"} {
				t.Setenv(name, temp)
			}
			if tc.mode == "draft" {
				s.Issue = 0
				s.promptFile = filepath.Join(t.TempDir(), "prompt")
				writeFile(t, s.promptFile, "a finding")
			}
			draft := filepath.Join(root, "plans", tc.draft)
			if tc.draft != "" {
				writeFile(t, draft, "kept")
			}
			file := filepath.Join(t.TempDir(), "args")
			t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
			t.Setenv("BOT_SESSIONS_HOOK_FAILURE", tc.failure)
			t.Setenv("BOT_SESSIONS_ARGS", file)
			args := sessionArgs(root, sessionSelf, s)
			e.moveTo(wt)
			var stderr strings.Builder
			e.run(args[1:], io.Discard, &stderr)
			got := stderr.String()
			if tc.mode == "draft" {
				kept, err := filepath.Glob(filepath.Join(temp, "bot-sessions-draft-*.md"))
				if err != nil || len(kept) != 1 {
					t.Fatalf("kept messages %q, %v, want one", kept, err)
				}
				if got := readFile(t, kept[0]); got != "a finding" {
					t.Errorf("kept message = %q, want %q", got, "a finding")
				}
				if _, err := os.Stat(s.promptFile); !os.IsNotExist(err) {
					t.Errorf("prompt file stays: %v", err)
				}
				retry = "bot-sessions -C " + quoteWords([]string{root}) + " draft --file " + quoteWords(kept)
			}
			want := "bot-sessions session: the session can't save its drafts\n  Cause:  Codex's sandbox refused a test file in "
			fix := "Check the [permissions] tables in the file, then retry."
			if runtime.GOOS == "windows" {
				fix = "Check windows.sandbox and the [permissions] tables in the file, then retry."
			}
			end := ".\n  File:   " + filepath.Join(os.Getenv("CODEX_HOME"), "config.toml") + "\n  Fix:    " + fix + "\n  Output: Access is denied.\n  Retry:  " + retry + "\n"
			if tc.failure == "provisioning" {
				want = "bot-sessions session: the session can't save its drafts\n  Cause:  Codex's Windows sandbox runtime is unavailable.\n  Output: windows sandbox failed: app runtime provisioning service is unavailable; refusing helper fallback\n  Retry:  " + retry + "\n"
				end = want
			}
			if !strings.HasPrefix(got, want) || !strings.HasSuffix(got, end) {
				t.Fatalf("stderr %q, want %q and %q", got, want, end)
			}
			if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Fatalf("agent started: %v", err)
			}
			if tc.draft != "" && readFile(t, draft) != "kept" {
				t.Errorf("%s changed", tc.draft)
			}
			records, err := e.loadSessions()
			if err != nil || len(records) != 1 || records[0].AgentPID != 0 || !strings.HasSuffix(records[0].Error, retry) {
				t.Fatalf("records %+v, error %v", records, err)
			}
		})
	}
}

func TestCodexSessionTemp(t *testing.T) {
	installCodexHelper(t)
	for _, tc := range []struct {
		mode    string
		refused bool
	}{
		{"draft", true}, {"plan", true}, {"draft", false}, {"plan", false},
	} {
		t.Run(fmt.Sprintf("%s refused=%t", tc.mode, tc.refused), func(t *testing.T) {
			e, wt := startedSession(t)
			s := opening{Session: &session.Session{Agent: "codex", Mode: tc.mode, Issue: 14, Worktree: wt}}
			if tc.mode == "draft" {
				s.Issue = 0
				s.promptFile = filepath.Join(t.TempDir(), "prompt")
				writeFile(t, s.promptFile, "a finding")
			}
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
			codex.CanGrant = func(folder string) bool { return !tc.refused || !e.samePath(folder, temp) }
			want := temp
			if tc.refused {
				dir, err := os.UserCacheDir()
				if err != nil {
					t.Fatal(err)
				}
				want = filepath.Join(dir, "Temp")
			}
			file := filepath.Join(t.TempDir(), "args")
			t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
			t.Setenv("BOT_SESSIONS_ARGS", file)
			args := sessionArgs(e.dir, sessionSelf, s)
			config := filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")
			before, beforeErr := os.ReadFile(config)
			e.moveTo(wt)
			var stderr strings.Builder
			if code := e.run(args[1:], io.Discard, &stderr); code != 0 || stderr.Len() != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			if after, err := os.ReadFile(config); !bytes.Equal(after, before) || (err == nil) != (beforeErr == nil) {
				t.Errorf("config.toml = %q, %v, want %q, %v", after, err, before, beforeErr)
			}
			_, thread := codexThread(t, file)
			policy, _ := thread["shell_environment_policy"].(map[string]any)
			shell, _ := policy["set"].(map[string]any)
			if !e.samePath(fmt.Sprint(shell["TEMP"]), want) || !e.samePath(fmt.Sprint(shell["TMP"]), want) {
				t.Errorf("thread TEMP %v and TMP %v, want %q", shell["TEMP"], shell["TMP"], want)
			}
			vars := "TEMP=" + want + " TMP=" + want
			for _, suffix := range []string{".probe-temp", ".temp"} {
				if got := readFile(t, file+suffix); got != vars {
					t.Errorf("%s = %q, want %q", suffix, got, vars)
				}
			}
			if tc.mode == "draft" {
				if _, folders := codexPermissions(t, file); len(folders) != 1 || !slices.ContainsFunc(folders, func(f string) bool { return e.samePath(f, want) }) || tc.refused && slices.ContainsFunc(folders, func(f string) bool { return e.samePath(f, temp) }) {
					t.Errorf("writable folders %q, want %q without %q", folders, want, temp)
				}
			}
		})
	}
}

func TestCodexDraftStartEndsProbeLeftovers(t *testing.T) {
	installCodexHelper(t)
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	root := e.dir
	if code, _, stderr := runDraftCode(e, "a finding"); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	s := opening{Session: session.New(root, 1, "draft"), promptFile: draftPromptFile(root, 1)}
	s.Agent = "codex"
	wt := s.Worktree
	if _, err := os.Stat(wt); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(name, t.TempDir())
	}
	orphan := filepath.Join(t.TempDir(), "orphan")
	t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
	t.Setenv("BOT_SESSIONS_HOOK_FAILURE", "orphan")
	t.Setenv("BOT_SESSIONS_ORPHAN", orphan)
	t.Setenv("BOT_SESSIONS_ARGS", filepath.Join(t.TempDir(), "args"))
	inside := *e
	inside.moveTo(wt)
	var stderr strings.Builder
	inside.run(sessionArgs(root, sessionSelf, s)[1:], io.Discard, &stderr)
	if got, want := stderr.String(), "the session can't save its drafts"; !strings.Contains(got, want) {
		t.Fatalf("stderr %q, want %q", got, want)
	}
	pid, err := strconv.Atoi(readFile(t, orphan))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Kill()
		}
	})
	if runner.Alive(pid, time.Time{}) {
		t.Errorf("the probe's child %d still runs", pid)
	}
	var stdout strings.Builder
	if _, err := e.closeSession(root, session.Session{Worktree: wt}, false, false, func(string) bool { return false }, &stdout); err != nil {
		t.Fatalf("closeSession: %v, stdout %q", err, stdout.String())
	}
	for _, path := range []string{wt, draftPromptFile(root, 1)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s stays: %v, stdout %q", path, err, stdout.String())
		}
	}
}

func TestCodexSessionApproveForMeSandbox(t *testing.T) {
	installCodexHelper(t)
	e, wt := startedSession(t)
	// The user layer trusts only the main worktree.
	user, _ := json.Marshal(map[string]any{"windows": map[string]string{"sandbox": "elevated"}, "projects": map[string]any{e.dir: map[string]string{"trust_level": "trusted"}}})
	t.Setenv("BOT_SESSIONS_FAKE_CODEX_USER", string(user))
	file := filepath.Join(t.TempDir(), "args")
	t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
	t.Setenv("BOT_SESSIONS_ARGS", file)
	e.moveTo(wt)
	var stderr strings.Builder
	if code := e.run([]string{"session", "--issue", "14", "--mode", "plan", "--", "codex", "--approve-for-me", "plan 14"}, io.Discard, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	argv, folders := codexPermissions(t, file)
	if len(folders) != 1 {
		t.Fatalf("folders %q", folders)
	}
	if slices.Contains(argv, "--approve-for-me") || slices.Contains(argv, "plan 14") {
		t.Errorf("args %q, want neither --approve-for-me nor the prompt", argv)
	}
	_, config := codexThread(t, file)
	for key, want := range map[string]string{"approvals_reviewer": "auto_review", "approval_policy": "on-request", "sandbox_mode": "workspace-write"} {
		if config[key] != want {
			t.Errorf("thread setting %s = %v, want %s", key, config[key], want)
		}
	}
	projects, _ := config["projects"].(map[string]any)
	trusted := false
	for folder, p := range projects {
		trust, _ := p.(map[string]any)
		trusted = trusted || e.samePath(folder, wt) && trust["trust_level"] == "trusted"
	}
	if !trusted {
		t.Errorf("projects %v, want %s trusted", projects, wt)
	}
}

func TestCodexSessionNeedsTrust(t *testing.T) {
	installCodexHelper(t)
	t.Setenv("BOT_SESSIONS_FAKE_CODEX_USER", `{"windows":{"sandbox":"elevated"}}`)
	e, wt := startedSession(t)
	root := e.dir
	file := filepath.Join(t.TempDir(), "args")
	t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
	t.Setenv("BOT_SESSIONS_ARGS", file)
	e.moveTo(wt)
	var stderr strings.Builder
	e.run([]string{"session", "--issue", "14", "--mode", "build", "--", "codex", "build 14"}, io.Discard, &stderr)
	if got := stderr.String(); !strings.HasPrefix(got, "bot-sessions session: Codex trusts neither ") || !strings.HasSuffix(got, " in Codex first\n") || !strings.Contains(got, filepath.Base(root)) {
		t.Errorf("stderr %q, want the main worktree %s to trust", got, root)
	}
	for _, f := range []string{file, file + ".rpc"} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Errorf("%s written: %v", f, err)
		}
	}
}

func TestCodexSessionRefusesProfile(t *testing.T) {
	installCodexHelper(t)
	for _, profile := range [][]string{{"-p", "mine"}, {"--profile=mine"}} {
		e, wt := startedSession(t)
		file := filepath.Join(t.TempDir(), "args")
		t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
		t.Setenv("BOT_SESSIONS_ARGS", file)
		e.moveTo(wt)
		var stderr strings.Builder
		e.run(slices.Concat([]string{"session", "--issue", "14", "--mode", "plan", "--", "codex"}, profile, []string{"plan 14"}), io.Discard, &stderr)
		option, _, _ := strings.Cut(profile[0], "=")
		if want := "bot-sessions session: the Codex option " + option + " conflicts with remote control, which every bot-sessions Codex session with a step runs, because Codex's app server refuses a profile\n"; stderr.String() != want {
			t.Errorf("%q: stderr %q, want %q", profile, stderr.String(), want)
		}
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Errorf("%q: Codex started: %v", profile, err)
		}
	}
}

func TestCodexSessionReadOnly(t *testing.T) {
	installCodexHelper(t)
	for _, tc := range []struct {
		name, user, failure string
		args                []string
		cause, golden       string
	}{
		{"untrusted", `{"windows":{"sandbox":"elevated"}}`, "", nil, "", "codex-access-untrusted"},
		{"managed", "", "permissions", nil, "A device policy replaces the session's permissions profile.", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, wt := startedSession(t)
			root := e.dir
			draft := filepath.Join(root, "plans", "14.draft.md")
			writeFile(t, draft, "kept")
			config := filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")
			writeFile(t, config, "model = \"test\"\n")
			file := filepath.Join(t.TempDir(), "args")
			t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
			t.Setenv("BOT_SESSIONS_ARGS", file)
			t.Setenv("BOT_SESSIONS_FAKE_CODEX_USER", tc.user)
			t.Setenv("BOT_SESSIONS_HOOK_FAILURE", tc.failure)
			e.moveTo(wt)
			var stderr strings.Builder
			args := append(append([]string{"session", "--issue", "14", "--mode", "plan", "--", "codex"}, tc.args...), "plan 14")
			e.run(args, io.Discard, &stderr)
			got := stderr.String()
			if tc.golden != "" {
				got = strings.ReplaceAll(got, config, "<codex-home>/config.toml")
				got = strings.ReplaceAll(got, quoteWords([]string{root}), "<root>")
				assertGolden(t, tc.golden, strings.ReplaceAll(got, root, "<root>"))
			} else if retry := "\n  Retry:  bot-sessions -C " + quoteWords([]string{root}) + " restart 14\n"; !strings.HasPrefix(got, "bot-sessions session: the session can't save its drafts\n  Cause:  "+tc.cause+"\n") || !strings.HasSuffix(got, retry) {
				t.Fatalf("stderr %q, want %q and %q", got, tc.cause, retry)
			}
			if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Fatalf("agent started: %v", err)
			}
			if readFile(t, draft) != "kept" {
				t.Errorf("14.draft.md changed")
			}
			if got := readFile(t, config); got != "model = \"test\"\n" {
				t.Errorf("config.toml changed: %q", got)
			}
		})
	}
}

func TestCodexReadOnlyPlanSessionNamesThePromptFile(t *testing.T) {
	installCodexHelper(t)
	e, wt := startedSession(t)
	prompt := filepath.Join(t.TempDir(), "restart-14.md")
	writeFile(t, prompt, "plan 14")
	t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
	t.Setenv("BOT_SESSIONS_ARGS", filepath.Join(t.TempDir(), "args"))
	t.Setenv("BOT_SESSIONS_FAKE_CODEX_USER", `{"windows":{"sandbox":"elevated"}}`)
	e.moveTo(wt)
	var stderr strings.Builder
	e.run([]string{"session", "--issue", "14", "--mode", "plan", "--prompt-file", prompt, "--", "codex"}, io.Discard, &stderr)
	if want := " restart 14; the first prompt stays in " + prompt + "\n"; !strings.HasSuffix(stderr.String(), want) {
		t.Errorf("stderr %q, want it to end with %q", stderr.String(), want)
	}
	if got := readFile(t, prompt); got != "plan 14" {
		t.Errorf("prompt file = %q, want it kept", got)
	}
}

func TestCodexSession(t *testing.T) {
	installCodexHelper(t)
	for _, tc := range []struct {
		mode, prompt string
		file, daemon bool
	}{
		{"plan", "plan 14", false, false},
		{"plan", "plan 14", false, true},
		{"build", "build 14", false, false},
		{"review", "review 14", false, false},
		{"draft", "\"one\"\ntwo", true, false},
		{"build", "build 14\nReason: \"one\"\ntwo", true, false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			e, wt := startedSession(t)
			s := opening{Session: &session.Session{Agent: "codex", Mode: tc.mode, Issue: 14, Worktree: wt}}
			if tc.mode == "draft" {
				s.Issue = 0
			}
			if tc.file {
				s.promptFile = filepath.Join(t.TempDir(), "prompt")
				writeFile(t, s.promptFile, tc.prompt)
			}
			file := filepath.Join(t.TempDir(), "args")
			t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
			t.Setenv("BOT_SESSIONS_ARGS", file)
			extra := []string{"--model", "test"}
			if tc.daemon {
				extra = append([]string{"--no-daemon"}, extra...)
			}
			args := sessionArgs(e.dir, sessionSelf, s, extra...)
			head := strings.TrimSpace(mustGit(t, wt, "rev-parse", "HEAD"))
			outer := *e
			e.moveTo(wt)
			var stderr strings.Builder
			if code := e.run(args[1:], io.Discard, &stderr); code != 0 || stderr.Len() != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			prompt := tc.prompt
			if tc.mode == "draft" {
				prompt = session.Draft{}.MessagePrompt(prompt)
			}
			var got []string
			if err := json.Unmarshal([]byte(readFile(t, file)), &got); err != nil || len(got) < 4 || !slices.Equal(got[:4], []string{"resume", "thread-1", "--remote", "unix://"}) {
				t.Fatalf("args %q, %v, want resume thread-1 --remote unix:// first", got, err)
			}
			for _, left := range []string{prompt, "--no-daemon", "--approve-for-me", "--model"} {
				if slices.Contains(got, left) {
					t.Errorf("args %q, want them without %q", got, left)
				}
			}
			cwd, config := codexThread(t, file)
			if config["model"] != "test" {
				t.Errorf("thread model %v, want test", config["model"])
			}
			if !e.samePath(cwd, wt) {
				t.Errorf("thread cwd %q, want %q", cwd, wt)
			}
			data, _ := json.Marshal(config)
			settings := string(data)
			for _, required := range []string{`"SessionStart"`, `"PreToolUse"`, `"tool":"rules"`, `"onFailure":"block"`, `"trusted_hash"`, `"tool":"check"`, "session-hook --codex --worktree"} {
				if !strings.Contains(settings, required) {
					t.Errorf("missing %q in %s", required, settings)
				}
			}
			var env map[string]any
			servers, _ := config["mcp_servers"].(map[string]any)
			for name, server := range servers {
				if strings.HasPrefix(name, "bot_sessions_") {
					table := server.(map[string]any)
					env, _ = table["env"].(map[string]any)
					want := []any{"GH_TOKEN", "GH_ENTERPRISE_TOKEN", "GH_CONFIG_DIR", "BOT_SESSIONS_GH_TOKEN"}
					if got := table["env_vars"]; !reflect.DeepEqual(got, want) {
						t.Errorf("%s.env_vars = %v, want %v", name, got, want)
					}
				}
			}
			policy, _ := config["shell_environment_policy"].(map[string]any)
			shell, _ := policy["set"].(map[string]any)
			if env[runner.AgentEnv] == "" || env[runner.SessionTokenEnv] == "" || env[modeEnv] != tc.mode || !e.samePath(fmt.Sprint(env[worktreeEnv]), wt) || !reflect.DeepEqual(env, shell) {
				t.Errorf("server variables %v and shell variables %v, want the same endpoint, token, mode and worktree", env, shell)
			}
			var methods []string
			for _, c := range codexCalls(t, file) {
				methods = append(methods, c.Method)
				if c.Method == "turn/start" && !strings.Contains(string(c.Params), mustJSON(t, prompt)) {
					t.Errorf("turn/start %s, want the prompt %q", c.Params, prompt)
				}
			}
			if want := []string{"initialize", "initialized", "thread/start", "turn/start", "turn/interrupt", "thread/unsubscribe"}; !slices.Equal(methods, want) {
				t.Errorf("calls %q, want %q", methods, want)
			}
			want := map[int]conversation{14: {Agent: "codex", Mode: tc.mode, Worktree: wt, ID: "thread-1", Commit: head}}
			if tc.mode == "draft" {
				want = map[int]conversation{}
			}
			if got, err := outer.loadConversations(); err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("conversations = %+v, %v, want %+v", got, err, want)
			}
			if wd := readFile(t, file+".cwd"); !e.samePath(wd, wt) {
				t.Fatalf("working directory %q, want %q", wd, wt)
			}
		})
	}
}

func TestCodexSessionPutsGhShimFirstInThread(t *testing.T) {
	installCodexHelper(t)
	t.Setenv(gh.GHPathEnv, "")
	e, wt := startedSession(t)
	bin := filepath.Join(t.TempDir(), "bin")
	real := filepath.Join(t.TempDir(), "gh")
	e.lookPath = func(name string) (string, error) {
		if name == "gh" {
			return real, nil
		}
		return exec.LookPath(name)
	}
	e.ghShim = func(*env, string) (string, error) { return ensureGhShim(bin, os.Args[0]) }
	file := filepath.Join(t.TempDir(), "args")
	t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
	t.Setenv("BOT_SESSIONS_ARGS", file)
	s := opening{Session: &session.Session{Agent: "codex", Mode: "build", Issue: 14, Worktree: wt}}
	args := sessionArgs(e.dir, sessionSelf, s)
	e.moveTo(wt)
	var stderr strings.Builder
	if code := e.run(args[1:], io.Discard, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	_, config := codexThread(t, file)
	policy, _ := config["shell_environment_policy"].(map[string]any)
	shell, _ := policy["set"].(map[string]any)
	if path := fmt.Sprint(shell[pathName(os.Environ(), runtime.GOOS)]); shell[gh.GHPathEnv] != real || !strings.HasPrefix(path, bin+string(os.PathListSeparator)) {
		t.Errorf("thread %s = %v and PATH = %q, want %q and PATH that starts with %q", gh.GHPathEnv, shell[gh.GHPathEnv], path, real, bin)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCodexSessionThreadFails(t *testing.T) {
	installCodexHelper(t)
	e, wt := startedSession(t)
	file := filepath.Join(t.TempDir(), "args")
	t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
	t.Setenv("BOT_SESSIONS_HOOK_FAILURE", "thread")
	t.Setenv("BOT_SESSIONS_ARGS", file)
	e.moveTo(wt)
	var stderr strings.Builder
	e.run([]string{"session", "--issue", "14", "--mode", "plan", "--", "codex", "plan 14"}, io.Discard, &stderr)
	if want := "bot-sessions session: starting the codex thread: codex thread/start: the thread can't start\n"; stderr.String() != want {
		t.Fatalf("stderr %q, want %q", stderr.String(), want)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("the TUI started: %v", err)
	}
}

func TestCodexSessionEndsOnBrokenBroker(t *testing.T) {
	installCodexHelper(t)
	e, wt := startedSession(t)
	file := filepath.Join(t.TempDir(), "args")
	t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
	t.Setenv("BOT_SESSIONS_ARGS", file)
	t.Setenv("BOT_SESSIONS_SECOND_HELPER", "1")
	t.Setenv("BOT_SESSIONS_TEST_BINARY", os.Args[0])
	e.moveTo(wt)
	var stderr strings.Builder
	begun := time.Now()
	e.run([]string{"session", "--issue", "14", "--mode", "build", "--", "codex", "build 14"}, io.Discard, &stderr)
	if want := "bot-sessions session: " + broker.ErrBroken.Error() + "\n"; stderr.String() != want {
		helper, _ := os.ReadFile(file + ".helper")
		t.Fatalf("stderr %q, want %q; the helper reported %q", stderr.String(), want, helper)
	}
	if took := time.Since(begun); took > 50*time.Second {
		t.Errorf("the session took %s, want the TUI ended before its minute", took)
	}
	var methods []string
	for _, c := range codexCalls(t, file) {
		methods = append(methods, c.Method)
	}
	if want := []string{"initialize", "initialized", "thread/start", "turn/start", "turn/interrupt", "thread/unsubscribe"}; !slices.Equal(methods, want) {
		t.Errorf("calls %q, want %q", methods, want)
	}
}

func TestCodexSessionRejectsUnsafeSettings(t *testing.T) {
	installCodexHelper(t)
	for _, tt := range []struct{ problem, want string }{
		{"trust", "trust"}, {"optional", "private approval server"}, {"prompting", "private approval server"},
	} {
		t.Run(tt.problem, func(t *testing.T) {
			e, wt := startedSession(t)
			e.moveTo(wt)
			t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
			t.Setenv("BOT_SESSIONS_HOOK_FAILURE", tt.problem)
			file := filepath.Join(t.TempDir(), "args")
			t.Setenv("BOT_SESSIONS_ARGS", file)
			var stderr strings.Builder
			e.run([]string{"session", "--issue", "14", "--mode", "plan", "--", "codex", "plan 14"}, io.Discard, &stderr)
			if !strings.Contains(stderr.String(), tt.want) {
				t.Fatalf("stderr %q", stderr.String())
			}
			if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Fatalf("agent started: %v", err)
			}
			records, err := e.loadSessions()
			if err != nil || len(records) != 1 || records[0].WrapperPID != 0 || records[0].AgentPID != 0 {
				t.Fatalf("records %v, error %v", records, err)
			}
		})
	}
}

func TestCodexDraftFailureNamesTheKeptMessage(t *testing.T) {
	installCodexHelper(t)
	e, wt := startedSession(t)
	temp := t.TempDir()
	for _, name := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(name, temp)
	}
	prompt := filepath.Join(t.TempDir(), "prompt")
	writeFile(t, prompt, "a finding")
	t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
	t.Setenv("BOT_SESSIONS_HOOK_FAILURE", "trust")
	t.Setenv("BOT_SESSIONS_ARGS", filepath.Join(t.TempDir(), "args"))
	e.moveTo(wt)
	var stderr strings.Builder
	e.run([]string{"session", "--mode", "draft", "--prompt-file", prompt, "--", "codex"}, io.Discard, &stderr)
	kept, err := filepath.Glob(filepath.Join(temp, "bot-sessions-draft-*.md"))
	if err != nil || len(kept) != 1 || readFile(t, kept[0]) != "a finding" {
		t.Fatalf("kept messages %q, %v, want one that holds the finding", kept, err)
	}
	if _, err := os.Stat(prompt); !os.IsNotExist(err) {
		t.Errorf("prompt file stays: %v", err)
	}
	suffix := "; the first prompt stays in " + kept[0]
	if got := stderr.String(); !strings.Contains(got, "trust") || !strings.HasSuffix(got, suffix+"\n") {
		t.Errorf("stderr %q, want the trust error and %q", got, suffix)
	}
	records, err := e.loadSessions()
	if err != nil || len(records) != 1 || !strings.Contains(records[0].Error, "trust") || !strings.HasSuffix(records[0].Error, suffix) {
		t.Fatalf("records %+v, error %v, want the trust error and %q", records, err, suffix)
	}
}

func TestSessionRecordsAndCleansUp(t *testing.T) {
	e, wt := startedSession(t)
	copied := filepath.Join(t.TempDir(), "records.json")
	code, stdout, stderr := runSessionCode(t, e, wt, "claude-copy", copied)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	var during []session.Session
	if err := json.Unmarshal([]byte(readFile(t, copied)), &during); err != nil {
		t.Fatal(err)
	}
	if len(during) != 1 || during[0].Issue != 14 || during[0].Mode != "plan" || during[0].WrapperPID != os.Getpid() || during[0].AgentPID == 0 || !e.samePath(during[0].Worktree, wt) {
		t.Errorf("records while Claude Code ran = %+v, want issue 14 with both PIDs", during)
	}
	if want := "removed " + wt + "\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("worktree still exists: %v", err)
	}
	if after, err := e.loadSessions(); err != nil || len(after) != 0 {
		t.Errorf("records after = %+v, %v, want none", after, err)
	}
}

// markedSession starts a session for issue 14 and returns its env, its
// worktree and the repository's root. With marked, the root holds the
// ephemeral marker.
func markedSession(t *testing.T, marked bool) (e *env, wt, root string) {
	t.Helper()
	e, wt = startedSession(t)
	root, err := e.git.Root(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	if marked {
		dir, err := e.sessionsDir(e)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, ephemeralMarker), "")
	}
	return e, wt, filepath.FromSlash(root)
}

func TestSessionRemovesMarkedCloneAfterLastSession(t *testing.T) {
	e, wt, root := markedSession(t, true)
	code, stdout, stderr := runSessionCode(t, e, wt, "claude-copy", filepath.Join(t.TempDir(), "records.json"))
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "removed " + wt + "\nremoved " + root + "\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("the marked clone %s is still there: %v", root, err)
	}
}

func TestSessionKeepsUnmarkedRepository(t *testing.T) {
	e, wt, root := markedSession(t, false)
	code, stdout, stderr := runSessionCode(t, e, wt, "claude-copy", filepath.Join(t.TempDir(), "records.json"))
	if code != 0 || stderr != "" || stdout != "removed "+wt+"\n" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if _, err := os.Stat(root); err != nil {
		t.Errorf("the unmarked repository was removed: %v", err)
	}
}

func TestSessionKeepsMarkedCloneWithAnotherSession(t *testing.T) {
	e, wt, root := markedSession(t, true)
	addRecord(t, e, session.Session{Issue: 15, Mode: "plan", Worktree: filepath.Join(root, ".bot-sessions", "worktrees", "issue-15"), Started: time.Now()})
	code, stdout, stderr := runSessionCode(t, e, wt, "claude-copy", filepath.Join(t.TempDir(), "records.json"))
	if code != 0 || stderr != "" || stdout != "removed "+wt+"\n" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if _, err := os.Stat(root); err != nil {
		t.Errorf("the marked clone was removed while another session is recorded: %v", err)
	}
}

func TestSessionRemovesMarkedCloneWithEndedSession(t *testing.T) {
	e, wt, root := markedSession(t, true)
	addRecord(t, e, withState(session.Session{Mode: "draft", Worktree: filepath.Join(root, ".bot-sessions", "worktrees", "draft-1"), Started: time.Now()}, recordState{handOff: true}))
	code, _, stderr := runSessionCode(t, e, wt, "claude-copy", filepath.Join(t.TempDir(), "records.json"))
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("the marked clone %s is still there after its last running session: %v", root, err)
	}
}

func TestSessionKeepsMarkedCloneWithStoppedSession(t *testing.T) {
	e, wt, root := markedSession(t, true)
	// closeSession keeps the record of a worktree with unsaved work, and
	// its wrapper has exited.
	addRecord(t, e, session.Session{Issue: 15, Mode: "build", Worktree: filepath.Join(root, ".bot-sessions", "worktrees", "issue-15"), WrapperPID: 1 << 30, Started: time.Now().Add(-time.Hour)})
	code, _, stderr := runSessionCode(t, e, wt, "claude-copy", filepath.Join(t.TempDir(), "records.json"))
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if _, err := os.Stat(root); err != nil {
		t.Errorf("the marked clone was removed while a stopped session's record remains: %v", err)
	}
}

func TestSessionRemovesMarkedCloneAfterHandOff(t *testing.T) {
	e, wt, root := markedSession(t, true)
	e.selfPath = func() (string, error) { return os.Args[0], nil }
	code, _, stderr := runSessionCode(t, e, wt, "claude-handoff")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("the marked clone %s is still there after the hand-off: %v", root, err)
	}
}

func TestSessionKeepsUnsavedWorkWithoutAsking(t *testing.T) {
	e, wt := startedSession(t)
	setStdin(e, "y\n")
	code, stdout, stderr := runSessionCode(t, e, wt, "claude-dirty")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := "kept " + wt + ", which has uncommitted changes\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if _, err := os.Stat(filepath.Join(wt, "notes.txt")); err != nil {
		t.Errorf("the work is gone: %v", err)
	}
	if after, err := e.loadSessions(); err != nil || len(after) != 1 || !e.samePath(after[0].Worktree, wt) || after[0].ClosingPID != 0 {
		t.Errorf("records after = %+v, %v, want the session's record without a claim", after, err)
	}
	if rest, _ := io.ReadAll(e.stdin); string(rest) != "y\n" {
		t.Errorf("unread input = %q, want %q", rest, "y\n")
	}

	setWrapper(t, e, wt, 999999, time.Now().Add(-time.Hour))
	setStdin(e, "y\n")
	if code, stdout, stderr := runEndCode(t, e, "14"); code != 0 {
		t.Fatalf("end: exit code = %d, stdout = %q, stderr:\n%s", code, stdout, stderr)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("end: worktree still exists: %v", err)
	}
	if after, err := e.loadSessions(); err != nil || len(after) != 0 {
		t.Errorf("end: records after = %+v, %v, want none", after, err)
	}
}

// fakeHandOff stands in for a Claude Code that ran bot-sessions end 14 in
// its session, and whose turn then ended. It waits to be ended. With
// BOT_SESSIONS_UNREADY set, no turn ends ready, and it exits at once.
func fakeHandOff() int {
	e, err := newEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	wd := e.dir
	if _, err := waitRecorded(e, wd); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	next := []string{"end", "14"}
	if n := os.Getenv("BOT_SESSIONS_NEXT"); n != "" {
		next = strings.Fields(n)
	}
	unready := os.Getenv("BOT_SESSIONS_UNREADY") != ""
	if _, err := e.updateRecord(wd, func(r *session.Session) {
		r.RecordNext(next)
		if !unready {
			handOffTurn(r)
		}
	}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if unready {
		return 0
	}
	time.Sleep(time.Minute)
	return 0
}

func TestSessionNamesWhyHandOffDidNotRun(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(t.TempDir(), "gone", "bot-sessions")
	for _, tc := range []struct {
		name, self, reason string
	}{
		{"program gone", gone, "the session's hooks found neither " + gone + " nor bot-sessions on PATH"},
		{"turn unready", os.Args[0], "no turn ended ready after it was recorded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, wt := startedSession(t)
			root, err := e.git.Root(e.dir)
			if err != nil {
				t.Fatal(err)
			}
			e.selfPath = func() (string, error) { return tc.self, nil }
			setStdin(e, "\n")
			// Only git stays on PATH, so bot-sessions is missing from it.
			t.Setenv("PATH", filepath.Dir(git))
			t.Setenv("BOT_SESSIONS_UNREADY", "1")
			t.Setenv("BOT_SESSIONS_NEXT", "plan 536")
			code, _, stderr := runSessionCode(t, e, wt, "claude-handoff")
			want := "bot-sessions session: bot-sessions plan 536 did not run, because " + tc.reason + "; run bot-sessions -C " + shellQuote(filepath.FromSlash(root)) + " plan 536\n"
			if code != 0 || stderr != want {
				t.Errorf("exit code = %d, stderr:\n%s\nwant:\n%s", code, stderr, want)
			}
		})
	}
}

// fakeDraftHandOff stands in for a Claude Code in a draft session that
// files issue 15, runs bot-sessions plan 15 and ends its turn, with settings
// as its --settings value. It runs the Stop hooks with the bash that
// BOT_SESSIONS_BASH names, as Claude Code does, and waits to be ended.
func fakeDraftHandOff(settings string) int {
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	e, err := newEnv()
	if err != nil {
		return fail(err)
	}
	wd := e.dir
	if _, err := waitRecorded(e, wd); err != nil {
		return fail(err)
	}
	if _, err := e.updateRecord(wd, func(r *session.Session) { session.Draft{Session: r}.MarkFiled(15, true) }); err != nil {
		return fail(err)
	}
	// plan 15 hands off the same way after it checks the issue on GitHub,
	// which the test lacks.
	e.runArgs = []string{"plan", "15"}
	if ok, err := e.handOff(io.Discard); err != nil || !ok {
		return fail(fmt.Errorf("plan 15 recorded no hand-off: %v", err))
	}
	var s struct {
		Hooks map[string][]struct{ Hooks []struct{ Command string } }
	}
	if err := json.Unmarshal([]byte(settings), &s); err != nil {
		return fail(err)
	}
	event, err := json.Marshal(map[string]string{"hook_event_name": "Stop", "cwd": wd, "last_assistant_message": "Filed #15."})
	if err != nil {
		return fail(err)
	}
	for _, g := range s.Hooks["Stop"] {
		for _, h := range g.Hooks {
			cmd := exec.Command(os.Getenv("BOT_SESSIONS_BASH"), "-c", h.Command)
			cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = wd, strings.NewReader(string(event)), os.Stderr, os.Stderr
			if err := cmd.Run(); err != nil {
				return fail(fmt.Errorf("Stop hook %q: %v", h.Command, err))
			}
		}
	}
	time.Sleep(time.Minute)
	return 0
}

func TestDraftSessionHandsOffToPlanAfterItsProgramMoves(t *testing.T) {
	t.Setenv("BOT_SESSIONS_BASH", hookBash(t))
	e, wt := startedSession(t)
	root, err := e.git.Root(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	name := "bot-sessions"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, name), binary, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	calls := filepath.Join(dir, "calls.json")
	t.Setenv("BOT_SESSIONS_CALLS", calls)
	e.selfPath = func() (string, error) { return filepath.Join(dir, "moved", name), nil }
	prompt := filepath.Join(dir, "draft-1.md")
	writeFile(t, prompt, "draft an issue")
	inside := *e
	inside.moveTo(wt)
	t.Setenv("BOT_SESSIONS_HELPER", "claude-draft-handoff")
	began := time.Now()
	var stdout, stderr strings.Builder
	if code := inside.run([]string{"session", "--mode", "draft", "--prompt-file", prompt, "--", os.Args[0]}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr.String())
	}
	if took := time.Since(began); took > 30*time.Second {
		t.Errorf("the session took %s, so the wrapper waited for Claude Code instead of ending it", took)
	}
	var got []string
	if err := json.Unmarshal([]byte(readFile(t, calls)), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || got[0] != "-C" || !e.samePath(got[1], filepath.FromSlash(root)) || !slices.Equal(got[2:], []string{"plan", "15"}) {
		t.Errorf("bot-sessions on PATH got %q, want -C %s plan 15", got, root)
	}
}

func TestSessionRunsNextCommandAfterHandOff(t *testing.T) {
	for _, tc := range []struct {
		helper, program string
		args            []string
	}{
		{"claude-handoff", os.Args[0], nil},
		{"codex-handoff", "codex", []string{"plan 14"}},
	} {
		t.Run(tc.helper, func(t *testing.T) {
			if tc.program == "codex" {
				installCodexHelper(t)
			}
			e, wt := startedSession(t)
			e.selfPath = func() (string, error) { return os.Args[0], nil }
			began := time.Now()
			code, _, stderr := runAgentSession(t, e, wt, tc.helper, tc.program, tc.args...)
			if code != 0 || stderr != "" {
				t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
			}
			if took := time.Since(began); took > 30*time.Second {
				t.Errorf("the session took %s, so the wrapper waited for the agent instead of ending it", took)
			}
			if _, err := os.Stat(wt); !os.IsNotExist(err) {
				t.Errorf("worktree still exists after end 14: %v", err)
			}
			if after, err := e.loadSessions(); err != nil || len(after) != 0 {
				t.Errorf("records after = %+v, %v, want none", after, err)
			}
		})
	}
}

func TestSessionRecordsTheErrorOfAFailedNextCommand(t *testing.T) {
	const refused = "bot-sessions review: the terminal refused the tab"
	for _, tc := range []struct{ next, want string }{
		{"fail-next", refused},
		// end opens no session.
		{"end fail-next", ""},
	} {
		t.Run(tc.next, func(t *testing.T) {
			e, wt := startedSession(t)
			e.selfPath = func() (string, error) { return os.Args[0], nil }
			setStdin(e, "\n")
			t.Setenv("BOT_SESSIONS_NEXT", tc.next)
			code, _, stderr := runSessionCode(t, e, wt, "claude-handoff")
			retry := "retry with " + quoteWords([]string{"bot-sessions", "-C", e.dir}) + " " + tc.next
			if code != 0 || !strings.Contains(stderr, refused+"\n"+retry) {
				t.Errorf("exit code = %d, stderr:\n%s\nwant the next command's error", code, stderr)
			}
			records, err := e.loadSessions()
			if err != nil || len(records) != 1 {
				t.Fatalf("records = %+v, %v, want one", records, err)
			}
			if tc.want != "" {
				tc.want += "\n" + retry
			}
			if r := records[0]; r.Error != tc.want || r.WrapperPID != 0 || r.AgentPID != 0 {
				t.Errorf("record = %+v, want error %q", r, tc.want)
			}
		})
	}
}

func TestFailHandOffKeepsAnotherError(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	setSessionsDir(t, e)
	failed, running, gone := t.TempDir(), t.TempDir(), t.TempDir()
	addRecord(t, e, session.Session{Issue: 14, Mode: "review", Worktree: failed, Error: "its tab opened, but the session didn't start within 30s"})
	addRecord(t, e, session.Session{Issue: 15, Mode: "review", Worktree: running, WrapperPID: 7})
	// The wrapper's own multiplexer session lacks a record once the next
	// command has removed it.
	fakeRunnerOf(t, e).add(t, runner.Info{Name: "app#16", PanePID: os.Getpid()})
	for _, wt := range []string{failed, running, gone} {
		if err := e.failHandOff(session.Session{Issue: 16, Mode: "build", Worktree: wt}, "bot-sessions review: refused"); err != nil {
			t.Fatal(err)
		}
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(records))
	for i, r := range records {
		got[i] = fmt.Sprintf("#%d %s %d %q", r.Issue, r.Mode, r.WrapperPID, r.Error)
	}
	want := []string{
		`#14 review 0 "its tab opened, but the session didn't start within 30s"`,
		`#15 review 7 ""`,
		`#16 build 0 "bot-sessions review: refused"`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("records =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestTakeNextLeavesEnclosingFolderRecord(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	setSessionsDir(t, e)
	parent := t.TempDir()
	child := filepath.Join(parent, "sub")
	addRecord(t, e, withState(session.Session{Issue: 14, Mode: "review", Worktree: parent, WrapperPID: 7, AgentPID: 8}, recordState{next: []string{"end", "14"}, handOff: true}))
	if next, err := e.takeNext(child); err != nil || next != nil {
		t.Errorf("e.takeNext(child) = %q, %v, want none", next, err)
	}
	records, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if r := records[0]; !slices.Equal(r.Next(), []string{"end", "14"}) || r.WrapperPID != 7 || r.AgentPID != 8 {
		t.Errorf("record = %+v, want it unchanged", r)
	}
	if next, err := e.takeNext(parent); err != nil || !slices.Equal(next, []string{"end", "14"}) {
		t.Errorf("e.takeNext(parent) = %q, %v, want end 14", next, err)
	}
}

func TestSessionSkipsCleanupWhenClosing(t *testing.T) {
	e, wt := startedSession(t)
	code, stdout, stderr := runSessionCode(t, e, wt, "claude-closing")
	if code != 0 || stdout != "left "+wt+" to the process that is closing it\n" || stderr != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("worktree removed while another process closes the session: %v", err)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].ClosingPID != os.Getpid() {
		t.Errorf("records = %+v, %v, want one closing record", records, err)
	}
}

func TestSessionReplaceEndsOldSession(t *testing.T) {
	t.Run("Claude replaces Codex", func(t *testing.T) { replaceSession(t, "codex", "claude", os.Args[0]) })
	t.Run("Codex replaces Claude", func(t *testing.T) {
		installCodexHelper(t)
		replaceSession(t, "claude", "codex", "codex")
	})
}

func replaceSession(t *testing.T, oldName, newName, program string) {
	e, wt := startedSession(t)
	if code, _, stderr := runPlanCode(e, "16"); code != 0 {
		t.Fatalf("plan 16: exit code = %d, stderr:\n%s", code, stderr)
	}
	other := worktreeOf(t, e, 16)
	oldWrapper := startSleeper(t)
	oldAgent := startSleeper(t)
	otherWrapper := startSleeper(t)
	err := e.updateSessions(func(records []session.Session) ([]session.Session, error) {
		for i := range records {
			switch {
			case e.samePath(records[i].Worktree, wt):
				records[i].Agent = oldName
				records[i].WrapperPID, records[i].AgentPID, records[i].Started = oldWrapper.pid, oldAgent.pid, oldAgent.started
			case e.samePath(records[i].Worktree, other):
				records[i].WrapperPID, records[i].Started = otherWrapper.pid, otherWrapper.started
			}
		}
		return records, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(t.TempDir(), "records.json")
	e.moveTo(wt)
	t.Setenv("BOT_SESSIONS_HELPER", "claude-copy")
	var stdout, stderr strings.Builder
	argv := []string{"session", "--issue", "14", "--mode", "plan", "--replace", "--", program, copied}
	if code := e.run(argv, &stdout, &stderr); code != 0 || stderr.String() != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr.String())
	}
	if oldWrapper.running() || oldAgent.running() {
		t.Error("the old session still runs")
	}
	if !otherWrapper.running() {
		t.Error("the session in another worktree ended")
	}
	var during []session.Session
	if err := json.Unmarshal([]byte(readFile(t, copied)), &during); err != nil {
		t.Fatal(err)
	}
	var mine []session.Session
	for _, r := range during {
		if e.samePath(r.Worktree, wt) {
			mine = append(mine, r)
		}
	}
	if len(during) != 2 || len(mine) != 1 || mine[0].WrapperPID != os.Getpid() || mine[0].ClosingPID != 0 ||
		mine[0].AgentPID <= 0 || recordedAgent(mine[0].Agent) != newName {
		t.Errorf("records while the agent ran = %+v, want the new wrapper's record and the other session's", during)
	}
}

func TestSessionReplaceDropsStoppedSession(t *testing.T) {
	e, wt := startedSession(t)
	setWrapper(t, e, wt, 999999, time.Now().Add(-time.Hour))
	copied := filepath.Join(t.TempDir(), "records.json")
	e.moveTo(wt)
	t.Setenv("BOT_SESSIONS_HELPER", "claude-copy")
	var stdout, stderr strings.Builder
	argv := []string{"session", "--issue", "14", "--mode", "build", "--replace", "--", os.Args[0], copied}
	if code := e.run(argv, &stdout, &stderr); code != 0 || stderr.String() != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr.String())
	}
	var during []session.Session
	if err := json.Unmarshal([]byte(readFile(t, copied)), &during); err != nil {
		t.Fatal(err)
	}
	if len(during) != 1 || during[0].WrapperPID != os.Getpid() || during[0].Mode != "build" {
		t.Errorf("records while Claude Code ran = %+v, want only the new build session", during)
	}
}

func TestSessionRefusesWhenAnotherWrapperRuns(t *testing.T) {
	e, wt := startedSession(t)
	other := startSleeper(t)
	setWrapper(t, e, wt, other.pid, other.started)
	if _, err := e.updateRecord(wt, func(r *session.Session) { r.Agent = "codex" }); err != nil {
		t.Fatal(err)
	}
	before, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	setStdin(e, "\n")
	copied := filepath.Join(t.TempDir(), "records.json")
	code, stdout, stderr := runSessionCode(t, e, wt, "claude-copy", copied)
	if want := fmt.Sprintf("bot-sessions session: #14 already has a plan session in %s (process %d)\n", wt, other.pid); code != 0 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 0 and %q", code, stderr, want)
	}
	if want := "Press Enter to close this tab."; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if _, err := os.Stat(copied); !os.IsNotExist(err) {
		t.Errorf("Claude Code started: %v", err)
	}
	if after, err := e.loadSessions(); err != nil || !reflect.DeepEqual(after, before) {
		t.Errorf("records = %+v, %v, want %+v", after, err, before)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("worktree removed: %v", err)
	}
}

func TestSessionReleasesClaimWhenClaudeFailsToStart(t *testing.T) {
	e, wt := startedSession(t)
	setStdin(e, "\n")
	e.moveTo(wt)
	var stdout, stderr strings.Builder
	missing := filepath.Join(t.TempDir(), "missing-claude")
	argv := []string{"session", "--issue", "14", "--mode", "plan", "--", missing}
	if code := e.run(argv, &stdout, &stderr); code != 0 || !strings.Contains(stderr.String(), "missing-claude") {
		t.Errorf("exit code = %d, stderr = %q, want 0 and the start error", code, stderr.String())
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].WrapperPID != 0 || records[0].AgentPID != 0 || !strings.Contains(records[0].Error, "missing-claude") {
		t.Errorf("records = %+v, %v, want the record without a wrapper and with the start error", records, err)
	}
	copied := filepath.Join(t.TempDir(), "retry.json")
	if code, _, stderr := runSessionCode(t, e, wt, "claude-copy", copied); code != 0 || stderr != "" {
		t.Fatalf("retry exit %d, stderr %q", code, stderr)
	}
	if !strings.Contains(readFile(t, copied), "claudePid") {
		t.Fatal("retry failed to register")
	}
}

func TestRegistrationPreservesReplacement(t *testing.T) {
	e, wt := startedSession(t)
	replacement := startSleeper(t)
	prompt := filepath.Join(t.TempDir(), "prompt")
	writeFile(t, prompt, "build 14")
	file := filepath.Join(t.TempDir(), "pid")
	t.Setenv("BOT_SESSIONS_ARGS", file)
	t.Setenv("BOT_SESSIONS_HELPER", "report-pid")
	var pid int
	e.selfPath = func() (string, error) {
		// Registration timestamps the child after Start.
		e.now = func() time.Time {
			e.now = time.Now
			for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
				data, _ := os.ReadFile(file)
				if _, err := fmt.Sscan(string(data), &pid); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			setWrapper(t, e, wt, replacement.pid, replacement.started)
			return time.Now()
		}
		return sessionSelf, nil
	}
	e.moveTo(wt)
	var stderr strings.Builder
	opts := opening{Session: &session.Session{Issue: 14, Mode: "build"}, promptFile: prompt}
	if code := e.runSession(opts, []string{os.Args[0]}, io.Discard, &stderr); code != 0 || !strings.Contains(stderr.String(), "lost the session claim") {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if pid == 0 || runner.Alive(pid, time.Now()) || readFile(t, file) != fmt.Sprint(pid) || readFile(t, prompt) != "build 14" {
		t.Fatalf("failed registration of child %d must stop it and preserve the prompt", pid)
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].WrapperPID != replacement.pid || !replacement.running() {
		t.Fatalf("records %+v, %v", records, err)
	}
}

func TestSessionRecordsErrorBeforeItsClaim(t *testing.T) {
	t.Parallel()
	e, wt := startedSession(t)
	setStdin(e, "\n")
	e.moveTo(wt)
	var stdout, stderr strings.Builder
	missing := filepath.Join(t.TempDir(), "missing-prompt")
	argv := []string{"session", "--issue", "14", "--mode", "plan", "--prompt-file", missing, "--", os.Args[0]}
	if code := e.run(argv, &stdout, &stderr); code != 0 || !strings.Contains(stderr.String(), "missing-prompt") {
		t.Errorf("exit code = %d, stderr = %q, want 0 and the read error", code, stderr.String())
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 1 || records[0].WrapperPID != 0 || !strings.Contains(records[0].Error, "missing-prompt") {
		t.Errorf("records = %+v, %v, want the record with the read error", records, err)
	}
}

func TestSessionReplacesStoppedWrapperRecord(t *testing.T) {
	e, wt := startedSession(t)
	setWrapper(t, e, wt, 999999, time.Now().Add(-time.Hour))
	copied := filepath.Join(t.TempDir(), "records.json")
	code, _, stderr := runSessionCode(t, e, wt, "claude-copy", copied)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	var during []session.Session
	if err := json.Unmarshal([]byte(readFile(t, copied)), &during); err != nil {
		t.Fatal(err)
	}
	if len(during) != 1 || during[0].WrapperPID != os.Getpid() {
		t.Errorf("records while Claude Code ran = %+v, want this wrapper's record", during)
	}
}

func TestSessionFresh(t *testing.T) {
	e, wt := startedSession(t)
	root := filepath.Dir(filepath.Dir(filepath.Dir(wt)))
	base := strings.TrimSpace(mustGit(t, wt, "rev-parse", "origin/main"))
	mustGit(t, wt, "checkout", "-q", "-b", "feat/x")
	writeFile(t, filepath.Join(wt, "done.txt"), "done\n")
	commitAll(t, wt, "work")
	writeFile(t, filepath.Join(wt, "wip.txt"), "unsaved\n")
	for _, name := range []string{"14.md", "14.draft.md", "14.approved", "14.json"} {
		writeFile(t, filepath.Join(root, "plans", name), "x\n")
	}
	setWrapper(t, e, wt, 999999, time.Now().Add(-time.Hour))
	e.moveTo(wt)
	t.Setenv("BOT_SESSIONS_HELPER", "claude-closing")
	var stdout, stderr strings.Builder
	argv := []string{"session", "--issue", "14", "--mode", "plan", "--replace", "--fresh", base, "--", os.Args[0]}
	if code := e.run(argv, &stdout, &stderr); code != 0 || stderr.String() != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr.String())
	}
	if got := strings.TrimSpace(mustGit(t, wt, "rev-parse", "HEAD")); got != base {
		t.Errorf("HEAD = %q, want %q", got, base)
	}
	if err := exec.Command("git", "-C", wt, "symbolic-ref", "-q", "HEAD").Run(); err == nil {
		t.Error("the worktree has a branch checked out, want it detached")
	}
	for _, name := range []string{"done.txt", "wip.txt"} {
		if _, err := os.Stat(filepath.Join(wt, name)); !os.IsNotExist(err) {
			t.Errorf("%s: %v, want it gone", name, err)
		}
	}
	for _, name := range []string{"14.md", "14.draft.md", "14.approved", "14.json"} {
		if _, err := os.Stat(filepath.Join(root, "plans", name)); !os.IsNotExist(err) {
			t.Errorf("plans/%s: %v, want it deleted", name, err)
		}
	}
	if got := readFile(t, filepath.Join(root, "plans", "12.md")); got != renderedForm(12, "Plan") {
		t.Errorf("plans/12.md = %q, want another issue's plan kept", got)
	}
	mustGit(t, root, "rev-parse", "--verify", "-q", "feat/x")
	if got := recordedModes(t, e); got != "14 plan" {
		t.Errorf("records = %q, want one plan session", got)
	}
}

func TestSessionFreshFailureNamesTheRecovery(t *testing.T) {
	e, wt := startedSession(t)
	root := filepath.Dir(filepath.Dir(filepath.Dir(wt)))
	writeFile(t, filepath.Join(root, "plans", "14.md"), "x\n")
	setWrapper(t, e, wt, 999999, time.Now().Add(-time.Hour))
	pause := &folderReader{r: strings.NewReader("\n")}
	e.stdin = pause
	inside := *e
	inside.moveTo(wt)
	before, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr strings.Builder
	missing := strings.Repeat("1", 40)
	argv := []string{"session", "--issue", "14", "--mode", "plan", "--replace", "--fresh", missing, "--", os.Args[0]}
	if code := inside.run(argv, &stdout, &stderr); code != 0 || !strings.HasSuffix(stderr.String(), "; run bot-sessions -C "+shellQuote(root)+" --mode plan 14\n") {
		t.Errorf("exit code = %d, stderr = %q, want the command that starts #14 again", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(root, "plans", "14.md")); !os.IsNotExist(err) {
		t.Errorf("plans/14.md: %v, want it deleted", err)
	}
	if got := recordedModes(t, e); got != "" {
		t.Errorf("records = %q, want none", got)
	}
	if !e.samePath(pause.folder, root) {
		t.Errorf("the pause waited in %q, want the main worktree %q", pause.folder, root)
	}
	if after, _ := os.Getwd(); after != before {
		t.Errorf("folder after the session = %q, want %q", after, before)
	}
}

// folderReader records the process's folder when the first read starts.
type folderReader struct {
	r      io.Reader
	folder string
}

func (f *folderReader) Read(p []byte) (int, error) {
	if f.folder == "" {
		f.folder, _ = os.Getwd()
	}
	return f.r.Read(p)
}

// sessionArgv runs a session in mode and returns the arguments Claude Code
// received.
func sessionArgv(t *testing.T, mode string) []string {
	t.Helper()
	return sessionArgvWith(t, mode, func(*env, string) {})
}

// sessionArgvWith runs setup on the env that runs the session, and on the
// session's worktree, before the session starts.
func sessionArgvWith(t *testing.T, mode string, setup func(e *env, wt string)) []string {
	t.Helper()
	got, _, _ := runWrappedSession(t, []string{"--issue", "14", "--mode", mode}, setup)
	return got
}

// runWrappedSession runs the session wrapper with flags and returns the
// arguments Claude Code received, its mode variable and its worktree
// variable. An outer session's mode variable is set to draft and its
// worktree variable to elsewhere, which the wrapper must replace.
func runWrappedSession(t *testing.T, flags []string, setup func(e *env, wt string)) ([]string, string, string) {
	t.Helper()
	got, file := runWrappedSessionFile(t, flags, setup)
	return got, readFile(t, file+".mode"), readFile(t, file+".worktree")
}

// runWrappedSessionFile runs the session wrapper as runWrappedSession does,
// and returns Claude Code's arguments and the file that holds them. The
// helper writes Claude Code's variables next to that file.
func runWrappedSessionFile(t *testing.T, flags []string, setup func(e *env, wt string)) ([]string, string) {
	t.Helper()
	e, wt := startedSession(t)
	setup(e, wt)
	e.moveTo(wt)
	t.Setenv("BOT_SESSIONS_HELPER", "claude-args")
	t.Setenv(modeEnv, "draft")
	t.Setenv(worktreeEnv, "elsewhere")
	file := filepath.Join(t.TempDir(), "args.json")
	t.Setenv("BOT_SESSIONS_ARGS", file)
	e.selfPath = func() (string, error) { return sessionSelf, nil }
	var stdout, stderr strings.Builder
	argv := append(append([]string{"session"}, flags...), "--", os.Args[0], "--name", "x", "build 14")
	if code := e.run(argv, &stdout, &stderr); code != 0 || stderr.String() != "" {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr.String())
	}
	var got []string
	if err := json.Unmarshal([]byte(readFile(t, file)), &got); err != nil {
		t.Fatal(err)
	}
	return got, file
}

func TestSessionSetsModeVariable(t *testing.T) {
	for _, mode := range []string{"plan", "build"} {
		t.Run(mode, func(t *testing.T) {
			if _, got, _ := runWrappedSession(t, []string{"--issue", "14", "--mode", mode}, func(*env, string) {}); got != mode {
				t.Errorf("%s = %q, want %q", modeEnv, got, mode)
			}
		})
	}
}

func TestSessionKeepsItsOwnGhToken(t *testing.T) {
	for _, token := range []string{"bot", ""} {
		t.Run(token, func(t *testing.T) {
			t.Setenv(gh.TokenEnv, token)
			t.Setenv("GH_TOKEN", "session")
			t.Setenv("GH_ENTERPRISE_TOKEN", "")
			_, file := runWrappedSessionFile(t, []string{"--issue", "14", "--mode", "build"}, func(*env, string) {})
			if got, want := readFile(t, file+".tokens"), "GH_TOKEN=session GH_ENTERPRISE_TOKEN="; got != want {
				t.Errorf("Claude Code's tokens = %q, want %q", got, want)
			}
		})
	}
}

func TestSessionPutsGhShimFirst(t *testing.T) {
	t.Setenv(gh.GHPathEnv, "")
	bin := filepath.Join(t.TempDir(), "bin")
	real := filepath.Join(t.TempDir(), "gh")
	_, file := runWrappedSessionFile(t, []string{"--issue", "14", "--mode", "build"}, func(e *env, _ string) {
		e.lookPath = func(name string) (string, error) {
			if name == "gh" {
				return real, nil
			}
			return exec.LookPath(name)
		}
		e.ghShim = func(*env, string) (string, error) { return ensureGhShim(bin, os.Args[0]) }
	})
	ghPath, path, _ := strings.Cut(readFile(t, file+".gh"), "\n")
	if ghPath != real || !strings.HasPrefix(path, bin+string(os.PathListSeparator)) {
		t.Errorf("%s = %q and PATH = %q, want %q and PATH that starts with %q", gh.GHPathEnv, ghPath, path, real, bin)
	}
	assertShim(t, bin, os.Args[0])
}

func TestPathName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		environ []string
		goos    string
		want    string
	}{
		{[]string{"A=1", "Path=C:\\bin"}, "windows", "Path"},
		{[]string{"A=1"}, "windows", "PATH"},
		{[]string{"Path=/bin", "PATH=/usr/bin"}, "linux", "PATH"},
	} {
		if got := pathName(tc.environ, tc.goos); got != tc.want {
			t.Errorf("pathName(%q, %s) = %q, want %q", tc.environ, tc.goos, got, tc.want)
		}
	}
}

func TestSessionGhPathSkipsShim(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	name := "gh"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	real := filepath.Join(other, name)
	writeFile(t, real, "#!/bin/sh\n")
	if err := os.Chmod(real, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+other+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(gh.GHPathEnv, filepath.Join(bin, name))
	_, file := runWrappedSessionFile(t, []string{"--issue", "14", "--mode", "build"}, func(e *env, _ string) {
		e.ghShim = func(*env, string) (string, error) { return ensureGhShim(bin, os.Args[0]) }
	})
	if ghPath, _, _ := strings.Cut(readFile(t, file+".gh"), "\n"); ghPath != real {
		t.Errorf("%s = %q, want the gh outside the shim folder, %q", gh.GHPathEnv, ghPath, real)
	}
}

// assertShim fails unless the gh shim in bin is self, or holds its bytes.
func assertShim(t *testing.T, bin, self string) {
	t.Helper()
	name := "gh"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	shim, err := os.Stat(filepath.Join(bin, name))
	if err != nil {
		t.Fatal(err)
	}
	selfInfo, err := os.Stat(self)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(shim, selfInfo) && !sameBytes(filepath.Join(bin, name), self) {
		t.Errorf("the shim in %s differs from %s", bin, self)
	}
}

func TestEnsureGhShimReplacesOtherProgram(t *testing.T) {
	t.Parallel()
	bin := filepath.Join(t.TempDir(), "bin")
	self := filepath.Join(t.TempDir(), "bot-sessions")
	writeFile(t, self, "first")
	if got, err := ensureGhShim(bin, self); err != nil || got != bin {
		t.Fatalf("ensureGhShim = %q, %v, want %q", got, err, bin)
	}
	assertShim(t, bin, self)
	name := "gh"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	before, err := os.Stat(filepath.Join(bin, name))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ensureGhShim(bin, self); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(filepath.Join(bin, name)); err != nil || !os.SameFile(before, after) {
		t.Errorf("a second call with the same program replaced the shim: %v", err)
	}
	other := filepath.Join(t.TempDir(), "bot-sessions")
	writeFile(t, other, "second")
	if _, err := ensureGhShim(bin, other); err != nil {
		t.Fatal(err)
	}
	assertShim(t, bin, other)
}

func TestSessionReplacesInheritedApprovalProgram(t *testing.T) {
	t.Setenv(runner.ProgramEnv, "outer")
	_, file := runWrappedSessionFile(t, []string{"--issue", "14", "--mode", "build"}, func(*env, string) {})
	if got := readFile(t, file+".program"); got != filepath.ToSlash(sessionSelf) {
		t.Errorf("session program = %q, want %q", got, filepath.ToSlash(sessionSelf))
	}
}

func TestSessionSetsWorktreeVariable(t *testing.T) {
	e := testEnv(t, t.TempDir())
	var wt string
	_, _, got := runWrappedSession(t, []string{"--issue", "14", "--mode", "build"}, func(_ *env, dir string) { wt = dir })
	if !e.samePath(got, wt) {
		t.Errorf("%s = %q, want %q", worktreeEnv, got, wt)
	}
}

// draftSession runs a draft session whose prompt file holds prompt, and
// returns Claude Code's arguments, its mode variable and the prompt file.
func draftSession(t *testing.T, prompt string) ([]string, string, string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "draft-1.md")
	writeFile(t, file, prompt)
	args, mode, _ := runWrappedSession(t, []string{"--mode", "draft", "--prompt-file", file}, func(*env, string) {})
	return args, mode, file
}

func TestDraftSessionPassesThePromptLast(t *testing.T) {
	message := "line one\nline two"
	prompt := session.Draft{}.MessagePrompt(message)
	args, mode, file := draftSession(t, message)
	if mode != "draft" {
		t.Errorf("%s = %q, want draft", modeEnv, mode)
	}
	if want := []string{"--name", "x", "build 14", prompt}; len(args) < 4 || !slices.Equal(args[len(args)-4:], want) {
		t.Errorf("args = %q, want them to end with %q", args, want)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("prompt file still exists: %v", err)
	}
}

func TestIssueSessionPassesThePromptFileLast(t *testing.T) {
	file := filepath.Join(t.TempDir(), "restart-14.md")
	prompt := "plan 14\n\nReason for going back: \"x\""
	writeFile(t, file, prompt)
	args, _, _ := runWrappedSession(t, []string{"--issue", "14", "--mode", "plan", "--prompt-file", file}, func(*env, string) {})
	if len(args) == 0 || args[len(args)-1] != prompt {
		t.Errorf("args = %q, want them to end with %q", args, prompt)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("prompt file still exists: %v", err)
	}
}

// keepDraftsIn points the temp folder at a new folder, where a failed
// draft session keeps its message.
func keepDraftsIn(t *testing.T) string {
	t.Helper()
	temp := t.TempDir()
	for _, name := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(name, temp)
	}
	return temp
}

// checkKeptDraft checks that the message moved from file to one kept file
// in temp, and that stderr ends by naming it.
func checkKeptDraft(t *testing.T, temp, file, stderr string) {
	t.Helper()
	kept, err := filepath.Glob(filepath.Join(temp, "bot-sessions-draft-*.md"))
	if err != nil || len(kept) != 1 || readFile(t, kept[0]) != "the message" {
		t.Fatalf("kept messages %q, %v, want one that holds the message", kept, err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("prompt file stays: %v", err)
	}
	if suffix := "; the first prompt stays in " + kept[0] + "\n"; !strings.HasSuffix(stderr, suffix) {
		t.Errorf("stderr = %q, want it to end with %q", stderr, suffix)
	}
}

func TestDraftSessionKeepsThePromptWhenClaudeFailsToStart(t *testing.T) {
	e, wt := startedSession(t)
	temp := keepDraftsIn(t)
	e.moveTo(wt)
	e.stdin = strings.NewReader("\n")
	file := filepath.Join(t.TempDir(), "draft-1.md")
	writeFile(t, file, "the message")
	var stdout, stderr strings.Builder
	argv := []string{"session", "--mode", "draft", "--prompt-file", file, "--", filepath.Join(t.TempDir(), "missing-claude")}
	if code := e.run(argv, &stdout, &stderr); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	checkKeptDraft(t, temp, file, stderr.String())
}

func TestDraftSessionOutsideARepositoryNamesThePrompt(t *testing.T) {
	e := testEnv(t, t.TempDir())
	temp := keepDraftsIn(t)
	e.moveTo(t.TempDir())
	e.stdin = strings.NewReader("\n")
	file := filepath.Join(t.TempDir(), "draft-1.md")
	writeFile(t, file, "the message")
	var stdout, stderr strings.Builder
	if code := e.run([]string{"session", "--mode", "draft", "--prompt-file", file, "--", "claude"}, &stdout, &stderr); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	checkKeptDraft(t, temp, file, stderr.String())
}

func TestDraftSessionRunsApprovalAndRulesWithoutReviewGate(t *testing.T) {
	args, _, _ := draftSession(t, "p")
	if len(args) != 8 || args[0] != "--mcp-config" || args[2] != "--settings" {
		t.Fatalf("args = %q, want --mcp-config JSON, then --settings JSON", args)
	}
	var s sessionHooks
	if err := json.Unmarshal([]byte(args[3]), &s); err != nil {
		t.Fatal(err)
	}
	if g := s.Hooks["PreToolUse"]; len(g) != 1 || g[0].Hooks[0].Command != sessionProgram+" approval" {
		t.Errorf("PreToolUse hooks = %+v, want the approval hook", g)
	}
	checkSessionRules(t, s)
	checkTurnHooks(t, s)
}

func TestSessionWithoutModeRunsApprovalAndRulesWithoutReviewGate(t *testing.T) {
	args, mode, _ := runWrappedSession(t, nil, func(e *env, wt string) {
		if err := e.dropRecord(wt); err != nil {
			t.Fatal(err)
		}
	})
	if mode != "" {
		t.Errorf("%s = %q, want it empty", modeEnv, mode)
	}
	if len(args) != 7 || args[0] != "--mcp-config" || args[2] != "--settings" {
		t.Fatalf("args = %q, want --mcp-config JSON, then --settings JSON", args)
	}
	var s sessionHooks
	if err := json.Unmarshal([]byte(args[3]), &s); err != nil {
		t.Fatal(err)
	}
	if g := s.Hooks["PreToolUse"]; len(g) != 1 || g[0].Hooks[0].Command != sessionProgram+" approval" {
		t.Errorf("PreToolUse hooks = %+v, want the approval hook", g)
	}
	checkSessionRules(t, s)
	checkTurnHooks(t, s)
}

func TestSessionWithoutIssueRecordsAndDropsRecord(t *testing.T) {
	e := testEnv(t, newStartRepo(t))
	main := e.dir
	t.Setenv("BOT_SESSIONS_HELPER", "claude-copy")
	copied := filepath.Join(t.TempDir(), "records.json")
	var stdout, stderr strings.Builder
	if code := e.run([]string{"session", "--", os.Args[0], copied}, &stdout, &stderr); code != 0 || stderr.String() != "" || stdout.String() != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr:\n%s", code, stdout.String(), stderr.String())
	}
	var during []session.Session
	if err := json.Unmarshal([]byte(readFile(t, copied)), &during); err != nil {
		t.Fatal(err)
	}
	if len(during) != 1 || during[0].Issue != 0 || during[0].Mode != "" || during[0].WrapperPID != os.Getpid() || during[0].AgentPID == 0 || !e.samePath(during[0].Worktree, main) {
		t.Errorf("records while Claude Code ran = %+v, want one record without an issue or a mode, with both PIDs, in %s", during, main)
	}
	if after, err := e.loadSessions(); err != nil || len(after) != 0 {
		t.Errorf("records after = %+v, %v, want none", after, err)
	}
	if _, err := os.Stat(main); err != nil {
		t.Errorf("main worktree: %v", err)
	}
}

// setupSession runs a setup session with c in the main worktree of a new
// repository, with argv after the fake Claude Code, and returns the env and
// the main worktree.
func setupSession(t *testing.T, c choice, argv ...string) (*env, string) {
	t.Helper()
	e := testEnv(t, newStartRepo(t))
	main := e.dir
	var stdout, stderr strings.Builder
	if err := e.wrapSetupSession(c, append([]string{os.Args[0]}, argv...), &stdout, &stderr); err != nil || stderr.String() != "" || stdout.String() != "" {
		t.Fatalf("err = %v, stdout = %q, stderr:\n%s", err, stdout.String(), stderr.String())
	}
	return e, main
}

func TestSetupSessionRecordsAndDropsRecord(t *testing.T) {
	t.Setenv("BOT_SESSIONS_HELPER", "claude-copy")
	copied := filepath.Join(t.TempDir(), "records.json")
	e, main := setupSession(t, choice{Model: "opus", Effort: "high"}, copied)
	var during []session.Session
	if err := json.Unmarshal([]byte(readFile(t, copied)), &during); err != nil {
		t.Fatal(err)
	}
	if len(during) != 1 || during[0].Issue != 0 || during[0].Mode != "setup" || during[0].Model != "opus" || during[0].Effort != "high" || during[0].WrapperPID != os.Getpid() || during[0].AgentPID == 0 || !e.samePath(during[0].Worktree, main) {
		t.Errorf("records while Claude Code ran = %+v, want one setup record without an issue, with model opus, effort high and both PIDs, in %s", during, main)
	}
	if after, err := e.loadSessions(); err != nil || len(after) != 0 {
		t.Errorf("records after = %+v, %v, want none", after, err)
	}
	if _, err := os.Stat(main); err != nil {
		t.Errorf("main worktree: %v", err)
	}
}

func TestSetupSessionDeniesFileToolsAndRunsApproval(t *testing.T) {
	t.Setenv("BOT_SESSIONS_HELPER", "claude-args")
	t.Setenv(modeEnv, "draft")
	file := filepath.Join(t.TempDir(), "args.json")
	t.Setenv("BOT_SESSIONS_ARGS", file)
	setupSession(t, choice{}, "the prompt")
	var args []string
	if err := json.Unmarshal([]byte(readFile(t, file)), &args); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, file+".mode"); got != "setup" {
		t.Errorf("%s = %q, want setup", modeEnv, got)
	}
	want := []string{"--disallowedTools", "Edit", "Write", "NotebookEdit", "--mcp-config"}
	if len(args) != 9 || !slices.Equal(args[:5], want) || args[6] != "--settings" || args[8] != "the prompt" {
		t.Fatalf("args = %q, want %q, the MCP JSON, --settings, the settings JSON, then the prompt", args, want)
	}
	var s sessionHooks
	if err := json.Unmarshal([]byte(args[7]), &s); err != nil {
		t.Fatal(err)
	}
	if g := s.Hooks["PreToolUse"]; len(g) != 1 || !strings.HasSuffix(g[0].Hooks[0].Command, " approval") {
		t.Errorf("PreToolUse hooks = %+v, want the approval hook", g)
	}
}

func TestSessionWithoutIssueRefusesIssueRecord(t *testing.T) {
	e, wt := startedSession(t)
	setWrapper(t, e, wt, 0, time.Now().Add(-time.Hour))
	before, err := e.loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	setStdin(e, "\n")
	inside := *e
	inside.moveTo(wt)
	t.Setenv("BOT_SESSIONS_HELPER", "claude-copy")
	copied := filepath.Join(t.TempDir(), "records.json")
	var stdout, stderr strings.Builder
	code := inside.run([]string{"session", "--", os.Args[0], copied}, &stdout, &stderr)
	if want := fmt.Sprintf("bot-sessions session: %s holds the record of the plan session for #14\n", wt); code != 0 || stderr.String() != want {
		t.Errorf("exit code = %d, stderr = %q, want 0 and %q", code, stderr.String(), want)
	}
	if _, err := os.Stat(copied); !os.IsNotExist(err) {
		t.Errorf("Claude Code started: %v", err)
	}
	if after, err := e.loadSessions(); err != nil || !reflect.DeepEqual(after, before) {
		t.Errorf("records = %+v, %v, want %+v", after, err, before)
	}
}

func TestSessionWithoutIssueDropsRecordWhenClaudeFailsToStart(t *testing.T) {
	e := testEnv(t, newStartRepo(t))
	setStdin(e, "\n")
	var stdout, stderr strings.Builder
	missing := filepath.Join(t.TempDir(), "missing-claude")
	if code := e.run([]string{"session", "--", missing}, &stdout, &stderr); code != 0 || !strings.Contains(stderr.String(), "missing-claude") {
		t.Errorf("exit code = %d, stderr = %q, want 0 and the start error", code, stderr.String())
	}
	if records, err := e.loadSessions(); err != nil || len(records) != 0 {
		t.Errorf("records = %+v, %v, want none", records, err)
	}
}

func TestSessionRefusesMismatchedFlags(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for name, flags := range map[string][]string{
		"draft without prompt file": {"--mode", "draft"},
		"draft with issue":          {"--issue", "14", "--mode", "draft", "--prompt-file", "p.md"},
		"plan without issue":        {"--mode", "plan"},
		"draft with replace":        {"--mode", "draft", "--prompt-file", "p.md", "--replace"},
		"issue without mode":        {"--issue", "14"},
		"replace without mode":      {"--replace"},
		"fresh without mode":        {"--replace", "--fresh", "HEAD"},
		"prompt file without mode":  {"--prompt-file", "p.md"},
		"setup":                     {"--mode", "setup"},
		"resume with prompt file":   {"--issue", "14", "--mode", "plan", "--resume", "id", "--prompt-file", "p.md"},
		"resume with fresh":         {"--issue", "14", "--mode", "plan", "--replace", "--fresh", "HEAD", "--resume", "id"},
		"resume of a draft":         {"--mode", "draft", "--prompt-file", "p.md", "--resume", "id"},
		"resume without mode":       {"--resume", "id"},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			argv := append(append([]string{"session"}, flags...), "--", "claude")
			if code := e.run(argv, &stdout, &stderr); code != 2 || stderr.String() != "usage: "+sessionSynopsis+"\n" {
				t.Errorf("exit code = %d, stderr = %q, want usage", code, stderr.String())
			}
		})
	}
}

func TestSessionRejectsExecuteMode(t *testing.T) {
	e := testEnv(t, t.TempDir())
	var stdout, stderr strings.Builder
	code := e.run([]string{"session", "--issue", "14", "--mode", "execute", "--", "claude"}, &stdout, &stderr)
	if want := "bot-sessions session: --mode is \"execute\"; use plan, build, review, draft or release\n"; code != 2 || stderr.String() != want {
		t.Errorf("exit code = %d, stderr = %q, want %q", code, stderr.String(), want)
	}
	if _, got, _ := runWrappedSession(t, []string{"--issue", "14", "--mode", "build"}, func(*env, string) {}); got != "build" {
		t.Errorf("%s = %q, want build", modeEnv, got)
	}
}

type sessionHooks struct {
	Permissions struct{ Ask []string }
	Hooks       map[string][]struct {
		Matcher string
		Hooks   []struct{ Command, Shell, OnFailure string }
	}
}

// parseSessionArgv checks that got starts with --mcp-config, --settings
// and --session-id and ends with the arguments that start passed, and
// returns the settings.
func parseSessionArgv(t *testing.T, got []string) sessionHooks {
	t.Helper()
	if len(got) < 6 || got[4] != "--session-id" {
		t.Fatalf("args = %q, want --session-id after --settings", got)
	}
	got = slices.Delete(slices.Clone(got), 4, 6)
	if len(got) != 7 || got[0] != "--mcp-config" || got[2] != "--settings" || !slices.Equal(got[4:], []string{"--name", "x", "build 14"}) {
		t.Fatalf("args = %q, want --mcp-config and --settings JSON, then the start arguments", got)
	}
	if !strings.Contains(got[1], `"args":["approval","serve",`) {
		t.Errorf("--mcp-config = %s, want the bot-sessions server that runs approval serve", got[1])
	}
	var s sessionHooks
	if err := json.Unmarshal([]byte(got[3]), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// sessionSelf fakes the bot-sessions path in a form native to the running
// system, because filepath.ToSlash converts backslashes only on Windows.
var sessionSelf, sessionProgram = func() (string, string) {
	if runtime.GOOS == "windows" {
		return `C:\Program Files\bot-sessions\bot-sessions.exe`, `p='C:/Program Files/bot-sessions/bot-sessions.exe'; [ -f "$p" ] || p=bot-sessions; "$p"`
	}
	return "/opt/bot sessions/bot-sessions", `p='/opt/bot sessions/bot-sessions'; [ -f "$p" ] || p=bot-sessions; "$p"`
}()

func TestSessionHooksFallBackToPath(t *testing.T) {
	bash := hookBash(t)
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	fake := func(path, name string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\necho \"" + name + " $*\" >> '" + filepath.ToSlash(calls) + "'\n"
		if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(dir, "bin")
	fake(filepath.Join(bin, "bot-sessions"), "path")
	self := filepath.Join(dir, "it's here", "bot-sessions")
	fake(self, "self")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	run := func() string {
		t.Helper()
		os.Remove(calls)
		if out, err := exec.Command(bash, "-c", claude.HookProgram(self)+" session-hook").CombinedOutput(); err != nil {
			t.Fatalf("hook: %v\n%s", err, out)
		}
		return readFile(t, calls)
	}
	if got := run(); got != "self session-hook\n" {
		t.Errorf("with the wrapper's program, calls = %q, want it to get session-hook", got)
	}
	if err := os.Remove(self); err != nil {
		t.Fatal(err)
	}
	if got := run(); got != "path session-hook\n" {
		t.Errorf("without the wrapper's program, calls = %q, want the bot-sessions on PATH to get session-hook", got)
	}
}

func TestLiveProgramFallsBackToPath(t *testing.T) {
	dir := t.TempDir()
	self := filepath.Join(dir, "self")
	writeFile(t, self, "")
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	onPath := filepath.Join(bin, "bot-sessions")
	if runtime.GOOS == "windows" {
		onPath += ".exe"
	}
	if err := os.WriteFile(onPath, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if got := liveProgram(self); got != self {
		t.Errorf("liveProgram with self present = %q, want %q", got, self)
	}
	if err := os.Remove(self); err != nil {
		t.Fatal(err)
	}
	if got := liveProgram(self); got != onPath {
		t.Errorf("liveProgram without self = %q, want %q", got, onPath)
	}
	t.Setenv("PATH", dir)
	if got := liveProgram(self); got != self {
		t.Errorf("liveProgram without self or bot-sessions on PATH = %q, want %q", got, self)
	}
}

func TestBuildSessionRunsReviewGate(t *testing.T) {
	checkTurnHooks(t, parseSessionArgv(t, sessionArgv(t, "build")), sessionProgram+" review-gate")
}

func TestReviewSessionRunsBranchReviewGate(t *testing.T) {
	checkTurnHooks(t, parseSessionArgv(t, sessionArgv(t, "review")), sessionProgram+" review-gate --branch")
}

// checkTurnHooks checks that s holds one Stop group that runs gates, then
// session-hook, and one UserPromptSubmit group that runs session-hook.
func checkTurnHooks(t *testing.T, s sessionHooks, gates ...string) {
	t.Helper()
	hook := sessionProgram + " session-hook"
	for event, want := range map[string][]string{"Stop": append(gates, hook), "UserPromptSubmit": {hook}} {
		var got []string
		for _, g := range s.Hooks[event] {
			for _, h := range g.Hooks {
				if h.Shell != "bash" {
					t.Errorf("%s hook %q runs in %q, want bash", event, h.Command, h.Shell)
				}
				got = append(got, h.Command)
			}
		}
		if len(s.Hooks[event]) != 1 || !slices.Equal(got, want) {
			t.Errorf("%s hooks = %+v, want one group that runs %q", event, s.Hooks[event], want)
		}
	}
}

func TestSessionsRunApprovalAndRules(t *testing.T) {
	for _, mode := range []string{"plan", "build"} {
		t.Run(mode, func(t *testing.T) {
			s := parseSessionArgv(t, sessionArgv(t, mode))
			for _, event := range []string{"PreToolUse"} {
				g := s.Hooks[event]
				if len(g) != 1 || g[0].Matcher != claude.RunTool || g[0].Hooks[0].Command != sessionProgram+" approval" || g[0].Hooks[0].Shell != "bash" {
					t.Errorf("%s hooks = %+v, want the approval hook by its absolute path", event, g)
				}
			}
			checkSessionRules(t, s)
			if s.Permissions.Ask != nil {
				t.Errorf("ask rules = %q, want none", s.Permissions.Ask)
			}
			if mode == "plan" {
				checkTurnHooks(t, s)
			}
		})
	}
}

// checkSessionRules checks that s holds one SessionStart group without a
// matcher, with one handler per rules call.
func checkSessionRules(t *testing.T, s sessionHooks) {
	t.Helper()
	checkSessionRulesCalls(t, s, rulesCalls())
}

// checkSessionRulesCalls checks that s holds one SessionStart group without
// a matcher, with one handler for each of calls.
func checkSessionRulesCalls(t *testing.T, s sessionHooks, calls []string) {
	t.Helper()
	g := s.Hooks["SessionStart"]
	if len(g) != 1 || g[0].Matcher != "" || len(g[0].Hooks) != len(calls) {
		t.Fatalf("SessionStart hooks = %+v, want one group with %d handlers", g, len(calls))
	}
	for i, h := range g[0].Hooks {
		if want := sessionProgram + " " + calls[i]; h.Command != want || h.Shell != "bash" {
			t.Errorf("SessionStart handler %d = %+v, want %q in bash", i+1, h, want)
		}
	}
}

// builtInRulesCalls lists the rules calls for the built-in topics, which
// opt-in wrote before added topics existed.
func builtInRulesCalls() []string {
	return rulesCalls()[:len(ruleTopics)]
}

// slotRulesCalls lists the rules calls for added topics.
func slotRulesCalls() []string {
	return rulesCalls()[len(ruleTopics):]
}

// oldRepoSettings is a .claude/settings.json that an older bot-sessions
// wrote. It runs the approval hook when approval is true, and each of
// calls, such as
// "rules tests".
func oldRepoSettings(approval bool, calls ...string) string {
	handler := func(command string) []any {
		return []any{map[string]any{"type": "command", "command": "if command -v bot-sessions >/dev/null 2>&1; then bot-sessions " + command + "; fi", "shell": "bash"}}
	}
	hooks := map[string]any{}
	if approval {
		hooks["PreToolUse"] = []any{map[string]any{"matcher": "Bash|PowerShell|Monitor", "hooks": handler("approval")}}
		hooks["PreSkillShellCommand"] = []any{map[string]any{"matcher": "Bash|PowerShell", "hooks": handler("approval")}}
	}
	var rules []any
	for _, call := range calls {
		rules = append(rules, handler(call)...)
	}
	if rules != nil {
		hooks["SessionStart"] = []any{map[string]any{"hooks": rules}}
	}
	data, err := json.MarshalIndent(map[string]any{"hooks": hooks}, "", "  ")
	if err != nil {
		panic(err)
	}
	return string(data)
}

// sessionWithRepoSettings runs a session in mode in a worktree whose
// .claude/settings.json holds settings, with lookPath finding bot-sessions at
// onPath.
func sessionWithRepoSettings(t *testing.T, mode, onPath, settings string) []string {
	t.Helper()
	return sessionArgvWith(t, mode, func(e *env, wt string) {
		e.lookPath = func(file string) (string, error) {
			if file == "bot-sessions" && onPath != "" {
				return onPath, nil
			}
			return "", errors.New("not found")
		}
		if err := os.MkdirAll(filepath.Join(wt, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(wt, ".claude", "settings.json"), settings)
	})
}

func TestSessionKeepsApprovalWhenRepositoryCheckIsPartial(t *testing.T) {
	var settings map[string]map[string]any
	if err := json.Unmarshal([]byte(oldRepoSettings(true)), &settings); err != nil {
		t.Fatal(err)
	}
	delete(settings["hooks"], "PreSkillShellCommand")
	data, _ := json.Marshal(settings)
	s := parseSessionArgv(t, sessionWithRepoSettings(t, "build", sessionSelf, string(data)))
	for _, event := range []string{"PreToolUse"} {
		if g := s.Hooks[event]; len(g) != 1 || g[0].Hooks[0].Command != sessionProgram+" approval" {
			t.Errorf("%s hooks = %+v, want the session's approval hook", event, g)
		}
	}
}

func TestSessionKeepsBlockingApprovalWithLegacyHooks(t *testing.T) {
	settings := oldRepoSettings(true, rulesCalls()...)
	s := parseSessionArgv(t, sessionWithRepoSettings(t, "build", sessionSelf, settings))
	for _, event := range []string{"PreToolUse"} {
		if g := s.Hooks[event]; len(g) != 1 || g[0].Hooks[0].OnFailure != "block" || g[0].Hooks[0].Command != sessionProgram+" approval" {
			t.Errorf("%s lacks a blocking approval hook: %+v", event, g)
		}
	}
	if s.Hooks["SessionStart"] != nil {
		t.Fatal("duplicated the repository's rules")
	}
}

func TestSessionSkipsRulesWhenRepositoryRunsThem(t *testing.T) {
	s := parseSessionArgv(t, sessionWithRepoSettings(t, "plan", sessionSelf, oldRepoSettings(false, rulesCalls()...)))
	if s.Hooks["SessionStart"] != nil {
		t.Errorf("SessionStart hooks = %+v, want the repository's rules hooks only", s.Hooks["SessionStart"])
	}
	if g := s.Hooks["PreToolUse"]; len(g) != 1 || g[0].Hooks[0].Command != sessionProgram+" approval" {
		t.Errorf("PreToolUse hooks = %+v, want the session's approval hook", g)
	}
}

func TestSessionAddsSlotsWhenRepositoryRunsOnlyBuiltInTopics(t *testing.T) {
	s := parseSessionArgv(t, sessionWithRepoSettings(t, "plan", sessionSelf, oldRepoSettings(true, builtInRulesCalls()...)))
	checkSessionRulesCalls(t, s, slotRulesCalls())
}

func TestSessionAddsOnlyTheRulesCallsRepositoryLacks(t *testing.T) {
	builtIn := builtInRulesCalls()
	s := parseSessionArgv(t, sessionWithRepoSettings(t, "plan", sessionSelf, oldRepoSettings(true, builtIn[:len(builtIn)-1]...)))
	checkSessionRulesCalls(t, s, append([]string{builtIn[len(builtIn)-1]}, slotRulesCalls()...))
}

func TestSessionKeepsHooksWhenBotSessionsIsMissingFromThePath(t *testing.T) {
	s := parseSessionArgv(t, sessionWithRepoSettings(t, "build", "", string(claude.ProjectSettings(optInHooks()))))
	if g := s.Hooks["PreToolUse"]; len(g) != 1 || g[0].Hooks[0].Command != sessionProgram+" approval" {
		t.Errorf("PreToolUse hooks = %+v, want the session's approval hook", g)
	}
	checkSessionRules(t, s)
}

func TestSessionWithAnotherBuildOnThePathKeepsApprovalAndSkipsRules(t *testing.T) {
	s := parseSessionArgv(t, sessionWithRepoSettings(t, "build", "C:/old/bot-sessions.exe", oldRepoSettings(true, rulesCalls()...)))
	if g := s.Hooks["PreToolUse"]; len(g) != 1 || g[0].Hooks[0].Command != sessionProgram+" approval" {
		t.Errorf("PreToolUse hooks = %+v, want the session's approval hook", g)
	}
	if s.Hooks["SessionStart"] != nil {
		t.Errorf("SessionStart hooks = %+v, want the repository's rules hooks only", s.Hooks["SessionStart"])
	}
}

func TestSessionKeepsApprovalWhenRepositoryApprovalHasAnIfFilter(t *testing.T) {
	settings := strings.Replace(oldRepoSettings(true), `"shell": "bash",`, `"if": "Bash(gh *)", "shell": "bash",`, 1)
	if !strings.Contains(settings, `"if"`) {
		t.Fatalf("settings lack the if filter:\n%s", settings)
	}
	s := parseSessionArgv(t, sessionWithRepoSettings(t, "build", sessionSelf, settings))
	for _, event := range []string{"PreToolUse"} {
		if g := s.Hooks[event]; len(g) != 1 || g[0].Hooks[0].Command != sessionProgram+" approval" {
			t.Errorf("%s hooks = %+v, want the session's approval hook", event, g)
		}
	}
}

func TestSessionAddsApprovalWhenRepositoryRunsRetiredGuard(t *testing.T) {
	settings := strings.ReplaceAll(oldRepoSettings(true), "bot-sessions approval", "bot-sessions guard")
	if !strings.Contains(settings, "bot-sessions guard") {
		t.Fatalf("settings lack the retired hook:\n%s", settings)
	}
	s := parseSessionArgv(t, sessionWithRepoSettings(t, "build", sessionSelf, settings))
	for _, event := range []string{"PreToolUse"} {
		if g := s.Hooks[event]; len(g) != 1 || g[0].Hooks[0].Command != sessionProgram+" approval" {
			t.Errorf("%s hooks = %+v, want the session's approval hook", event, g)
		}
	}
}

func TestPlanSessionKeepsBlockingApprovalWithCurrentHooks(t *testing.T) {
	s := parseSessionArgv(t, sessionWithRepoSettings(t, "plan", sessionSelf, string(claude.ProjectSettings(optInHooks()))))
	g := s.Hooks["PreToolUse"]
	if s.Hooks["SessionStart"] != nil || len(g) != 1 || len(g[0].Hooks) != 1 || g[0].Hooks[0].OnFailure != "block" || g[0].Hooks[0].Command != sessionProgram+" approval" {
		t.Errorf("session hooks = %+v", s.Hooks)
	}
	checkTurnHooks(t, s)
}

func TestSessionSettingsHoldOnlyHooks(t *testing.T) {
	t.Parallel()
	got := claude.WithSettings([]string{"claude"}, claude.Hooks{Tool: "x approval", Start: []string{"x rules tests"}, Stop: []string{"x review-gate"}})[2]
	var settings struct {
		Hooks    map[string]json.RawMessage
		Disabled []string `json:"disabledMcpjsonServers"`
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(got), &settings); err != nil || json.Unmarshal([]byte(got), &keys) != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 || len(settings.Hooks) != 3 || !slices.Equal(settings.Disabled, []string{"bot-sessions"}) {
		t.Errorf("settings = %s, want three hook events and the repository's bot-sessions server turned off", got)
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
// level, runs Claude Code with the session's hooks, and returns the sorted lines
// that the hooks wrote.
func runClaudeWithGate(t *testing.T, managed, managedOnly bool) []string {
	t.Helper()
	repo := gateRepo(t, testEnv(t, t.TempDir()), "feat/x")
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
	argv := claude.WithSettings([]string{"claude", "-p", "Reply with ok.", "--model", "haiku"}, claude.Hooks{Tool: markCommand("approval"), Stop: []string{markCommand("gate")}})
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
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

func TestSessionCommandUsesClaudeAdapter(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	e.claude.NewCmd = func(ctx context.Context, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "adapter-claude", args...)
	}
	for _, tc := range []struct{ argv, want []string }{
		{argv: []string{"claude", "--name", "x"}, want: []string{"adapter-claude", "--name", "x"}},
		{argv: []string{"fake", "--name", "x"}, want: []string{"fake", "--name", "x"}},
	} {
		if got := e.sessionCommand(tc.argv).Args; !slices.Equal(got, tc.want) {
			t.Errorf("sessionCommand(%q) args = %q, want %q", tc.argv, got, tc.want)
		}
	}
}

// readyReviews makes a build or review session in wt ready: its commit
// review is closed, both branch reviews of HEAD are done, and its pull
// request is merged.
func readyReviews(t *testing.T, e *env, wt string) {
	t.Helper()
	head := strings.TrimSpace(mustGit(t, wt, "rev-parse", "HEAD"))
	e.listReviews = func(*env, string, ...string) ([]roborev.Job, error) {
		return []roborev.Job{{ID: 6, Status: "done", Closed: true, GitRef: branchReviewRef(head)}, {ID: 7, Status: "done", Closed: true, GitRef: prReviewRef(head)}}, nil
	}
	e.mergedPR = func(*env, string, string) (bool, error) { return true, nil }
}

func TestHandOff(t *testing.T) {
	e := testEnv(t, t.TempDir())
	wt := t.TempDir()
	for _, tc := range []struct {
		name   string
		env    string
		rec    session.Session
		want   bool
		next   []string
		stdout string
	}{
		{"outside a session", "", withState(session.Session{Mode: "draft", Worktree: wt}, recordState{filed: true}), false, nil, ""},
		{"next command recorded", wt, withState(session.Session{Mode: "draft", Worktree: wt}, recordState{filed: true, next: []string{"plan", "50"}}), false, []string{"plan", "50"}, ""},
		{"step unfinished", wt, session.Session{Mode: session.SetupMode, Worktree: wt}, false, nil, ""},
		{"session without a mode", wt, session.Session{Worktree: wt}, false, nil, ""},
		{"unfiled draft session", wt, session.Session{Mode: "draft", Worktree: wt}, true, []string{"plan", "51"},
			"the draft session for " + filepath.Base(wt) + " closes after this turn when it is ready, and then bot-sessions plan 51 runs in its tab\n"},
		{"filed draft session", wt, withState(session.Session{Mode: "draft", Worktree: wt}, recordState{filed: true}), true, []string{"plan", "51"},
			"the draft session for " + filepath.Base(wt) + " closes after this turn when it is ready, and then bot-sessions plan 51 runs in its tab\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setSessionsDir(t, e)
			addRecord(t, e, tc.rec)
			t.Setenv(worktreeEnv, tc.env)
			e.runArgs = []string{"plan", "51"}
			var stdout strings.Builder
			got, err := e.handOff(&stdout)
			if err != nil || got != tc.want || stdout.String() != tc.stdout {
				t.Errorf("handOff = %v, %v, stdout %q, want %v, nil, %q", got, err, stdout.String(), tc.want, tc.stdout)
			}
			records, err := e.loadSessions()
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(records[0].Next(), tc.next) || records[0].HandedOff() {
				t.Errorf("record = %+v, want next %q without a hand-off", records[0], tc.next)
			}
		})
	}
}

func TestClaimKeepsDraftAutoList(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	setSessionsDir(t, e)
	wt := filepath.Join(t.TempDir(), "draft-1")
	addRecord(t, e, session.Session{Mode: "draft", Worktree: wt, Auto: []string{"plan"}})
	if err := e.claim(session.Session{Mode: "draft", Worktree: wt, WrapperPID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	records, err := e.loadSessions()
	if err != nil || len(records) != 1 || !slices.Equal(records[0].Auto, []string{"plan"}) || records[0].WrapperPID != os.Getpid() {
		t.Errorf("records = %+v, %v, want the claimed draft record with auto [plan]", records, err)
	}
}

// TestSessionClosesInsideItsMultiplexerSession runs a plan session's wrapper
// in a real multiplexer session on the default server, as launch starts it,
// with a Claude Code that exits at once. A program that holds the worktree
// keeps it, and the wrapper's output names the program.
func TestSessionClosesInsideItsMultiplexerSession(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is missing")
	}
	bin := copyTestBinary(t, paneProgram)
	environ, err := json.Marshal(runner.OutsideSession())
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(filepath.Dir(bin), paneEnvFile), string(environ))
	for _, held := range []bool{false, true} {
		t.Run(fmt.Sprintf("held %v", held), func(t *testing.T) {
			dir := newStartRepo(t)
			e := stubbedEnv(dir, t.TempDir())
			top, err := e.git.Root(dir)
			if err != nil {
				t.Fatal(err)
			}
			root := filepath.FromSlash(top)
			s := opening{Session: session.New(root, 14, "plan")}
			wt := s.Worktree
			mustGit(t, dir, "worktree", "add", "-q", "--detach", wt, "origin/main")
			holder, release := 0, func() {}
			if held {
				holder, release = holdFolder(t, wt)
			}
			m := runner.Multiplexer{Fields: session.OptionNames()}
			taken, err := m.List("")
			if err != nil {
				t.Fatal(err)
			}
			argv := sessionArgs(root, bin, s)
			argv[slices.Index(argv, "--")+1] = bin
			spec := runner.Spec{
				Name:    runner.SessionName(root, "14", taken),
				Dir:     filepath.Dir(root),
				Argv:    argv,
				Options: session.Session{Issue: 14, Mode: "plan", Worktree: wt, Started: time.Now()}.Options(),
			}
			spec.Options[runner.RootOption] = root
			if err := m.Start(spec); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = m.Kill(spec.Name) })
			var info *runner.Info
			for deadline := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
				infos, err := m.List("")
				if err != nil {
					t.Fatal(err)
				}
				i := slices.IndexFunc(infos, func(i runner.Info) bool { return i.Name == spec.Name })
				if i < 0 || infos[i].Dead {
					if i >= 0 {
						info = &infos[i]
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s still runs after a minute", spec.Name)
				}
			}
			worktrees, err := e.git.AllWorktreePaths(dir)
			if err != nil {
				t.Fatal(err)
			}
			pane := func() string {
				out, err := exec.Command("tmux", "capture-pane", "-p", "-J", "-t", "="+spec.Name).CombinedOutput()
				if err != nil {
					return fmt.Sprintf("tmux capture-pane: %v: %s", err, out)
				}
				return string(out)
			}
			listed := slices.ContainsFunc(worktrees, func(p string) bool { return e.samePath(filepath.FromSlash(p), wt) })
			_, statErr := os.Stat(wt)
			if !held {
				if info != nil {
					t.Errorf("session %+v, wrapper output:\n%s\nwant the session ended", info, pane())
				}
				if listed || !errors.Is(statErr, fs.ErrNotExist) {
					t.Errorf("worktree listed %v, worktree folder %v, want the worktree gone", listed, statErr)
				}
				if infos, err := m.List(root); err != nil || len(infos) != 0 {
					t.Errorf("sessions of %s = %+v, %v, want none", root, infos, err)
				}
				return
			}
			out := pane()
			want := "Permission denied"
			if runtime.GOOS == "windows" {
				want = fmt.Sprintf("(process %d)", holder)
			}
			// The pane wraps long lines, and psmux ignores -J.
			squeeze := func(s string) string { return strings.Join(strings.Fields(s), "") }
			if statErr != nil || !strings.Contains(squeeze(out), squeeze(want)) {
				t.Errorf("worktree folder %v, wrapper output:\n%s\nwant the worktree kept and %q", statErr, out, want)
			}
			release()
		})
	}
}

func TestSessionRecordsItsConversation(t *testing.T) {
	var e *env
	var wt, head string
	got, _, _ := runWrappedSession(t, []string{"--issue", "14", "--mode", "plan"}, func(env *env, dir string) {
		// The session moves env into the worktree, which it removes.
		outer := *env
		e, wt, head = &outer, dir, strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	})
	i := slices.Index(got, "--session-id")
	if i < 0 || i+1 >= len(got) {
		t.Fatalf("args = %q, want --session-id with a value", got)
	}
	conversations, err := e.loadConversations()
	want := map[int]conversation{14: {Mode: "plan", Worktree: wt, ID: got[i+1], Commit: head}}
	if err != nil || !reflect.DeepEqual(conversations, want) {
		t.Errorf("conversations = %+v, %v, want %+v", conversations, err, want)
	}
}

func TestDraftSessionRecordsNoConversation(t *testing.T) {
	var e *env
	file := filepath.Join(t.TempDir(), "draft-1.md")
	writeFile(t, file, "message")
	got, _, _ := runWrappedSession(t, []string{"--mode", "draft", "--prompt-file", file}, func(env *env, _ string) {
		outer := *env
		e = &outer
	})
	if slices.Contains(got, "--session-id") {
		t.Errorf("args = %q, want them without --session-id", got)
	}
	if conversations, err := e.loadConversations(); err != nil || len(conversations) != 0 {
		t.Errorf("conversations = %+v, %v, want none", conversations, err)
	}
}

// resumedClaudeArgs runs the wrapper that sessionArgs builds for issue 14's
// plan session, with a fake Claude Code, and returns Claude Code's
// arguments, the session's title and the issue's recorded conversations.
func resumedClaudeArgs(t *testing.T, resume string) ([]string, string, map[int]conversation) {
	t.Helper()
	e, wt := startedSession(t)
	outer := *e
	s := opening{Session: &session.Session{Issue: 14, Mode: "plan", Worktree: wt}, resume: resume}
	args := sessionArgs(e.dir, sessionSelf, s)
	i := slices.Index(args, "--")
	args[i+1] = os.Args[0]
	file := filepath.Join(t.TempDir(), "args.json")
	t.Setenv("BOT_SESSIONS_HELPER", "claude-args")
	t.Setenv("BOT_SESSIONS_ARGS", file)
	e.selfPath = func() (string, error) { return sessionSelf, nil }
	e.moveTo(wt)
	var stderr strings.Builder
	if code := e.run(args[1:], io.Discard, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	var got []string
	if err := json.Unmarshal([]byte(readFile(t, file)), &got); err != nil {
		t.Fatal(err)
	}
	conversations, err := outer.loadConversations()
	if err != nil {
		t.Fatal(err)
	}
	return got, s.title(outer.dir), conversations
}

func TestSessionResumesClaudeConversation(t *testing.T) {
	got, title, conversations := resumedClaudeArgs(t, "conv-1")
	if i := slices.Index(got, "--resume"); i < 0 || i+1 >= len(got) || got[i+1] != "conv-1" {
		t.Errorf("args = %q, want --resume conv-1", got)
	}
	if want := []string{"--remote-control=" + title, "--name", title}; !slices.Equal(got[len(got)-3:], want) {
		t.Errorf("args = %q, want them to end with %q and no prompt", got, want)
	}
	if slices.Contains(got, "--session-id") {
		t.Errorf("args = %q, want them without --session-id", got)
	}
	if c := conversations[14]; c.ID != "conv-1" {
		t.Errorf("conversation = %+v, want conv-1", c)
	}

	got, title, _ = resumedClaudeArgs(t, "")
	if want := []string{"--remote-control=" + title, "--name", title, "plan 14"}; slices.Contains(got, "--resume") || !slices.Equal(got[len(got)-4:], want) {
		t.Errorf("args of a new session = %q, want them without --resume and ending with %q", got, want)
	}
}

func TestCodexSessionResumesThread(t *testing.T) {
	installCodexHelper(t)
	e, wt := startedSession(t)
	outer := *e
	s := opening{Session: &session.Session{Agent: "codex", Mode: "plan", Issue: 14, Worktree: wt}, resume: "thread-9"}
	file := filepath.Join(t.TempDir(), "args")
	t.Setenv("BOT_SESSIONS_HELPER", "codex-args")
	t.Setenv("BOT_SESSIONS_ARGS", file)
	args := sessionArgs(e.dir, sessionSelf, s, "--model", "test")
	e.moveTo(wt)
	var stderr strings.Builder
	if code := e.run(args[1:], io.Discard, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	var got []string
	if err := json.Unmarshal([]byte(readFile(t, file)), &got); err != nil || len(got) < 4 || !slices.Equal(got[:4], []string{"resume", "thread-9", "--remote", "unix://"}) {
		t.Fatalf("args %q, %v, want resume thread-9 --remote unix:// first", got, err)
	}
	var methods []string
	for _, c := range codexCalls(t, file) {
		methods = append(methods, c.Method)
		if c.Method != "thread/resume" {
			continue
		}
		var params struct {
			ThreadID string
			Cwd      string
			Config   map[string]any
		}
		if err := json.Unmarshal(c.Params, &params); err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(params.Config)
		if params.ThreadID != "thread-9" || !e.samePath(params.Cwd, wt) || params.Config["model"] != "test" || !strings.Contains(string(data), `"tool":"rules"`) || !strings.Contains(string(data), "bot_sessions_") {
			t.Errorf("thread/resume %s, want thread-9 in %s with the session's model, hooks and MCP server", c.Params, wt)
		}
	}
	if want := []string{"initialize", "initialized", "thread/resume", "thread/unsubscribe"}; !slices.Equal(methods, want) {
		t.Errorf("calls %q, want %q", methods, want)
	}
	if c, err := outer.loadConversations(); err != nil || c[14].ID != "thread-9" {
		t.Errorf("conversations = %+v, %v, want thread-9 for #14", c, err)
	}
}
