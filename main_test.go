package main

import (
	"bytes"
	"io"
	"os"
	"testing"
)

func TestRunWithoutArgsPrintsUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(nil, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	assertGolden(t, "usage", stdout.String())
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty", stderr.String())
	}
}

func TestRunHelp(t *testing.T) {
	for _, flag := range []string{"-h", "-help", "--help"} {
		var stdout, stderr bytes.Buffer
		if code := run([]string{flag}, &stdout, &stderr); code != 0 {
			t.Fatalf("%s: exit code = %d, want 0", flag, code)
		}
		assertGolden(t, "usage", stdout.String())
		if stderr.Len() != 0 {
			t.Errorf("%s: stderr = %q, want empty", flag, stderr.String())
		}
	}
}

func TestRunUnknownCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"x"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	assertGolden(t, "unknown-command", stderr.String())
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty", stdout.String())
	}
}

func TestRunVersion(t *testing.T) {
	old := version
	version = "v1.2.3"
	t.Cleanup(func() { version = old })
	for _, flag := range []string{"--version", "-version"} {
		var stdout, stderr bytes.Buffer
		if code := run([]string{flag}, &stdout, &stderr); code != 0 {
			t.Fatalf("%s: exit code = %d, want 0", flag, code)
		}
		if got := stdout.String(); got != "v1.2.3\n" {
			t.Errorf("%s: stdout = %q, want %q", flag, got, "v1.2.3\n")
		}
		if stderr.Len() != 0 {
			t.Errorf("%s: stderr = %q, want empty", flag, stderr.String())
		}
	}
}

// failingReader fails the test that reads it.
type failingReader struct{ t *testing.T }

func (r failingReader) Read([]byte) (int, error) {
	r.t.Error("the command read standard input")
	return 0, io.EOF
}

func TestCommandHelp(t *testing.T) {
	// Starting any program fails, and nothing may change in the folder.
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)
	old := stdin
	t.Cleanup(func() { stdin = old })
	stdin = failingReader{t}
	for _, c := range commands {
		if c.usage == "" {
			t.Errorf("%s: usage is empty", c.name)
		}
		for _, flag := range []string{"-h", "--help"} {
			var stdout, stderr bytes.Buffer
			if code := run([]string{c.name, flag}, &stdout, &stderr); code != 0 {
				t.Errorf("%s %s: exit code = %d, want 0", c.name, flag, code)
			}
			assertGolden(t, "help-"+c.name, stdout.String())
			if stderr.Len() != 0 {
				t.Errorf("%s %s: stderr = %q, want empty", c.name, flag, stderr.String())
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("the folder holds %d entries after help, want none", len(entries))
	}
}

func TestHelpAfterFlag(t *testing.T) {
	for _, args := range [][]string{{"status", "-md", "-h"}, {"issue", "-title", "x", "-h"}} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 0 {
			t.Fatalf("%v: exit code = %d, want 0", args, code)
		}
		assertGolden(t, "help-"+args[0], stdout.String())
		if stderr.Len() != 0 {
			t.Errorf("%v: stderr = %q, want empty", args, stderr.String())
		}
	}
}

func TestUnknownFlagPrintsUsageToStderr(t *testing.T) {
	for _, name := range []string{"status", "issue"} {
		var stdout, stderr bytes.Buffer
		if code := run([]string{name, "-x"}, &stdout, &stderr); code != 2 {
			t.Fatalf("%s: exit code = %d, want 2", name, code)
		}
		assertGolden(t, name+"-unknown-flag", stderr.String())
		if stdout.Len() != 0 {
			t.Errorf("%s: stdout = %q, want empty", name, stdout.String())
		}
	}
}
