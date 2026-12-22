package claude

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/hookfile"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func TestArgs(t *testing.T) {
	t.Parallel()
	if got, want := (Claude{}).Args("bot-sessions #9", "execute 9", nil), []string{"claude", "--remote-control=bot-sessions #9", "--name", "bot-sessions #9", "execute 9"}; !slices.Equal(got, want) {
		t.Errorf("Args with a prompt = %q, want %q", got, want)
	}
	if got, want := (Claude{}).Args("x", "", nil), []string{"claude", "--remote-control=x", "--name", "x"}; !slices.Equal(got, want) {
		t.Errorf("Args without a prompt = %q, want %q", got, want)
	}
	if got, want := (Claude{}).Args("x", "plan 1", []string{"--model", "opus"}), []string{"claude", "--model", "opus", "--remote-control=x", "--name", "x", "plan 1"}; !slices.Equal(got, want) {
		t.Errorf("Args with extra flags = %q, want %q", got, want)
	}
	if got, want := (Claude{}).Args("", "set up", []string{"--model", "opus"}), []string{"claude", "--model", "opus", "set up"}; !slices.Equal(got, want) {
		t.Errorf("Args without a name = %q, want %q", got, want)
	}
}

func TestProjectsDir(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.FromSlash("/cfg"))
	if got, want := ProjectsDir(), filepath.FromSlash("/cfg/projects"); got != want {
		t.Errorf("ProjectsDir with CLAUDE_CONFIG_DIR = %q, want %q", got, want)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	if got, want := ProjectsDir(), filepath.Join(home, ".claude", "projects"); got != want {
		t.Errorf("ProjectsDir = %q, want %q", got, want)
	}
}

func TestProjectSlug(t *testing.T) {
	t.Parallel()
	for dir, want := range map[string]string{
		`C:\projects\bot-sessions`: "C--projects-bot-sessions",
		"/home/me/app.v2":          "-home-me-app-v2",
		"/home/me/café":            "-home-me-caf-",
	} {
		if got := ProjectSlug(dir); got != want {
			t.Errorf("ProjectSlug(%q) = %q, want %q", dir, got, want)
		}
	}
}

func TestWithSettings(t *testing.T) {
	t.Parallel()
	got := WithSettings([]string{"claude", "--name", "x"}, Hooks{Shell: "g", Start: []string{"r1", "r2"}, Stop: []string{"s1", "s2"}, Prompt: []string{"p"}})
	settings := `{"hooks":{` +
		`"PreSkillShellCommand":[{"hooks":[{"command":"g","onFailure":"block","shell":"bash","type":"command"}],"matcher":"Bash|PowerShell"}],` +
		`"PreToolUse":[{"hooks":[{"command":"g","onFailure":"block","shell":"bash","type":"command"}],"matcher":"Bash|PowerShell|Monitor"}],` +
		`"SessionStart":[{"hooks":[{"command":"r1","onFailure":"block","shell":"bash","type":"command"},{"command":"r2","onFailure":"block","shell":"bash","type":"command"}]}],` +
		`"Stop":[{"hooks":[{"command":"s1","shell":"bash","type":"command"},{"command":"s2","shell":"bash","type":"command"}]}],` +
		`"UserPromptSubmit":[{"hooks":[{"command":"p","shell":"bash","type":"command"}]}]}}`
	if want := []string{"claude", "--settings", settings, "--name", "x"}; !slices.Equal(got, want) {
		t.Errorf("WithSettings with every hook =\n%q\nwant\n%q", got, want)
	}
	argv := []string{"claude", "--name", "x"}
	if got := WithSettings(argv, Hooks{}); !slices.Equal(got, argv) {
		t.Errorf("WithSettings without hooks = %q, want %q", got, argv)
	}
}

func TestSettings(t *testing.T) {
	t.Parallel()
	launch := agent.Launch{
		Self:      "/opt/bot-sessions",
		Argv:      []string{"claude", "go"},
		Step:      session.Setup{Session: &session.Session{}},
		RuleCalls: []string{"rules writing", "rules tests"},
		RepoRules: func() map[string]bool { return map[string]bool{"rules writing": true} },
	}
	got, err := Claude{}.Settings(launch)
	if err != nil || len(got) != 8 || !slices.Equal(got[:6], []string{"claude", "--disallowedTools", "Edit", "Write", "NotebookEdit", "--settings"}) || got[7] != "go" {
		t.Fatalf("Settings in a setup session = %q, %v, want the denied tools before --settings", got, err)
	}
	program := HookProgram("/opt/bot-sessions")
	if !strings.Contains(got[6], program+" rules tests") || strings.Contains(got[6], "rules writing") || !strings.Contains(got[6], program+" approval") {
		t.Errorf("settings = %s, want the approval hook and only the rule that the repository lacks", got[6])
	}
	launch.Step = nil
	if got, err := (Claude{}).Settings(launch); err != nil || len(got) != 4 || got[1] != "--settings" {
		t.Errorf("Settings without a step = %q, %v, want only --settings added", got, err)
	}
}

func TestMergeProjectSettings(t *testing.T) {
	t.Parallel()
	owned := func(command string) bool { return strings.HasSuffix(command, " approval") }
	h := Hooks{Shell: "new approval"}
	old := `{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [
		{"type": "command", "command": "lint"},
		{"type": "command", "command": "old approval"}
	]}]}}`
	got, changed, err := MergeProjectSettings([]byte(old), h, owned)
	if err != nil || !changed {
		t.Fatalf("MergeProjectSettings = changed %v, error %v, want a change", changed, err)
	}
	approval := `{"type": "command", "command": "new approval", "onFailure": "block", "shell": "bash"}`
	want := `{"hooks": {
		"PreToolUse": [
			{"matcher": "Bash", "hooks": [{"type": "command", "command": "lint"}]},
			{"matcher": "Bash|PowerShell|Monitor", "hooks": [` + approval + `]}
		],
		"PreSkillShellCommand": [{"matcher": "Bash|PowerShell", "hooks": [` + approval + `]}]
	}}`
	if !hookfile.SameJSON(got, []byte(want)) {
		t.Errorf("settings =\n%s\nwant\n%s", got, want)
	}
	if again, changed, err := MergeProjectSettings(got, h, owned); err != nil || changed || string(again) != string(got) {
		t.Errorf("second merge = changed %v, error %v, want the file as it was", changed, err)
	}

	_, _, err = MergeProjectSettings([]byte(`{"hooks": {"PreToolUse": {}}}`), h, owned)
	if want := ".claude/settings.json: hooks.PreToolUse is map[string]interface {} instead of a list"; err == nil || err.Error() != want {
		t.Errorf("error = %v, want %q", err, want)
	}
}

func TestReadToolUse(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, input string
		want        agent.ToolUse
		wantErr     bool
	}{
		{
			name:  "tool input command",
			input: `{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": {"command": "gh pr list"}, "command": "other", "cwd": "/r"}`,
			want:  agent.ToolUse{Event: "PreToolUse", Tool: "Bash", Command: "gh pr list", HasCommand: true, Cwd: "/r", ToolInput: `{"command": "gh pr list"}`},
		},
		{
			name:  "transcript path",
			input: `{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": {"command": "gh pr list"}, "transcript_path": "/t/s.jsonl"}`,
			want:  agent.ToolUse{Event: "PreToolUse", Tool: "Bash", Command: "gh pr list", HasCommand: true, ToolInput: `{"command": "gh pr list"}`, TranscriptPath: "/t/s.jsonl"},
		},
		{
			name:  "top-level command",
			input: `{"hook_event_name": "PreSkillShellCommand", "command": "gh pr list"}`,
			want:  agent.ToolUse{Event: "PreSkillShellCommand", Command: "gh pr list", HasCommand: true, Skill: true},
		},
		{
			name:  "missing command",
			input: `{"hook_event_name": "PreToolUse", "tool_input": {"file": "x"}}`,
			want:  agent.ToolUse{Event: "PreToolUse", ToolInput: `{"file": "x"}`},
		},
		{
			name:    "bad JSON",
			input:   `{"hook_event_name": "PreSkillShellCommand", "tool_name": 1}`,
			want:    agent.ToolUse{Event: "PreSkillShellCommand", Skill: true},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		got, err := (Claude{}).ReadToolUse(strings.NewReader(tt.input))
		if got != tt.want || (err != nil) != tt.wantErr {
			t.Errorf("%s: ReadToolUse = %+v, %v, want %+v with error %v", tt.name, got, err, tt.want, tt.wantErr)
		}
	}
	if u, _ := (Claude{}).ReadToolUse(strings.NewReader(`{"hook_event_name": "PreSkillShellCommand"}`)); !u.FromSkill() {
		t.Error("FromSkill = false for PreSkillShellCommand")
	}
}

func TestWriteDecision(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	code := (Claude{}).WriteDecision(&b, agent.ToolUse{Event: "PreToolUse"}, agent.Decision{Kind: agent.Ask, Text: "a <write> & more"})
	want := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask","permissionDecisionReason":"a \u003cwrite\u003e \u0026 more"}}` + "\n"
	if code != 0 || b.String() != want {
		t.Errorf("WriteDecision = %d and wrote %q, want 0 and %q", code, b.String(), want)
	}
	b.Reset()
	if code := (Claude{}).WriteDecision(&b, agent.ToolUse{Skill: true}, agent.Decision{Kind: agent.Deny, Text: "no"}); code != BlockStatus || b.String() != "" {
		t.Errorf("WriteDecision for a skill = %d and wrote %q, want %d and nothing", code, b.String(), BlockStatus)
	}
}

func TestFirstPrompts(t *testing.T) {
	t.Parallel()
	projects := t.TempDir()
	dir := filepath.FromSlash("/repo/app")
	folder := filepath.Join(projects, ProjectSlug(dir))
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	transcript := `{"type":"user","isMeta":true,"message":{"content":"<command-name>/clear</command-name>"}}
{"type":"user","cwd":"/repo/app","message":{"content":[{"type":"image"},{"type":"text","text":" build 9 "}]}}
{"type":"user","cwd":"/repo/app","message":{"content":"later"}}
`
	if err := os.WriteFile(filepath.Join(folder, "s.jsonl"), []byte(transcript), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "notes.txt"), []byte(transcript), 0o644); err != nil {
		t.Fatal(err)
	}
	c := Claude{ProjectsDir: func() string { return projects }}
	got, ok, err := c.FirstPrompts([]string{dir})
	if want := []agent.Prompt{{Text: "build 9", Cwd: "/repo/app"}}; err != nil || !ok || !slices.Equal(got, want) {
		t.Errorf("FirstPrompts = %+v, %v, %v, want %+v", got, ok, err, want)
	}
	c.ProjectsDir = func() string { return filepath.Join(projects, "missing") }
	if got, ok, err := c.FirstPrompts([]string{dir}); got != nil || !ok || err != nil {
		t.Errorf("FirstPrompts with a missing folder = %+v, %v, %v, want none", got, ok, err)
	}
}

func TestReadTurn(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "s.jsonl")
	transcript := `{"type":"user","message":{"content":"plan 9"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"old draft"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t0","name":"Bash","input":{"command":"old command"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t0","content":"old result"}]}}
{"type":"user","message":{"content":[{"type":"text","text":"build 9"}]}}
{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"hidden"},{"type":"text","text":"Title: x"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"gh issue create"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"PreToolUse:Bash hook error: denied"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t2","name":"PowerShell","input":{"command":"ls"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":[{"type":"text","text":"a.txt"}]}]}}
{"type":"user","isMeta":true,"message":{"content":"<system-reminder>"}}
{"type":"user","isSidechain":true,"message":{"content":"subagent task"}}
{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"subagent text"}]}}
not json
{"type":"assistant","message":{"content":[{"type":"text","text":"Body: y"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t3","name":"Bash","input":{"command":"pending"}}]}}
`
	if err := os.WriteFile(path, []byte(transcript), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := (Claude{}).ReadTurn(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Title: x", "Body: y"}; !slices.Equal(got.Texts, want) {
		t.Errorf("ReadTurn Texts = %q, want %q", got.Texts, want)
	}
	want := []agent.ToolResult{{Command: "gh issue create", Text: "PreToolUse:Bash hook error: denied"}, {Command: "ls", Text: "a.txt"}}
	if !slices.Equal(got.Results, want) {
		t.Errorf("ReadTurn Results = %q, want %q", got.Results, want)
	}
	if _, err := (Claude{}).ReadTurn(filepath.Join(t.TempDir(), "missing.jsonl")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadTurn with a missing file returned error %v, want fs.ErrNotExist", err)
	}
}

func TestReadStop(t *testing.T) {
	t.Parallel()
	for input, want := range map[string]string{"": "", `{"cwd": "/r"}`: "/r"} {
		if got, err := (Claude{}).ReadStop(strings.NewReader(input)); got != want || err != nil {
			t.Errorf("(Claude{}).ReadStop(%q) = %q, %v, want %q", input, got, err, want)
		}
	}
	if _, err := (Claude{}).ReadStop(strings.NewReader(`{"cwd": `)); err == nil {
		t.Error("ReadStop with broken JSON returned no error")
	}
}

func TestReadTurnEvent(t *testing.T) {
	t.Parallel()
	input := `{"hook_event_name":"Stop","cwd":"/w","last_assistant_message":"Done.","stop_hook_active":false}`
	got, err := (Claude{}).ReadTurnEvent(strings.NewReader(input))
	if want := (agent.TurnEvent{Event: "Stop", Cwd: "/w", LastMessage: "Done.", Ends: true}); got != want || err != nil {
		t.Errorf("ReadTurnEvent = %+v, %v, want %+v", got, err, want)
	}
	if _, err := (Claude{}).ReadTurnEvent(strings.NewReader(`{"cwd": `)); err == nil {
		t.Error("ReadTurnEvent with broken JSON returned no error")
	}
}

func TestTurnEventKind(t *testing.T) {
	t.Parallel()
	for event, want := range map[string][2]bool{"Stop": {true, false}, "UserPromptSubmit": {false, true}} {
		ev, err := (Claude{}).ReadTurnEvent(strings.NewReader(`{"hook_event_name":"` + event + `"}`))
		if got := [2]bool{ev.Stop(), ev.Prompt()}; err != nil || got != want {
			t.Errorf("%s: [Stop(), Prompt()] = %v, err %v, want %v", event, got, err, want)
		}
	}
}

func TestVersion(t *testing.T) {
	t.Parallel()
	// git stands in for Claude Code, because every test machine has git.
	c := Claude{NewCmd: func(ctx context.Context, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "git", args...)
	}}
	if info, err := c.Version(); err != nil || !strings.HasPrefix(info.Line, "git version ") || info.Number == "" {
		t.Errorf("Version() = %+v, %v, want git's version line and number", info, err)
	}
}
