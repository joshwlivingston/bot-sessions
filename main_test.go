package main

import (
	"bytes"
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
