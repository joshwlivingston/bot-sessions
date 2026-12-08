package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// versionOutputs holds each tool's real version output, at or above the
// version bot-sessions needs.
var versionOutputs = map[string]string{
	"git":     "git version 2.49.0.windows.1\n",
	"gh":      "gh version 2.86.0 (2026-01-21)\nhttps://github.com/cli/cli/releases/tag/v2.86.0\n",
	"roborev": "roborev v0.69.0\n",
	"claude":  "2.1.332 (Claude Code)\n",
	"tmux":    "tmux 3.4\n",
}

// fakeVersions makes each tool print its real version output and gh signed
// in.
func fakeVersions(name string, args ...string) (string, error) {
	if name == "gh" && len(args) > 0 && args[0] == "auth" {
		return "token\n", nil
	}
	return versionOutputs[name], nil
}

// ghSignedOut is fakeVersions with gh signed out.
func ghSignedOut(name string, args ...string) (string, error) {
	if name == "gh" && len(args) > 0 && args[0] == "auth" {
		return "", errors.New("exit status 1")
	}
	return fakeVersions(name, args...)
}

func runDoctorCode(t *testing.T) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run([]string{"doctor"}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestDoctorGitHubCheck(t *testing.T) {
	for _, tc := range []struct{ name, settings, want string }{
		{"missing", "", "GitHub check: .claude/settings.json is missing; run bot-sessions sync\n"},
		{"stale", `{"permissions": {"ask": ["Bash(gh pr create *)"]}}`, "GitHub check: .claude/settings.json has an outdated or partial check; run bot-sessions sync\n"},
		{"invalid", `{"hooks": [`, "GitHub check: .claude/settings.json: unexpected EOF; fix the file, then run bot-sessions sync\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newRepo(t)
			runInitOK(t)
			fakeStart(t, "linux")
			runTool = fakeVersions
			path := filepath.Join(dir, ".claude", "settings.json")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if tc.settings != "" {
				writeFile(t, path, tc.settings)
			}
			code, stdout, _ := runDoctorCode(t)
			if code != 1 || !strings.HasSuffix(stdout, tc.want) {
				t.Errorf("exit code = %d, stdout = %q; want 1 and a last line %q", code, stdout, tc.want)
			}
		})
	}
}

func TestDoctorSkipsGitHubCheckWithoutRules(t *testing.T) {
	newRepo(t)
	fakeStart(t, "linux")
	runTool = fakeVersions
	code, stdout, _ := runDoctorCode(t)
	if code != 0 || strings.Contains(stdout, "GitHub check") {
		t.Errorf("exit code = %d, stdout = %q; want 0 and no GitHub check line", code, stdout)
	}
}

func TestDoctorReportsBrokenRulesBlock(t *testing.T) {
	dir := newRepo(t)
	writeFile(t, filepath.Join(dir, agentsFile), beginMarkerPrefix+"v1"+beginMarkerSuffix+"\nrules\n")
	fakeStart(t, "linux")
	runTool = fakeVersions
	code, stdout, _ := runDoctorCode(t)
	if code != 1 || !strings.Contains(stdout, "GitHub check: AGENTS.md: ") || !strings.HasSuffix(stdout, "; fix the rules block, then run bot-sessions sync\n") {
		t.Errorf("exit code = %d, stdout = %q; want 1 and a line about the rules block", code, stdout)
	}
}

func TestDoctorAllTools(t *testing.T) {
	for _, system := range []string{"linux", "windows"} {
		t.Run(system, func(t *testing.T) {
			newRepo(t)
			runInitOK(t)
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
	runTool = ghSignedOut
	code, stdout, stderr := runDoctorCode(t)
	if code != 1 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q, want 1 and empty", code, stderr)
	}
	assertGolden(t, "doctor-problems", stdout)
}

// fakeOutputs makes each tool print the given version output and gh signed
// in.
func fakeOutputs(outputs map[string]string) func(string, ...string) (string, error) {
	return func(name string, args ...string) (string, error) {
		if name == "gh" && len(args) > 0 && args[0] == "auth" {
			return "token\n", nil
		}
		return outputs[name], nil
	}
}

func TestDoctorOldTools(t *testing.T) {
	for _, system := range []string{"linux", "windows"} {
		t.Run(system, func(t *testing.T) {
			newRepo(t)
			runInitOK(t)
			fakeStart(t, system)
			runTool = fakeOutputs(map[string]string{
				"git":     "git version 2.30.2\n",
				"gh":      "gh version 2.16.1 (2022-09-28)\n",
				"roborev": "roborev v0.43.0\n",
				"claude":  "2.1.331 (Claude Code)\n",
				"tmux":    "tmux 3.4\n",
			})
			code, stdout, stderr := runDoctorCode(t)
			if code != 1 || stderr != "" {
				t.Fatalf("exit code = %d, stderr = %q, want 1 and empty", code, stderr)
			}
			assertGolden(t, "doctor-too-old-"+system, stdout)
		})
	}
}

func TestDoctorUnreadableVersion(t *testing.T) {
	newRepo(t)
	fakeStart(t, "linux")
	runTool = fakeVersionOutput("roborev", "roborev dev\n", fakeVersions)
	code, stdout, _ := runDoctorCode(t)
	want := "roborev (used by start): roborev version printed \"roborev dev\", which lacks a version number\n"
	if code != 1 || !strings.Contains(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q; want 1 and a line %q", code, stdout, want)
	}
}

func TestDoctorMinimumVersions(t *testing.T) {
	newRepo(t)
	runInitOK(t)
	fakeStart(t, "linux")
	outputs := map[string]string{"tmux": "tmux 3.4\n"}
	for _, tl := range tools {
		if tl.minVersion != "" {
			outputs[tl.name] = tl.name + " " + tl.minVersion + "\n"
		}
	}
	runTool = fakeOutputs(outputs)
	code, stdout, stderr := runDoctorCode(t)
	if code != 0 || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q; want 0 and empty stderr", code, stdout, stderr)
	}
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
	if want := "roborev (used by start): roborev v0.69.0, outside a Git repository\n"; !strings.Contains(stdout, want) {
		t.Errorf("stdout = %q, want it to contain %q", stdout, want)
	}
}

func TestBinariesOnPath(t *testing.T) {
	name := "bot-sessions"
	file := name
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	first, second, empty := t.TempDir(), t.TempDir(), t.TempDir()
	for _, dir := range []string{first, second} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("binary"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", strings.Join([]string{empty, second, "", first, second}, string(os.PathListSeparator)))
	got := binariesOnPath(name)
	want := []string{filepath.Join(second, file), filepath.Join(first, file)}
	if !slices.Equal(got, want) {
		t.Errorf("binariesOnPath = %q, want %q", got, want)
	}
}

func TestDoctorWarnsAboutSeveralBinaries(t *testing.T) {
	newRepo(t)
	fakeStart(t, "linux")
	runTool = fakeVersions
	pathBinaries = func(string) []string {
		return []string{"/home/me/go/bin/bot-sessions", "/home/me/.local/bin/bot-sessions"}
	}
	code, stdout, stderr := runDoctorCode(t)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q, want 0 and empty", code, stderr)
	}
	assertGolden(t, "doctor-several-binaries", stdout)
}

func TestDoctorOneBinary(t *testing.T) {
	newRepo(t)
	fakeStart(t, "linux")
	runTool = fakeVersions
	code, stdout, _ := runDoctorCode(t)
	if code != 0 || strings.Contains(stdout, "binaries on PATH") {
		t.Errorf("exit code = %d, stdout = %q; want 0 and no warning about binaries", code, stdout)
	}
}
