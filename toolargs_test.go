package main

import (
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func TestMixedAgentCheck(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newStartRepo(t))
	fakeStart(t, e, "windows")
	e.lookPath = missingTool("claude", "codex")
	e.keepAgent = true
	records := []session.Session{{Mode: "build", Issue: 14, Agent: "codex"}}
	err := e.resolveAgents(records, []int{12, 14}, "build")
	if err == nil || !strings.Contains(err.Error(), "claude is not installed") || !strings.Contains(err.Error(), "irm https://chatgpt.com/codex/install.ps1") {
		t.Fatalf("mixed selection: %v", err)
	}
	e.agent = "codex"
	e.lookPath = missingTool("claude")
	if err := e.resolveAgents(records, []int{12, 14}, "build"); err != nil {
		t.Fatal(err)
	}
}
