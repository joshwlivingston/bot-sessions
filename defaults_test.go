package main

import (
	"os"
	"path/filepath"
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
