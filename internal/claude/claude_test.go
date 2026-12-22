package claude

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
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
	got := WithSettings([]string{"claude", "--name", "x"}, Hooks{Tool: "g", Start: []string{"r1", "r2"}, Stop: []string{"s1", "s2"}, Prompt: []string{"p"}})
	settings := `{"disabledMcpjsonServers":["bot-sessions"],"hooks":{` +
		`"PreToolUse":[{"hooks":[{"command":"g","onFailure":"block","shell":"bash","type":"command"}],"matcher":"mcp__bot-sessions__run"}],` +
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
	if got := WithSettings(argv, Hooks{Stop: []string{"s"}}); strings.Contains(got[2], "disabledMcpjsonServers") {
		t.Errorf("WithSettings without the approval hook = %q, want the repository's servers left on", got)
	}
}

func TestSettings(t *testing.T) {
	t.Parallel()
	launch := agent.Launch{
		Self:      "/opt/bot-sessions",
		Endpoint:  "wrapper-1",
		Argv:      []string{"claude", "go"},
		Step:      session.Setup{Session: &session.Session{}},
		RuleCalls: []string{"rules writing", "rules tests"},
		RepoRules: func() map[string]bool { return map[string]bool{"rules writing": true} },
	}
	got, err := Claude{}.Settings(launch)
	mcp := `{"mcpServers":{"bot-sessions":{"args":["approval","serve","wrapper-1"],"command":"/opt/bot-sessions","type":"stdio"}}}`
	if err != nil || len(got) != 10 || !slices.Equal(got[:8], []string{"claude", "--disallowedTools", "Edit", "Write", "NotebookEdit", "--mcp-config", mcp, "--settings"}) || got[9] != "go" {
		t.Fatalf("Settings in a setup session = %q, %v, want the denied tools and the MCP server before --settings", got, err)
	}
	// The settings hold each hook command as a JSON string.
	inJSON := func(command string) string {
		data, _ := json.Marshal(HookProgram("/opt/bot-sessions") + " " + command)
		return strings.Trim(string(data), `"`)
	}
	if !strings.Contains(got[8], inJSON("rules tests")) || strings.Contains(got[8], "rules writing") || !strings.Contains(got[8], inJSON("approval")) {
		t.Errorf("settings = %s, want the approval hook and only the rule that the repository lacks", got[8])
	}
	for _, shell := range []string{"Bash", "PowerShell", "Monitor", "PreSkillShellCommand"} {
		if strings.Contains(got[8], shell) {
			t.Errorf("settings = %s, want no hook on %s", got[8], shell)
		}
	}
	launch.Step = nil
	if got, err := (Claude{}).Settings(launch); err != nil || len(got) != 6 || got[1] != "--mcp-config" || got[3] != "--settings" {
		t.Errorf("Settings without a step = %q, %v, want only --mcp-config and --settings added", got, err)
	}
}

func TestReadToolUse(t *testing.T) {
	t.Parallel()
	input := `{"hook_event_name": "PreToolUse", "tool_name": "mcp__bot-sessions__run", "tool_input": {"dir": "/r", "command": "bot-sessions merge 4"}, "cwd": "/r", "transcript_path": "/t/s.jsonl"}`
	want := agent.ToolUse{Event: "PreToolUse", Tool: "mcp__bot-sessions__run", Cwd: "/r", ToolInput: `{"dir": "/r", "command": "bot-sessions merge 4"}`, TranscriptPath: "/t/s.jsonl"}
	if got, err := (Claude{}).ReadToolUse(strings.NewReader(input)); err != nil || got != want {
		t.Errorf("ReadToolUse = %+v, %v, want %+v", got, err, want)
	}
	if got, err := (Claude{}).ReadToolUse(strings.NewReader(`{"hook_event_name": "PreToolUse", "tool_name": 1}`)); err == nil || got.Event != "PreToolUse" {
		t.Errorf("ReadToolUse with a bad field = %+v, %v, want an error and the event", got, err)
	}
}

func TestWriteDecision(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	code := (Claude{}).WriteDecision(&b, agent.ToolUse{}, agent.Decision{Kind: agent.Ask, Text: "a <write> & more", Input: map[string]string{"dir": "/r"}})
	want := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask","permissionDecisionReason":"a \u003cwrite\u003e \u0026 more","updatedInput":{"dir":"/r"}}}` + "\n"
	if code != 0 || b.String() != want {
		t.Errorf("WriteDecision = %d and wrote %q, want 0 and %q", code, b.String(), want)
	}
	b.Reset()
	(Claude{}).WriteDecision(&b, agent.ToolUse{}, agent.Decision{Kind: agent.Deny, Text: "no"})
	if want := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"no"}}` + "\n"; b.String() != want {
		t.Errorf("WriteDecision for deny wrote %q, want %q", b.String(), want)
	}
	b.Reset()
	(Claude{}).WriteDecision(&b, agent.ToolUse{}, agent.Decision{Kind: agent.Allow, Message: "Title: T"})
	if want := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow"},"systemMessage":"Title: T"}` + "\n"; b.String() != want {
		t.Errorf("WriteDecision with a message wrote %q, want %q", b.String(), want)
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
	if want := []string{"hidden"}; !slices.Equal(got.Summaries, want) {
		t.Errorf("ReadTurn Summaries = %q, want %q", got.Summaries, want)
	}
	if _, err := (Claude{}).ReadTurn(filepath.Join(t.TempDir(), "missing.jsonl")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadTurn with a missing file returned error %v, want fs.ErrNotExist", err)
	}
}

func TestReadTurnSummaries(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		transcript       string
		texts, summaries []string
	}{
		"summary in place of text": {
			transcript: `{"type":"user","message":{"content":"draft"}}
{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"I'm drafting a GitHub issue.","signature":"s"}]}}
{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"","signature":"s"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"x"}}]}}
`,
			summaries: []string{"I'm drafting a GitHub issue."},
		},
		"empty thinking and text": {
			transcript: `{"type":"user","message":{"content":"draft"}}
{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"","signature":"s"},{"type":"text","text":"Title: x"}]}}
`,
			texts: []string{"Title: x"},
		},
	} {
		path := filepath.Join(t.TempDir(), "s.jsonl")
		if err := os.WriteFile(path, []byte(tc.transcript), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := (Claude{}).ReadTurn(path)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Texts, tc.texts) || !slices.Equal(got.Summaries, tc.summaries) {
			t.Errorf("%s: ReadTurn = %q, %q, want %q, %q", name, got.Texts, got.Summaries, tc.texts, tc.summaries)
		}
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
