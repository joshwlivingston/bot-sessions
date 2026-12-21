package codex

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestMain lets tests run the test binary as a fake node.exe, which prints
// its arguments as one JSON line when CODEX_TEST_HELPER is 1.
func TestMain(m *testing.M) {
	if os.Getenv("CODEX_TEST_HELPER") == "1" {
		_ = json.NewEncoder(os.Stdout).Encode(os.Args[1:])
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// npmLayout makes a folder that holds an empty codex.cmd, and puts the
// folder alone on PATH.
func npmLayout(t *testing.T) string {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "codex.cmd"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return dir
}

func TestCommandPassesEveryLine(t *testing.T) {
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, beside := range []bool{true, false} {
		t.Run(fmt.Sprintf("node.exe beside the shim %v", beside), func(t *testing.T) {
			dir := npmLayout(t)
			script := filepath.Join(dir, "node_modules", "@openai", "codex", "bin", "codex.js")
			if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(script, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			nodeDir := dir
			if !beside {
				nodeDir = t.TempDir()
				t.Setenv("PATH", dir+string(os.PathListSeparator)+nodeDir)
			}
			if err := os.WriteFile(filepath.Join(nodeDir, "node.exe"), self, 0o755); err != nil {
				t.Fatal(err)
			}
			prompt := "draft an issue\n\nMessage:\n\nline one\nline two"
			cmd := Codex{}.Command([]string{"codex", "-c", "x=1", prompt})
			cmd.Env = append(os.Environ(), "CODEX_TEST_HELPER=1")
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("running %v: %v", cmd.Args, err)
			}
			var got []string
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatalf("reading %q: %v", out, err)
			}
			if want := []string{script, "-c", "x=1", prompt}; !slices.Equal(got, want) {
				t.Errorf("node.exe received %q, want %q", got, want)
			}
		})
	}
}

func TestCommandRefusesAMultiLinePromptThroughAnUnknownShim(t *testing.T) {
	dir := npmLayout(t)
	shim := filepath.Join(dir, "codex.cmd")
	_, statErr := os.Stat(filepath.Join(dir, "node_modules", "@openai", "codex", "bin", "codex.js"))
	err := Codex{}.Command([]string{"codex", "line one\nline two"}).Start()
	want := fmt.Sprintf("%s runs through cmd.exe, which would cut the first prompt at its first newline: %v", shim, statErr)
	if err == nil || err.Error() != want {
		t.Errorf("Start = %v, want %q", err, want)
	}
	cmd := Codex{}.Command([]string{"codex", "line one"})
	if cmd.Path != shim || cmd.Err != nil {
		t.Errorf("Command for a one-line prompt = %q, %v, want %q without an error", cmd.Path, cmd.Err, shim)
	}
}
