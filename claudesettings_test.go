package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const settingsCreated = "created .claude/settings.json with the bot-sessions hooks\n"

func TestInitWritesClaudeSettings(t *testing.T) {
	dir := newRepo(t)
	if out := runInitOK(t); !strings.Contains(out, "created .claude/settings.json\n") {
		t.Errorf("output = %q", out)
	}
	assertGolden(t, "claude-settings.json", readFile(t, filepath.Join(dir, ".claude", "settings.json")))
}

const userSettings = `{
	"model": "opus",
	"permissions": {"allow": ["Bash(gh *)"], "ask": ["Bash(rm *)", "Bash(gh pr merge *)"]},
	"hooks": {
		"PreToolUse": [
			{"matcher": "Bash", "hooks": [{"type": "command", "command": "my-hook"}]},
			{"matcher": "Bash", "hooks": [{"type": "command", "command": "\"/old/bin/bot-sessions\" guard"}]}
		],
		"Stop": [{"hooks": [{"type": "command", "command": "notify"}]}]
	}
}
`

func TestInitMergesClaudeSettings(t *testing.T) {
	dir := newRepo(t)
	path := settingsPath(t, dir)
	writeFile(t, path, userSettings)
	if out := runInitOK(t); !strings.Contains(out, "added the bot-sessions hooks to .claude/settings.json\n") {
		t.Errorf("output = %q", out)
	}
	var got struct {
		Model       string
		Permissions struct{ Allow, Ask []string }
		Hooks       map[string][]struct {
			Matcher string
			Hooks   []struct{ Command, If string }
		}
	}
	if err := json.Unmarshal([]byte(readFile(t, path)), &got); err != nil {
		t.Fatal(err)
	}
	if got.Model != "opus" || !slices.Equal(got.Permissions.Allow, []string{"Bash(gh *)"}) {
		t.Errorf("model = %q, allow = %q; want them kept", got.Model, got.Permissions.Allow)
	}
	if want := []string{"Bash(rm *)", "Bash(gh pr merge *)"}; !slices.Equal(got.Permissions.Ask, want) {
		t.Errorf("ask = %q, want the user's rules %q unchanged", got.Permissions.Ask, want)
	}
	var commands []string
	for _, g := range got.Hooks["PreToolUse"] {
		for _, h := range g.Hooks {
			commands = append(commands, h.Command)
		}
	}
	want := []string{"my-hook", repoGuardCommand}
	if !slices.Equal(commands, want) {
		t.Errorf("PreToolUse commands = %q, want %q", commands, want)
	}
	if len(got.Hooks["Stop"]) != 1 || len(got.Hooks["PreSkillShellCommand"]) != 1 {
		t.Errorf("hooks = %+v, want Stop kept and PreSkillShellCommand added", got.Hooks)
	}

	before := readFile(t, path)
	if out := runInitOK(t); out != "already adopted; nothing changed\n" {
		t.Errorf("second init output = %q", out)
	}
	if after := readFile(t, path); after != before {
		t.Errorf("second init rewrote the file")
	}
}

func TestSyncUpdatesStaleClaudeSettings(t *testing.T) {
	dir := newRepo(t)
	runInitOK(t)
	path := filepath.Join(dir, ".claude", "settings.json")
	writeFile(t, path, userSettings)
	code, out, errOut := runSyncCmd(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, errOut)
	}
	if !strings.HasSuffix(out, "updated the bot-sessions hooks in .claude/settings.json\n") {
		t.Errorf("output = %q", out)
	}
	if got := readFile(t, path); strings.Contains(got, "/old/bin/bot-sessions") || !strings.Contains(got, "bot-sessions guard") {
		t.Errorf("settings kept the stale hook or lack the current one:\n%s", got)
	}
	if _, out, _ := runSyncCmd(t); strings.Contains(out, "settings.json") {
		t.Errorf("second sync output = %q, want the settings left alone", out)
	}
}

func runInitCode(t *testing.T) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run([]string{"init"}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestInvalidClaudeSettingsStayUnchanged(t *testing.T) {
	dir := newRepo(t)
	path := settingsPath(t, dir)
	for _, text := range []string{`{"permissions": `, `{"hooks": []}`, `null`} {
		writeFile(t, path, text)
		code, _, errOut := runInitCode(t)
		if code != 1 || !strings.Contains(errOut, ".claude/settings.json") {
			t.Errorf("%s: exit code = %d, stderr = %q; want 1 and an error naming the file", text, code, errOut)
		}
		if got := readFile(t, path); got != text {
			t.Errorf("%s: file = %q, want it unchanged", text, got)
		}
	}
}

func settingsPath(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, ".claude", "settings.json")
}

func TestMergeClaudeSettingsReplacesRulesHooks(t *testing.T) {
	old := `{"hooks": {"SessionStart": [
		{"hooks": [{"type": "command", "command": "load-env"}]},
		{"hooks": [{"type": "command", "command": "bot-sessions rules 4"}, {"type": "command", "command": "bot-sessions rules 1"}]}
	]}}`
	data, changed, err := mergeClaudeSettings([]byte(old))
	if err != nil || !changed {
		t.Fatalf("changed = %v, err = %v", changed, err)
	}
	var got struct {
		Hooks map[string][]struct{ Hooks []struct{ Command string } }
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	var commands []string
	for _, g := range got.Hooks["SessionStart"] {
		for _, h := range g.Hooks {
			commands = append(commands, h.Command)
		}
	}
	want := []string{"load-env", repoRulesCommand(1), repoRulesCommand(2), repoRulesCommand(3)}
	if !slices.Equal(commands, want) {
		t.Errorf("SessionStart commands = %q, want %q", commands, want)
	}
}
