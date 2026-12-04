package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runCheckCode(t *testing.T) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run([]string{"check"}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// editAgents replaces old with new in AGENTS.md exactly once.
func editAgents(t *testing.T, dir, old, new string) {
	t.Helper()
	path := filepath.Join(dir, agentsFile)
	text := readFile(t, path)
	if strings.Count(text, old) != 1 {
		t.Fatalf("AGENTS.md has %d copies of %q", strings.Count(text, old), old)
	}
	writeFile(t, path, strings.Replace(text, old, new, 1))
}

func TestCheckAfterInit(t *testing.T) {
	newRepo(t)
	runInitOK(t)
	code, stdout, stderr := runCheckCode(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	assertGolden(t, "check-ok", stdout)
}

func TestCheckRulesDiffer(t *testing.T) {
	dir := newRepo(t)
	runInitOK(t)
	editAgents(t, dir, "version=dev", "version=v0.9.0")
	editAgents(t, dir, "- Be concise.", "- Be brief.")
	code, stdout, stderr := runCheckCode(t)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	assertGolden(t, "check-rules-differ", stderr)
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
}

func TestCheckIgnoresMarkerVersion(t *testing.T) {
	dir := newRepo(t)
	runInitOK(t)
	editAgents(t, dir, "version=dev", "version=v0.9.0")
	if code, _, stderr := runCheckCode(t); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
}

func TestCheckCRLFAgents(t *testing.T) {
	dir := newRepo(t)
	runInitOK(t)
	path := filepath.Join(dir, agentsFile)
	writeFile(t, path, strings.ReplaceAll(readFile(t, path), "\n", "\r\n"))
	if code, _, stderr := runCheckCode(t); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
}

func TestCheckMissingSetup(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, dir string)
		want  string
	}{
		{"no config", func(t *testing.T, dir string) {
			os.Remove(filepath.Join(dir, configFile))
		}, "bot-sessions check: .bot-sessions.json is missing; run bot-sessions init\n"},
		{"no AGENTS.md", func(t *testing.T, dir string) {
			os.Remove(filepath.Join(dir, agentsFile))
		}, "bot-sessions check: AGENTS.md is missing; run bot-sessions init\n"},
		{"no markers", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, agentsFile), existingAgents)
		}, "bot-sessions check: AGENTS.md has no bot-sessions rules block; run bot-sessions init\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := newRepo(t)
			runInitOK(t)
			tt.setup(t, dir)
			code, _, stderr := runCheckCode(t)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1", code)
			}
			if stderr != tt.want {
				t.Errorf("stderr = %q, want %q", stderr, tt.want)
			}
		})
	}
}

func TestCheckRejectsArguments(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"check", "extra"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if got, want := stderr.String(), "bot-sessions check: unexpected argument \"extra\"\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}
