package codex

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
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

func TestArgs(t *testing.T) {
	t.Parallel()
	if got, want := (Codex{}).Args("x/1 (plan)", "plan 1", []string{"-c", "tui.terminal_title=[\"spinner\"]"}), []string{"codex", "--approve-for-me", "-c", "tui.terminal_title=[]", "-c", "tui.terminal_title=[\"spinner\"]", "plan 1"}; !slices.Equal(got, want) {
		t.Errorf("Args for a named session = %q, want %q", got, want)
	}
	if got, want := (Codex{}).Args("", "set up", nil), []string{"codex", "--approve-for-me", "set up"}; !slices.Equal(got, want) {
		t.Errorf("Args for a setup session = %q, want %q", got, want)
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

func TestTurnHook(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ goos, want string }{
		{"windows", `& 'C:\bin\bot-sessions.exe' session-hook --codex --worktree 'C:\work\it''s here'`},
		{"linux", `'/bin/bot-sessions' session-hook --codex --worktree '/work/it'\''s here'`},
	} {
		self, worktree := "/bin/bot-sessions", "/work/it's here"
		if tc.goos == "windows" {
			self, worktree = `C:\bin\bot-sessions.exe`, `C:\work\it's here`
		}
		if got := turnHook(tc.goos, self, worktree); got != tc.want {
			t.Errorf("%s: turnHook = %s, want %s", tc.goos, got, tc.want)
		}
	}
}

func TestPromptHooks(t *testing.T) {
	t.Parallel()
	const self, root, worktree = "/bin/bot-sessions", "/work/app", "/work/app/.bot-sessions/worktrees/issue-1"
	project := `'/bin/bot-sessions' project-hook --root '/work/app'`
	tests := []struct {
		mode          string
		turn, project string
	}{
		{"", "", project},
		{session.SetupMode, "", project},
		{"build", `'/bin/bot-sessions' session-hook --codex --worktree '/work/app/.bot-sessions/worktrees/issue-1'`, ""},
	}
	for _, tt := range tests {
		s := session.Session{Mode: tt.mode}
		l := agent.Launch{Self: self, Root: root, Worktree: worktree, Step: s.Step(), InPlace: s.InPlace()}
		if turn, project := promptHooks("linux", l); turn != tt.turn || project != tt.project {
			t.Errorf("mode %q: hooks %q and %q, want %q and %q", tt.mode, turn, project, tt.turn, tt.project)
		}
	}
}

func TestProjectHook(t *testing.T) {
	t.Parallel()
	if got, want := projectHook("windows", `C:\bin\bot-sessions.exe`, `C:\work\it's here`), `& 'C:\bin\bot-sessions.exe' project-hook --root 'C:\work\it''s here'`; got != want {
		t.Errorf("projectHook = %s, want %s", got, want)
	}
}
