package claude

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestArgs(t *testing.T) {
	if got, want := Args("bot-sessions #9", "execute 9"), []string{"claude", "--remote-control=bot-sessions #9", "--name", "bot-sessions #9", "execute 9"}; !slices.Equal(got, want) {
		t.Errorf("Args with a prompt = %q, want %q", got, want)
	}
	if got, want := Args("x", ""), []string{"claude", "--remote-control=x", "--name", "x"}; !slices.Equal(got, want) {
		t.Errorf("Args without a prompt = %q, want %q", got, want)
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
	got := WithSettings([]string{"claude", "--name", "x"}, Hooks{Shell: "g", Start: []string{"r1", "r2"}, Stop: "s"})
	settings := `{"hooks":{` +
		`"PreSkillShellCommand":[{"hooks":[{"command":"g","shell":"bash","type":"command"}],"matcher":"Bash|PowerShell"}],` +
		`"PreToolUse":[{"hooks":[{"command":"g","shell":"bash","type":"command"}],"matcher":"Bash|PowerShell|Monitor"}],` +
		`"SessionStart":[{"hooks":[{"command":"r1","shell":"bash","type":"command"},{"command":"r2","shell":"bash","type":"command"}]}],` +
		`"Stop":[{"hooks":[{"command":"s","type":"command"}]}]}}`
	if want := []string{"claude", "--settings", settings, "--name", "x"}; !slices.Equal(got, want) {
		t.Errorf("WithSettings with every hook =\n%q\nwant\n%q", got, want)
	}
	argv := []string{"claude", "--name", "x"}
	if got := WithSettings(argv, Hooks{}); !slices.Equal(got, argv) {
		t.Errorf("WithSettings without hooks = %q, want %q", got, argv)
	}
}

func TestMergeProjectSettings(t *testing.T) {
	owned := func(command string) bool { return strings.HasSuffix(command, " guard") }
	h := Hooks{Shell: "new guard"}
	old := `{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [
		{"type": "command", "command": "lint"},
		{"type": "command", "command": "old guard"}
	]}]}}`
	got, changed, err := MergeProjectSettings([]byte(old), h, owned)
	if err != nil || !changed {
		t.Fatalf("MergeProjectSettings = changed %v, error %v, want a change", changed, err)
	}
	guard := `{"type": "command", "command": "new guard", "shell": "bash"}`
	want := `{"hooks": {
		"PreToolUse": [
			{"matcher": "Bash", "hooks": [{"type": "command", "command": "lint"}]},
			{"matcher": "Bash|PowerShell|Monitor", "hooks": [` + guard + `]}
		],
		"PreSkillShellCommand": [{"matcher": "Bash|PowerShell", "hooks": [` + guard + `]}]
	}}`
	if !sameJSON(got, []byte(want)) {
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
