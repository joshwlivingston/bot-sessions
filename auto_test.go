package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// autoRepo returns an env whose user auto file is user, and a main worktree
// root, with the issue, repo and user files that files names by level.
func autoRepo(t *testing.T, files map[string]string) (e *env, root string) {
	t.Helper()
	root = t.TempDir()
	user := filepath.Join(t.TempDir(), "auto")
	e = testEnv(t, root)
	e.userAutoFile = func() (string, error) { return user, nil }
	for _, l := range e.autoLevels(root, 7) {
		if text, ok := files[l.name]; ok {
			if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, l.path, text)
		}
	}
	return e, root
}

func TestAutoCommandsLevels(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		files     map[string]string
		n         int
		want      []string
		wantLevel string
	}{
		{"none", nil, 7, nil, ""},
		{"user", map[string]string{"user": "merge\n"}, 7, []string{"merge"}, "user"},
		{"repo wins over user", map[string]string{"repo": "submit\nend\n", "user": "merge\n"}, 7, []string{"submit", "end"}, "repo"},
		{"issue wins over repo", map[string]string{"issue": "\nreview\r\n\n", "repo": "submit\n", "user": "merge\n"}, 7, []string{"review"}, "issue"},
		{"empty issue file runs nothing", map[string]string{"issue": "", "repo": "submit\n"}, 7, []string{}, "issue"},
		{"another issue uses the repo level", map[string]string{"issue": "review\n", "repo": "submit\n"}, 8, []string{"submit"}, "repo"},
		{"without an issue", map[string]string{"issue": "review\n", "repo": "submit\n"}, 0, []string{"submit"}, "repo"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, root := autoRepo(t, tt.files)
			got, level, err := e.autoCommands(root, tt.n)
			if err != nil || !slices.Equal(got, tt.want) || level.name != tt.wantLevel {
				t.Errorf("autoCommands(%d) = %q, %q, %v; want %q, %q", tt.n, got, level.name, err, tt.want, tt.wantLevel)
			}
		})
	}
}

func TestAutoCommandsUnknownName(t *testing.T) {
	t.Parallel()
	e, root := autoRepo(t, map[string]string{"repo": "merge\n\nstatus\n"})
	got, _, err := e.autoCommands(root, 7)
	path := filepath.Join(root, ".bot-sessions", "auto")
	want := path + ` line 3: "status" isn't a command that approval asks about; use one of`
	if err == nil || !strings.HasPrefix(err.Error(), want) || got != nil {
		t.Errorf("autoCommands = %q, %v; want an error that starts with %q", got, err, want)
	}
	if ok, runErr := e.runsAuto(root, "merge", []int{7}); ok || runErr == nil || runErr.Error() != err.Error() {
		t.Errorf("runsAuto(merge) = %v, %v; want false, %v", ok, runErr, err)
	}
}

func TestAutoShowMakesEveryCommandAsk(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		file string
		want bool
	}{
		{"merge\n", true},
		{"merge\nshow\n", false},
	} {
		e, root := autoRepo(t, map[string]string{"repo": tt.file})
		if got, err := e.runsAuto(root, "merge", []int{7}); got != tt.want || (err == nil) != tt.want {
			t.Errorf("file %q: runsAuto(merge) = %v, %v; want %v", tt.file, got, err, tt.want)
		}
	}
}

func TestRunsAutoReadsEachIssue(t *testing.T) {
	t.Parallel()
	e, root := autoRepo(t, map[string]string{"issue": "review\n"})
	bad := filepath.Join(root, filepath.FromSlash(autoFile(8)))
	writeFile(t, bad, "plan\nnope\n")
	ok, err := e.runsAuto(root, "plan", []int{7, 8})
	if want := bad + " line 2: "; ok || err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("runsAuto(plan, [7 8]) = %v, %v; want false and an error that starts with %q", ok, err, want)
	}
}

func TestRunsAuto(t *testing.T) {
	t.Parallel()
	e, root := autoRepo(t, map[string]string{"issue": "merge\n", "repo": "submit\n"})
	for _, tt := range []struct {
		name   string
		issues []int
		want   bool
	}{
		{"merge", []int{7}, true},
		{"merge", []int{7, 8}, false},
		{"submit", []int{8}, true},
		{"submit", nil, true},
		{"merge", nil, false},
	} {
		if got, err := e.runsAuto(root, tt.name, tt.issues); got != tt.want || err != nil {
			t.Errorf("runsAuto(%s, %v) = %v, %v; want %v, nil", tt.name, tt.issues, got, err, tt.want)
		}
	}
}

func TestAutoNames(t *testing.T) {
	t.Parallel()
	want := []string{"approve", "build", "draft", "end", "gh", "issue", "merge", "plan", "prune", "queue", "release", "replan", "restart", "review", "review-gate", "submit"}
	if got := autoNames(); !slices.Equal(got, want) {
		t.Errorf("autoNames() = %q, want %q", got, want)
	}
	if got, err := parseAuto("auto", []byte("gh\nmerge\n")); err != nil || !slices.Equal(got, []string{"gh", "merge"}) {
		t.Errorf("parseAuto(gh, merge) = %q, %v, want [gh merge]", got, err)
	}
}
