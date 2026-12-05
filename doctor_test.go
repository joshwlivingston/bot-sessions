package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeVersions makes each tool print "<name> 1.0" and gh signed in.
func fakeVersions(name string, args ...string) (string, error) {
	if name == "gh" && len(args) > 0 && args[0] == "auth" {
		return "token\n", nil
	}
	return name + " 1.0\nmore text\n", nil
}

func runDoctorCode(t *testing.T) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run([]string{"doctor"}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// writeGitHubCheck writes the current GitHub check to dir's Claude Code
// settings.
func writeGitHubCheck(t *testing.T, dir string) {
	t.Helper()
	data, _, err := mergeClaudeSettings(nil)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, settingsPath(t, dir), string(data))
}

func TestDoctorGitHubCheck(t *testing.T) {
	for _, tc := range []struct{ name, settings, want string }{
		{"missing", "", "GitHub check: .claude/settings.json lacks it; run bot-sessions sync\n"},
		{"stale", `{"permissions": {"ask": ["Bash(gh pr create *)"]}}`, "GitHub check: .claude/settings.json lacks it; run bot-sessions sync\n"},
		{"invalid", `{"hooks": [`, "GitHub check: .claude/settings.json: unexpected EOF; fix the file, then run bot-sessions sync\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newRepo(t)
			fakeStart(t, "linux")
			runTool = fakeVersions
			if tc.settings != "" {
				writeFile(t, settingsPath(t, dir), tc.settings)
			}
			code, stdout, _ := runDoctorCode(t)
			if code != 1 || !strings.HasSuffix(stdout, tc.want) {
				t.Errorf("exit code = %d, stdout = %q; want 1 and a last line %q", code, stdout, tc.want)
			}
		})
	}
}

func TestDoctorAllTools(t *testing.T) {
	for _, system := range []string{"linux", "windows"} {
		t.Run(system, func(t *testing.T) {
			writeGitHubCheck(t, newRepo(t))
			fakeStart(t, system)
			runTool = fakeVersions
			code, stdout, stderr := runDoctorCode(t)
			if code != 0 || stderr != "" {
				t.Fatalf("exit code = %d, stderr = %q, want 0 and empty", code, stderr)
			}
			assertGolden(t, "doctor-ok-"+system, stdout)
		})
	}
}

func TestDoctorProblems(t *testing.T) {
	newRepo(t)
	fakeStart(t, "darwin")
	lookPath = missingTool("claude", "git")
	runTool = func(name string, args ...string) (string, error) {
		if name == "gh" && args[0] == "auth" {
			return "", errors.New("exit status 1")
		}
		return fakeVersions(name, args...)
	}
	code, stdout, stderr := runDoctorCode(t)
	if code != 1 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q, want 1 and empty", code, stderr)
	}
	assertGolden(t, "doctor-problems", stdout)
}

func TestDoctorOutsideRepository(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	t.Chdir(dir)
	fakeStart(t, "linux")
	// fakeStart writes a hook into .git/hooks, which must not exist here.
	if err := os.RemoveAll(".git"); err != nil {
		t.Fatal(err)
	}
	runTool = fakeVersions
	code, stdout, stderr := runDoctorCode(t)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q, want 0 and empty", code, stderr)
	}
	if want := "roborev (used by start): roborev 1.0, outside a Git repository\n"; !strings.Contains(stdout, want) {
		t.Errorf("stdout = %q, want it to contain %q", stdout, want)
	}
}
