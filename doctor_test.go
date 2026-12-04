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

func TestDoctorAllTools(t *testing.T) {
	for _, system := range []string{"linux", "windows"} {
		t.Run(system, func(t *testing.T) {
			newRepo(t)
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
