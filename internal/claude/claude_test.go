package claude

import (
	"os"
	"path/filepath"
	"slices"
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
