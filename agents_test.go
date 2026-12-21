package main

import (
	"testing"
)

func TestAgentNamed(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, tc := range []struct{ name, want string }{
		{"codex", "codex"},
		{"claude", "claude"},
		{"", "claude"},
	} {
		a, err := e.agentNamed(tc.name)
		if err != nil || a.Name() != tc.want {
			t.Errorf("agentNamed(%q) = %v, %v, want %s", tc.name, a, err, tc.want)
		}
	}
	if a, err := e.agentNamed("other"); a != nil || err == nil || err.Error() != `unknown provider "other"; choose claude or codex` {
		t.Errorf("agentNamed(other) = %v, %v, want the unknown provider error", a, err)
	}
	if err := validateAgent(""); err == nil || err.Error() != `unknown provider ""; choose claude or codex` {
		t.Errorf("validateAgent(\"\") = %v, want the unknown provider error", err)
	}
}

func TestAgentFor(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, tc := range []struct{ program, want string }{
		{"codex", "codex"},
		{`C:\tools\Codex.exe`, "codex"},
		{"/usr/bin/claude", "claude"},
		{"claude.exe", "claude"},
		{"fake-claude", "claude"},
	} {
		if got := e.agentFor(tc.program).Name(); got != tc.want {
			t.Errorf("agentFor(%q) = %s, want %s", tc.program, got, tc.want)
		}
		if got := agentName(tc.program); got != tc.want {
			t.Errorf("agentName(%q) = %s, want %s", tc.program, got, tc.want)
		}
	}
}

func TestRecordAgent(t *testing.T) {
	t.Parallel()
	if got := recordAgent("claude"); got != "" {
		t.Errorf("recordAgent(claude) = %q, want \"\"", got)
	}
	if got := recordAgent("codex"); got != "codex" {
		t.Errorf("recordAgent(codex) = %q, want codex", got)
	}
	if got := recordedAgent(""); got != "claude" {
		t.Errorf("recordedAgent(\"\") = %q, want claude", got)
	}
}
