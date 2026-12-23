package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// defaultsRepo returns an env with an account defaults file, a main worktree
// root, and the repository's and the account's files holding repo and
// account. An empty text leaves its file out.
func defaultsRepo(t *testing.T, repo, account string) (e *env, root string) {
	t.Helper()
	// sessionChoice reads the repository's file from the main worktree.
	root = newRepo(t)
	user := filepath.Join(t.TempDir(), "bot-sessions", "defaults.json")
	e = testEnv(t, root)
	e.userDefaultsFile = func() (string, error) { return user, nil }
	for path, text := range map[string]string{repoDefaultsFile(root): repo, user: account} {
		if text != "" {
			writeDefaultsFile(t, path, text)
		}
	}
	return e, root
}

// writeDefaultsFile writes text to the defaults file at path, with its
// folder.
func writeDefaultsFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, text)
}

func TestStepDefault(t *testing.T) {
	t.Parallel()
	e, root := defaultsRepo(t,
		`{"build": {"agent": "codex", "model": "gpt-5", "effort": "high"}}`,
		`{"build": {"agent": "claude", "model": "opus"}, "plan": {"agent": "claude", "model": "opus", "effort": "medium"}}`)
	for _, tc := range []struct {
		name string
		want choice
	}{
		{"build", choice{"codex", "gpt-5", "high"}},
		{"plan", choice{"claude", "opus", "medium"}},
		{"review", choice{Agent: "claude"}},
	} {
		got, err := e.stepDefault(root, tc.name)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("stepDefault(%q) = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestStepDefaultFileError(t *testing.T) {
	t.Parallel()
	e, root := defaultsRepo(t, `{"build": {"agent": "aider"}}`, "")
	_, err := e.stepDefault(root, "plan")
	if err == nil || !strings.Contains(err.Error(), repoDefaultsFile(root)) || !strings.Contains(err.Error(), `unknown agent "aider"`) {
		t.Errorf("stepDefault error = %v, want the file and the unknown agent", err)
	}
}

func TestParseDefaults(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, text, want string
	}{
		{"step", `{"deploy": {"agent": "claude"}}`, `f.json:
  unknown step or reviewer "deploy"; use one of draft, plan, build, review, setup, release, commit-review, diff-review, pr-review`},
		{"agent", `{"build": {"agent": "aider"}}`, `f.json:
  build: unknown agent "aider"; choose claude or codex`},
		{"effort", `{"build": {"agent": "codex", "effort": "turbo"}, "plan": {"agent": "claude", "effort": "ultra"}}`, `f.json:
  build: unknown effort "turbo" for codex; use one of low, medium, high, xhigh, max, ultra
  plan: unknown effort "ultra" for claude; use one of low, medium, high, xhigh, max`},
		{"commit review", `{"commit-review": {"agent": "codex"}}`, `f.json:
  roborev holds commit-review's default; run bot-sessions defaults set commit-review`},
	} {
		_, err := parseDefaults("f.json", []byte(tc.text))
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: parseDefaults error = %v, want %s", tc.name, err, tc.want)
		}
	}
	got, err := parseDefaults("f.json", []byte(`{"diff-review": {"model": "sonnet", "effort": "low"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := (choice{"claude", "sonnet", "low"}); got["diff-review"] != want {
		t.Errorf("parseDefaults = %+v, want diff-review %+v", got, want)
	}
}

func TestWriteDefault(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "new", "defaults.json")
	if err := writeDefault(path, "plan", choice{Model: "opus"}); err != nil {
		t.Fatal(err)
	}
	if err := writeDefault(path, "build", choice{"codex", "gpt-5", "high"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "build": {
    "agent": "codex",
    "model": "gpt-5",
    "effort": "high"
  },
  "plan": {
    "agent": "claude",
    "model": "opus"
  }
}
`
	if string(data) != want {
		t.Errorf("file = %s, want %s", data, want)
	}
}

func TestWriteDefaultReplacesBadEntry(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "defaults.json")
	writeFile(t, path, `{"build": {"agent": "aider"}}`)
	if err := writeDefault(path, "build", choice{Agent: "codex"}); err != nil {
		t.Fatal(err)
	}
	got, err := readDefaults(path)
	if err != nil {
		t.Fatal(err)
	}
	if got["build"] != (choice{Agent: "codex"}) {
		t.Errorf("build = %+v, want codex", got["build"])
	}
}

func TestWriteDefaultRefusesBadEntry(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "defaults.json")
	err := writeDefault(path, "build", choice{Agent: "claude", Effort: "ultra"})
	if err == nil || err.Error() != `build: unknown effort "ultra" for claude; use one of low, medium, high, xhigh, max` {
		t.Errorf("writeDefault error = %v, want the unknown effort", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file exists after a refused write: %v", err)
	}
}

// stubRoborevConfig makes roborev config get print values[key], and returns
// each roborev command line that runs.
func stubRoborevConfig(e *env, values map[string]string) *[][]string {
	var calls [][]string
	e.roborev.Command = func(_ context.Context, _ string, args ...string) *exec.Cmd {
		calls = append(calls, args)
		if len(args) == 3 && args[0] == "config" && args[1] == "get" {
			return helperCommand("stdout", values[args[2]])
		}
		return helperCommand("stdout")
	}
	return &calls
}

func runDefaultsCode(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"defaults"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestDefaultsPrints(t *testing.T) {
	t.Parallel()
	e, _ := defaultsRepo(t,
		`{"build": {"agent": "codex", "model": "gpt-5", "effort": "high"}, "diff-review": {"agent": "codex"}}`,
		`{"build": {"agent": "claude", "model": "opus"}, "plan": {"agent": "claude", "model": "opus", "effort": "medium"}}`)
	stubRoborevConfig(e, map[string]string{"default_agent": "claude-code", "review_reasoning": "high"})
	code, stdout, stderr := runDefaultsCode(e)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	assertGolden(t, "defaults", stdout)
}

func TestDefaultsSet(t *testing.T) {
	t.Parallel()
	e, root := defaultsRepo(t, "", "")
	for _, args := range [][]string{
		{"set", "build", "--agent", "codex", "--model", "gpt-5", "--effort", "high"},
		{"set", "plan", "--account", "--model", "opus", "--effort", "medium"},
	} {
		if code, _, stderr := runDefaultsCode(e, args...); code != 0 {
			t.Fatalf("%q: exit code = %d, stderr:\n%s", args, code, stderr)
		}
	}
	for name, want := range map[string]choice{"build": {"codex", "gpt-5", "high"}, "plan": {"claude", "opus", "medium"}} {
		if got, err := e.stepDefault(root, name); err != nil || got != want {
			t.Errorf("%s = %+v, %v, want %+v", name, got, err, want)
		}
	}
	account, _ := e.userDefaultsFile()
	if entries, err := readDefaults(account); err != nil || len(entries) != 1 {
		t.Errorf("account file = %+v, %v, want plan alone", entries, err)
	}
	code, _, stderr := runDefaultsCode(e, "set", "build", "--effort", "ultra")
	if want := "bot-sessions defaults set: build: unknown effort \"ultra\" for claude; use one of low, medium, high, xhigh, max\n"; code != 1 || stderr != want {
		t.Errorf("exit code = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
}

func TestDefaultsSetCommitReview(t *testing.T) {
	t.Parallel()
	set := func(scope string) [][]string {
		return [][]string{
			{"config", "set", "review_agent", "codex", scope},
			{"config", "set", "review_model", "gpt-5", scope},
			{"config", "set", "review_reasoning", "high", scope},
		}
	}
	args := []string{"set", "commit-review", "--agent", "codex", "--model", "gpt-5", "--effort", "high"}
	for _, tc := range []struct {
		name     string
		terminal bool
		input    string
		extra    []string
		code     int
		want     [][]string
		wantErr  string
	}{
		{"yes", true, "y\n", nil, 0, set("--local"), ""},
		{"no", true, "n\n", nil, 0, nil, ""},
		{"account with --yes", false, "", []string{"--account", "--yes"}, 0, set("--global"), ""},
		{"no terminal", false, "", nil, 1, nil, "bot-sessions defaults set: the question needs a terminal; run it again with --yes\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, root := defaultsRepo(t, "", "")
			calls := stubRoborevConfig(e, nil)
			e.stdinIsTerminal = func() bool { return tc.terminal }
			e.stdin = strings.NewReader(tc.input)
			code, stdout, stderr := runDefaultsCode(e, append(args, tc.extra...)...)
			if code != tc.code || stderr != tc.wantErr || !slices.EqualFunc(*calls, tc.want, slices.Equal) {
				t.Errorf("exit code = %d, roborev = %q, stderr = %q, want %d, %q and %q", code, *calls, stderr, tc.code, tc.want, tc.wantErr)
			}
			file := filepath.Join(root, ".roborev.toml")
			if slices.Contains(tc.extra, "--account") {
				file = filepath.Join(".roborev", "config.toml")
			}
			if !strings.Contains(stdout, "roborev config set review_agent codex") || !strings.Contains(stdout, file) {
				t.Errorf("stdout = %q, want the roborev commands and %s", stdout, file)
			}
		})
	}
}

func TestDefaultsPrintsWithoutRoborevSettings(t *testing.T) {
	t.Parallel()
	e, _ := defaultsRepo(t, "", "")
	stubRoborevConfig(e, nil)
	code, stdout, stderr := runDefaultsCode(e)
	if want := "commit-review roborev's default agent\n"; code != 0 || !strings.Contains(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, want)
	}
	e.roborev.Command = func(context.Context, string, ...string) *exec.Cmd {
		return helperCommand("stderr", "daemon is not running")
	}
	code, stdout, stderr = runDefaultsCode(e)
	if stderr != "" {
		t.Errorf("stderr = %q, want the error on the commit-review line alone", stderr)
	}
	if code != 1 || !strings.Contains(stdout, "commit-review unknown: roborev config get review_agent") || !strings.HasSuffix(stdout, "pr-review     claude\n") {
		t.Errorf("exit code = %d, stdout = %q, want 1, the error on the commit-review line and every other line", code, stdout)
	}
}
