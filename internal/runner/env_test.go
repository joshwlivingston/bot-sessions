package runner

import (
	"slices"
	"testing"
)

func TestOutsideSession(t *testing.T) {
	t.Setenv(AgentEnv, "agent")
	t.Setenv(ProgramEnv, "program")
	t.Setenv(ModeEnv, "build")
	t.Setenv(WorktreeEnv, "worktree")
	t.Setenv("BOT_SESSIONS_CONTROL", "keep")
	env := OutsideSession()
	for _, v := range []string{AgentEnv + "=agent", ProgramEnv + "=program", ModeEnv + "=build", WorktreeEnv + "=worktree"} {
		if slices.Contains(env, v) {
			t.Errorf("inherited %s", v)
		}
	}
	if !slices.Contains(env, "BOT_SESSIONS_CONTROL=keep") {
		t.Fatal("dropped unrelated environment variable")
	}
}
