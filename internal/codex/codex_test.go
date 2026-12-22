package codex

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

func TestReadTurnEvent(t *testing.T) {
	t.Setenv(runner.WorktreeEnv, "")
	if _, err := (Codex{}).ReadTurnEvent(strings.NewReader(`{"hook_event_name":"Stop"}`)); !errors.Is(err, agent.ErrNoWorktree) || err.Error() != "missing BOT_SESSIONS_WORKTREE" {
		t.Errorf("ReadTurnEvent without the worktree variable returned error %v, want %q", err, "missing BOT_SESSIONS_WORKTREE")
	}
	t.Setenv(runner.WorktreeEnv, "/w")
	got, err := (Codex{}).ReadTurnEvent(strings.NewReader(`{"hook_event_name":"Stop","session_id":"019a-thread","last_assistant_message":"Done."}`))
	if want := (agent.TurnEvent{Event: "Stop", Cwd: "/w", SessionID: "019a-thread", LastMessage: "Done.", Ends: true}); err != nil || got != want {
		t.Errorf("ReadTurnEvent = %+v, %v, want %+v", got, err, want)
	}
	if got, err := (Codex{}).ReadTurnEvent(strings.NewReader(`{"hook_event_name":"UserPromptSubmit"}`)); err != nil || !got.Prompt() || got.Stop() {
		t.Errorf("ReadTurnEvent for a prompt = %+v, %v, want a prompt event", got, err)
	}
}

func TestReadTurn(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	item := func(typ, text string) string {
		return `{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t","item":{"type":"` + typ + `","content":[{"type":"Text","text":"` + text + `"}]}}}` + "\n"
	}
	rollout := item("UserMessage", "draft an issue") +
		item("AgentMessage", "Title: old") +
		item("UserMessage", "file it") +
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"Title: tool"}}` + "\n" +
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c2","output":"Title: tool"}}` + "\n" +
		item("AgentMessage", "first") +
		item("AgentMessage", "second") +
		item("UserMessage", "also add a label") +
		item("Reasoning", "hidden") +
		"not json\n" +
		`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t","item":{"type":"AgentMessage","content":[{"type":"Text","text":"Title: x"},{"type":"Text","text":"Body: y"}]}}}` + "\n" +
		item("CommandExecution", "bot-sessions issue") +
		item("AgentMessage", "done")
	if err := os.WriteFile(path, []byte(rollout), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := (Codex{}).ReadTurn(path)
	if want := []string{"Title: x\nBody: y", "done"}; err != nil || !slices.Equal(got.Texts, want) {
		t.Errorf("ReadTurn Texts = %q, %v, want %q", got.Texts, err, want)
	}
	if _, err := (Codex{}).ReadTurn(filepath.Join(t.TempDir(), "missing.jsonl")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadTurn with a missing file returned error %v, want fs.ErrNotExist", err)
	}
}

func TestArgs(t *testing.T) {
	t.Parallel()
	if got, want := (Codex{}).Args("x/1 (plan)", "plan 1", []string{"-c", "tui.terminal_title=[\"spinner\"]"}), []string{"codex", "-c", "tui.terminal_title=[]", "-c", "tui.terminal_title=[\"spinner\"]", "plan 1"}; !slices.Equal(got, want) {
		t.Errorf("Args for a named session = %q, want %q", got, want)
	}
	if got, want := (Codex{}).Args("", "set up", nil), []string{"codex", "set up"}; !slices.Equal(got, want) {
		t.Errorf("Args for a setup session = %q, want %q", got, want)
	}
}

func TestWriteDecision(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	(Codex{}).WriteDecision(&b, agent.ToolUse{}, agent.Decision{Kind: agent.Allow, Text: "run it"})
	if want := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow","updatedInput":{"command":"run it"}}}` + "\n"; b.String() != want {
		t.Errorf("WriteDecision for allow wrote %q, want %q", b.String(), want)
	}
	b.Reset()
	(Codex{}).WriteDecision(&b, agent.ToolUse{}, agent.Decision{Kind: agent.Deny, Text: "no"})
	if want := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"no"}}` + "\n"; b.String() != want {
		t.Errorf("WriteDecision for deny wrote %q, want %q", b.String(), want)
	}
}

func TestReadToolUse(t *testing.T) {
	t.Parallel()
	input := `{"session":"s","turn":"t","event":"PreToolUse","id":"1","command":"gh pr list","cwd":"/r"}`
	got, err := (Codex{}).ReadToolUse(strings.NewReader(input))
	if want := (agent.ToolUse{Event: "PreToolUse", Command: "gh pr list", HasCommand: true, Cwd: "/r", ToolInput: input}); err != nil || got != want {
		t.Errorf("ReadToolUse = %+v, %v, want %+v", got, err, want)
	}
	if got, err := (Codex{}).ReadToolUse(strings.NewReader(`{"event":"PreToolUse"`)); err == nil || got.HasCommand {
		t.Errorf("ReadToolUse with broken JSON = %+v, %v, want an error and no command", got, err)
	}
}

func TestHookHelper(t *testing.T) {
	t.Parallel()
	if os.Getenv("BOT_SESSIONS_HOOK_HELPER") != "1" {
		t.Skip("runs only as the program that TestHookProgramRunsInHookShell starts")
	}
	in, _ := io.ReadAll(os.Stdin)
	fmt.Printf("%s\n%s\n", strings.Join(flag.Args(), " "), in)
	os.Exit(2)
}

func TestHookProgramRunsInHookShell(t *testing.T) {
	t.Parallel()
	test, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(test)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "it's O\u2019Brien's")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	self := filepath.Join(dir, "bot sessions")
	if runtime.GOOS == "windows" {
		self += ".exe"
	}
	if err := os.WriteFile(self, data, 0o755); err != nil {
		t.Fatal(err)
	}
	command := HookProgram(self) + " '-test.run=TestHookHelper' session-hook --codex"
	shells := map[string][]string{"sh": {"-lc", command}}
	if runtime.GOOS == "windows" {
		// Codex appends these lines to a hook's command on Windows.
		script := command + "\nif ($?) { exit 0 }\nif ($LASTEXITCODE) { exit $LASTEXITCODE }\nexit 1"
		shells = map[string][]string{"pwsh": {"-NoProfile", "-Command", script}, "powershell.exe": {"-NoProfile", "-Command", script}}
	}
	const stdin = `{"hook_event_name":"Stop"}`
	for shell, args := range shells {
		t.Run(shell, func(t *testing.T) {
			if _, err := exec.LookPath(shell); err != nil {
				t.Skipf("%s is missing", shell)
			}
			cmd := exec.Command(shell, args...)
			cmd.Env = append(os.Environ(), "BOT_SESSIONS_HOOK_HELPER=1")
			cmd.Stdin = strings.NewReader(stdin)
			out, err := cmd.Output()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 2 {
				t.Fatalf("%s ran %q with error %v and output %q, want exit code 2", shell, command, err, out)
			}
			if want := "session-hook --codex\n" + stdin + "\n"; strings.ReplaceAll(string(out), "\r\n", "\n") != want {
				t.Errorf("%s ran %q and printed %q, want %q", shell, command, out, want)
			}
		})
	}
}
