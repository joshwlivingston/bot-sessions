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

// withoutRepo replaces the repository's folder in doctor's output with
// <repo>, so goldens match on every machine.
func withoutRepo(t *testing.T, out string) string {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(out, filepath.FromSlash(root), "<repo>")
}

func TestDoctorGitHubCheck(t *testing.T) {
	for _, tc := range []struct{ name, settings, want string }{
		{"missing", "", "fail GitHub check: .claude/settings.json in <repo> is missing\n     -> bot-sessions sync\n"},
		{"stale", `{"permissions": {"ask": ["Bash(gh pr create *)"]}}`, "fail GitHub check: .claude/settings.json in <repo> has an outdated or partial check\n     -> bot-sessions sync\n"},
		{"invalid", `{"hooks": [`, "fail GitHub check: .claude/settings.json: unexpected EOF; fix the file in <repo>\n     -> bot-sessions sync\n"},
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
			stdout = withoutRepo(t, stdout)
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
	if code != 0 || strings.Contains(stdout, "GitHub check") || strings.Contains(stdout, "rules:") {
		t.Errorf("exit code = %d, stdout = %q; want 0 and neither a GitHub check line nor a rules line", code, stdout)
	}
}

func TestDoctorReportsBrokenRulesBlock(t *testing.T) {
	dir := newRepo(t)
	writeFile(t, filepath.Join(dir, agentsFile), beginMarkerPrefix+"v1"+beginMarkerSuffix+"\nrules\n")
	fakeStart(t, "linux")
	runTool = fakeVersions
	code, stdout, _ := runDoctorCode(t)
	stdout = withoutRepo(t, stdout)
	if code != 1 || !strings.Contains(stdout, "\nfail GitHub check: AGENTS.md: ") || !strings.HasSuffix(stdout, "; fix the rules block in <repo>\n     -> bot-sessions sync\n") {
		t.Errorf("exit code = %d, stdout = %q; want 1 and a line about the rules block", code, stdout)
	}
}

func TestDoctorAllTools(t *testing.T) {
	for _, system := range []string{"linux", "windows"} {
		t.Run(system, func(t *testing.T) {
			newRepo(t)
			runInitOK(t)
			runAddCIAndHookOK(t)
			fakeStart(t, system)
			runTool = fakeVersions
			code, stdout, stderr := runDoctorCode(t)
			if code != 0 || stderr != "" || strings.Contains(stdout, "->") {
				t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want 0, no fixes and empty stderr", code, stdout, stderr)
			}
			assertGolden(t, "doctor-ok-"+system, withoutRepo(t, stdout))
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
			assertGolden(t, "doctor-too-old-"+system, withoutRepo(t, stdout))
		})
	}
}

func TestDoctorUnreadableVersion(t *testing.T) {
	newRepo(t)
	fakeStart(t, "linux")
	runTool = fakeVersionOutput("roborev", "roborev dev\n", fakeVersions)
	code, stdout, _ := runDoctorCode(t)
	want := "fail roborev: roborev version printed \"roborev dev\", which lacks a version number\n     -> roborev update\n"
	if code != 1 || !strings.Contains(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q; want 1 and a line %q", code, stdout, want)
	}
}

func TestDoctorFailedVersionCommand(t *testing.T) {
	newRepo(t)
	fakeStart(t, "linux")
	runTool = func(name string, args ...string) (string, error) {
		if name == "claude" {
			return "", errors.New("exit status 1")
		}
		return fakeVersions(name, args...)
	}
	code, stdout, _ := runDoctorCode(t)
	want := "\nfail claude: claude --version failed: exit status 1\n     -> claude update\nok   tmux: tmux 3.4\n"
	if code != 1 || !strings.Contains(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q; want 1 and %q", code, stdout, want)
	}
}

func TestDoctorMinimumVersions(t *testing.T) {
	newRepo(t)
	runInitOK(t)
	runAddCIAndHookOK(t)
	fakeStart(t, "linux")
	outputs := map[string]string{"tmux": "tmux 3.4\n"}
	for _, tl := range tools {
		if tl.minVersion != "" {
			outputs[tl.name] = tl.name + " " + tl.minVersion + "\n"
		}
	}
	runTool = fakeOutputs(outputs)
	code, stdout, stderr := runDoctorCode(t)
	if code != 0 || stderr != "" || strings.Contains(stdout, "->") {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q; want 0, no fixes and empty stderr", code, stdout, stderr)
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
	if want := "\nok   roborev: roborev v0.69.0, outside a Git repository\n"; !strings.Contains(stdout, want) {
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
	for _, tc := range []struct {
		system, golden string
		paths          []string
	}{
		{"linux", "doctor-several-binaries", []string{"/home/me/go/bin/bot-sessions", "/home/me/.local/bin/bot-sessions"}},
		{"windows", "doctor-several-binaries-windows", []string{`C:\Users\Jo Smith\go\bin\bot-sessions.exe`, `C:\Users\Jo Smith\.local\bin\bot-sessions.exe`}},
	} {
		t.Run(tc.system, func(t *testing.T) {
			newRepo(t)
			fakeStart(t, tc.system)
			runTool = fakeVersions
			pathBinaries = func(string) []string { return tc.paths }
			code, stdout, stderr := runDoctorCode(t)
			if code != 0 || stderr != "" {
				t.Fatalf("exit code = %d, stderr = %q, want 0 and empty", code, stderr)
			}
			assertGolden(t, tc.golden, withoutRepo(t, stdout))
		})
	}
}

func TestRemoveCommand(t *testing.T) {
	oldGOOS := goos
	t.Cleanup(func() { goos = oldGOOS })
	for _, tc := range []struct{ system, path, want string }{
		{"linux", "/home/me/bin/bot-sessions", `rm '/home/me/bin/bot-sessions'`},
		{"linux", "/home/o'neil/my bin/bot-sessions", `rm '/home/o'\''neil/my bin/bot-sessions'`},
		{"windows", `C:\bin\bot-sessions.exe`, `Remove-Item 'C:\bin\bot-sessions.exe'`},
		{"windows", `C:\Users\O'Neil\my bin\bot-sessions.exe`, `Remove-Item 'C:\Users\O''Neil\my bin\bot-sessions.exe'`},
	} {
		goos = tc.system
		if got := removeCommand(tc.path); got != tc.want {
			t.Errorf("removeCommand(%q) on %s = %q, want %q", tc.path, tc.system, got, tc.want)
		}
	}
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

func setVersion(t *testing.T, v string) {
	t.Helper()
	old := version
	version = v
	t.Cleanup(func() { version = old })
}

func TestDoctorRulesVersion(t *testing.T) {
	for _, tc := range []struct {
		name, system, binary, block string
		code                        int
		want                        string
	}{
		{"same", "linux", "v0.2.2-alpha", "v0.2.2-alpha", 0, "ok   rules: AGENTS.md has the rules from v0.2.2-alpha\n"},
		{"older block", "linux", "v0.2.2-alpha", "v0.2.1-alpha", 1, "fail rules: AGENTS.md has rules from v0.2.1-alpha, and bot-sessions is v0.2.2-alpha\n     -> bot-sessions sync\n"},
		{"newer block", "linux", "v0.2.2-alpha", "v0.3.0", 1, "fail rules: AGENTS.md has rules from v0.3.0, and bot-sessions is v0.2.2-alpha; update bot-sessions\n     -> curl -fsSL https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.sh | sh\n"},
		{"newer block windows", "windows", "v0.2.2-alpha", "v0.3.0", 1, "fail rules: AGENTS.md has rules from v0.3.0, and bot-sessions is v0.2.2-alpha; update bot-sessions\n     -> irm https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.ps1 | iex\n"},
		{"dev binary", "linux", "dev", "v0.2.2-alpha", 0, "warn rules: AGENTS.md has rules from v0.2.2-alpha, and bot-sessions is dev; doctor can't tell which is newer\n     -> bot-sessions sync\n"},
		{"dev block", "linux", "v0.2.2-alpha", "dev", 0, "warn rules: AGENTS.md has rules from dev, and bot-sessions is v0.2.2-alpha; doctor can't tell which is newer\n     -> bot-sessions sync\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newRepo(t)
			setVersion(t, "dev")
			runInitOK(t)
			fakeStart(t, tc.system)
			runTool = fakeVersions
			editAgents(t, dir, beginMarkerPrefix+"dev"+beginMarkerSuffix, beginMarkerPrefix+tc.block+beginMarkerSuffix)
			setVersion(t, tc.binary)
			code, stdout, _ := runDoctorCode(t)
			if code != tc.code || !strings.Contains(stdout, "\n"+tc.want) {
				t.Errorf("exit code = %d, stdout = %q; want %d and %q", code, stdout, tc.code, tc.want)
			}
		})
	}
}

func runAddCIAndHookOK(t *testing.T) {
	t.Helper()
	if code, _, stderr := runAddCICode(t); code != 0 {
		t.Fatalf("add-ci: exit code = %d, stderr:\n%s", code, stderr)
	}
	runAddHookOK(t)
}

const (
	workflowMissing = "warn CI workflow: .github/workflows/bot-sessions.yml is missing\n     -> bot-sessions add-ci\n"
	workflowOK      = "ok   CI workflow: .github/workflows/bot-sessions.yml exists\n"
	hookMissing     = "warn pre-commit hook: .git/hooks/pre-commit lacks bot-sessions check\n     -> bot-sessions add-hook\n"
	hookOK          = "ok   pre-commit hook: .git/hooks/pre-commit runs bot-sessions check\n"
)

func TestDoctorSetupChecks(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, dir string)
		want  []string
	}{
		{"after init", func(*testing.T, string) {}, []string{workflowMissing, hookMissing}},
		{"after add-ci and add-hook", func(t *testing.T, _ string) { runAddCIAndHookOK(t) }, []string{workflowOK, hookOK}},
		{"hook without the block", func(t *testing.T, dir string) { writeHook(t, defaultHook(dir), "#!/bin/sh\necho hi\n") }, []string{hookMissing}},
		{"python hook", func(t *testing.T, dir string) {
			writeHook(t, defaultHook(dir), "#!/usr/bin/env python3\nprint('hi')\n")
		}, []string{
			"warn pre-commit hook: .git/hooks/pre-commit lacks bot-sessions check and is not a sh script; add this line to it by hand\n     -> " + hookCommand() + "\n",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newRepo(t)
			runInitOK(t)
			tc.setup(t, dir)
			fakeStart(t, "linux")
			runTool = fakeVersions
			code, stdout, _ := runDoctorCode(t)
			if code != 0 {
				t.Errorf("exit code = %d, want 0", code)
			}
			for _, want := range tc.want {
				if !strings.Contains(stdout, "\n"+want) {
					t.Errorf("stdout = %q, want it to contain %q", stdout, want)
				}
			}
		})
	}
}

func TestDoctorWarnsAboutHookGitSkips(t *testing.T) {
	dir := newTrackedHooksRepo(t)
	runInitOK(t)
	commitTrackedHook(t, dir, "#!/bin/sh\n"+hookBegin+"\n")
	fakeStart(t, "linux")
	writeRoborevHook(t, filepath.Join(dir, "githooks"))
	runTool = fakeVersions
	code, stdout, _ := runDoctorCode(t)
	want := "\nwarn pre-commit hook: githooks/pre-commit is tracked without the executable bit, so Git skips it in other clones\n     -> git update-index --chmod=+x githooks/pre-commit\n"
	if code != 0 || !strings.Contains(stdout, want) {
		t.Errorf("exit code = %d, stdout = %q; want 0 and %q", code, stdout, want)
	}
}

func TestDoctorSkipsSetupChecksWithoutRules(t *testing.T) {
	newRepo(t)
	fakeStart(t, "linux")
	runTool = fakeVersions
	_, stdout, _ := runDoctorCode(t)
	if strings.Contains(stdout, "CI workflow:") || strings.Contains(stdout, "pre-commit hook:") {
		t.Errorf("stdout = %q, want neither a CI workflow line nor a pre-commit hook line", stdout)
	}
}
