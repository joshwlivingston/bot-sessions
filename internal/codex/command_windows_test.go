package codex

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestMain lets tests run the test binary as a fake node.exe when
// CODEX_TEST_HELPER is 1. The fake writes its arguments as JSON to the file
// that CODEX_TEST_ARGS names, or as one line to stdout when the variable is
// unset.
func TestMain(m *testing.M) {
	if os.Getenv("CODEX_TEST_HELPER") == "1" {
		if file := os.Getenv("CODEX_TEST_ARGS"); file != "" {
			data, _ := json.Marshal(os.Args[1:])
			_ = os.WriteFile(file, data, 0o644)
		} else {
			_ = json.NewEncoder(os.Stdout).Encode(os.Args[1:])
		}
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

// npmNode makes the npm layout of npmLayout with the shim's codex.js and
// the test binary as node.exe, beside the shim or in a later PATH folder.
// It returns the path to codex.js.
func npmNode(t *testing.T, beside bool) string {
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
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
	return script
}

// fakeNodeArgs makes the fake node.exe in later child processes write its
// arguments to a file, and returns a function that reads them.
func fakeNodeArgs(t *testing.T) func() []string {
	file := filepath.Join(t.TempDir(), "args.json")
	t.Setenv("CODEX_TEST_HELPER", "1")
	t.Setenv("CODEX_TEST_ARGS", file)
	return func() []string {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("node.exe left its arguments unwritten: %v", err)
		}
		var got []string
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("reading %q: %v", data, err)
		}
		return got
	}
}

func TestAppServerSkipsCmd(t *testing.T) {
	script := npmNode(t, true)
	args := fakeNodeArgs(t)
	err := withAppServer(t.TempDir(), []string{"-c", "x=1"}, func(*appServer) error { return nil })
	if err == nil {
		t.Error("withAppServer succeeded with a node.exe that exits at once")
	}
	if want := []string{script, "-c", "x=1", "app-server", "--listen", "stdio://"}; !slices.Equal(args(), want) {
		t.Errorf("node.exe received %q, want %q", args(), want)
	}
}

func TestProbeSkipsCmd(t *testing.T) {
	script := npmNode(t, true)
	args := fakeNodeArgs(t)
	dir := t.TempDir()
	if err := probe(dir, nil, nil, "check", []string{dir}, "config.toml", nil); err != nil {
		t.Fatalf("probe = %v", err)
	}
	got := args()
	want := []string{script, "sandbox", "-P", "check", "-C", dir, "--include-managed-config", "--", "powershell.exe"}
	if len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Errorf("node.exe received %q, want it to start with %q", got, want)
	}
}

func TestCommandPassesEveryLine(t *testing.T) {
	for _, beside := range []bool{true, false} {
		t.Run(fmt.Sprintf("node.exe beside the shim %v", beside), func(t *testing.T) {
			script := npmNode(t, beside)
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
