package runner

import (
	"slices"
	"testing"
)

func TestOutsideSession(t *testing.T) {
	t.Setenv(ProviderEnv, "provider")
	t.Setenv(ProgramEnv, "program")
	t.Setenv(ModeEnv, "build")
	t.Setenv(WorktreeEnv, "worktree")
	t.Setenv("BOT_SESSIONS_CONTROL", "keep")
	env := OutsideSession()
	for _, v := range []string{ProviderEnv + "=provider", ProgramEnv + "=program", ModeEnv + "=build", WorktreeEnv + "=worktree"} {
		if slices.Contains(env, v) {
			t.Errorf("inherited %s", v)
		}
	}
	if !slices.Contains(env, "BOT_SESSIONS_CONTROL=keep") {
		t.Fatal("dropped unrelated environment variable")
	}
}

func TestCommands(t *testing.T) {
	t.Parallel()
	windows := []Window{
		{Name: "app/12 (build)", Dir: "/w/12", Argv: []string{"bot-sessions", "session", "--", "claude", "a; b"}},
		{Name: "app/14 (plan)", Dir: "/w/14", Argv: []string{"bot-sessions", "session", "--", "claude", "plan 14"}},
	}
	tests := []struct {
		name        string
		goos        string
		inTmux      bool
		haveSession bool
		want        [][]string
		wantAttach  string
	}{
		{"wt escapes ;", "windows", false, false, [][]string{
			{"wt", "-w", "bot-sessions", "new-tab", "--title", "app/12 (build)", "-d", "/w/12", "--", "bot-sessions", "session", "--", "claude", `a\; b`},
			{"wt", "-w", "bot-sessions", "new-tab", "--title", "app/14 (plan)", "-d", "/w/14", "--", "bot-sessions", "session", "--", "claude", "plan 14"},
		}, ""},
		{"inside tmux", "linux", true, false, [][]string{
			{"tmux", "new-window", "-n", "app/12 (build)", "-c", "/w/12", "bot-sessions", "session", "--", "claude", "a; b"},
			{"tmux", "new-window", "-n", "app/14 (plan)", "-c", "/w/14", "bot-sessions", "session", "--", "claude", "plan 14"},
		}, ""},
		{"outside tmux without a session", "linux", false, false, [][]string{
			{"tmux", "new-session", "-d", "-s", "bot-sessions", "-n", "app/12 (build)", "-c", "/w/12", "bot-sessions", "session", "--", "claude", "a; b"},
			{"tmux", "new-window", "-t", "=bot-sessions:", "-n", "app/14 (plan)", "-c", "/w/14", "bot-sessions", "session", "--", "claude", "plan 14"},
		}, "tmux attach -t bot-sessions"},
		{"outside tmux with a session", "darwin", false, true, [][]string{
			{"tmux", "new-window", "-t", "=bot-sessions:", "-n", "app/12 (build)", "-c", "/w/12", "bot-sessions", "session", "--", "claude", "a; b"},
			{"tmux", "new-window", "-t", "=bot-sessions:", "-n", "app/14 (plan)", "-c", "/w/14", "bot-sessions", "session", "--", "claude", "plan 14"},
		}, "tmux attach -t bot-sessions"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, attach := Commands(tt.goos, tt.inTmux, tt.haveSession, windows)
			if !slices.EqualFunc(got, tt.want, slices.Equal[[]string]) {
				t.Errorf("Commands = %q, want %q", got, tt.want)
			}
			if attach != tt.wantAttach {
				t.Errorf("attach = %q, want %q", attach, tt.wantAttach)
			}
		})
	}
	if windows[0].Argv[4] != "a; b" {
		t.Errorf("Commands changed the window's Argv to %q", windows[0].Argv)
	}
}
