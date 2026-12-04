package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func runAddCICode(t *testing.T) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run([]string{"add-ci"}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestAddCIWritesWorkflow(t *testing.T) {
	dir := newRepo(t)
	code, stdout, stderr := runAddCICode(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	assertGolden(t, "add-ci-output", stdout)
	assertGolden(t, "add-ci-workflow.yml", readFile(t, filepath.Join(dir, workflowFile)))
}

func TestAddCIFromSubfolder(t *testing.T) {
	dir := newRepo(t)
	sub := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	if code, _, stderr := runAddCICode(t); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if got := readFile(t, filepath.Join(dir, workflowFile)); got != string(workflowTemplate) {
		t.Errorf("workflow = %q, want the template", got)
	}
	if _, err := os.Stat(filepath.Join(sub, ".github")); err == nil {
		t.Errorf(".github created in the subfolder")
	}
}

func TestAddCILeavesExistingWorkflow(t *testing.T) {
	dir := newRepo(t)
	path := filepath.Join(dir, workflowFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "name: mine\n")
	code, stdout, stderr := runAddCICode(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := ".github/workflows/bot-sessions.yml already exists; nothing changed\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if got := readFile(t, path); got != "name: mine\n" {
		t.Errorf("workflow = %q, want it unchanged", got)
	}
}

func TestAddCISecondRunChangesNothing(t *testing.T) {
	dir := newRepo(t)
	if code, _, stderr := runAddCICode(t); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	before := git(t, dir, "status", "--porcelain", "--untracked-files=all")
	code, stdout, stderr := runAddCICode(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
	}
	if want := ".github/workflows/bot-sessions.yml already exists; nothing changed\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if after := git(t, dir, "status", "--porcelain", "--untracked-files=all"); after != before {
		t.Errorf("status after second run = %q, want %q", after, before)
	}
	if got := readFile(t, filepath.Join(dir, workflowFile)); got != string(workflowTemplate) {
		t.Errorf("workflow = %q, want the template", got)
	}
}

func TestAddCIRejectsArguments(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"add-ci", "extra"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if got, want := stderr.String(), "bot-sessions add-ci: unexpected argument \"extra\"\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}

func TestAddCIOutsideRepository(t *testing.T) {
	t.Chdir(t.TempDir())
	code, stdout, stderr := runAddCICode(t)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if want := "bot-sessions add-ci: not inside a Git repository\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
}
