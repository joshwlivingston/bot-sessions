package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

func TestInstallReportsLockedBinary(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "bin")
	bin := installedBinary(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, bin, "old")
	// A running program holds its file open without sharing, as this handle does.
	name, err := syscall.UTF16PtrFromString(bin)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.CloseHandle(h) }()
	_, stderr, err := runInstall(t, releaseServer(t, true), dir)
	if err == nil {
		t.Fatal("install succeeded, want an error")
	}
	prefix := "bot-sessions install: could not replace " + bin + ": "
	suffix := "; close any running bot-sessions and run this again\r\n"
	if !strings.HasPrefix(stderr, prefix) || !strings.HasSuffix(stderr, suffix) {
		t.Errorf("stderr = %q, want %q, the cause, then %q", stderr, prefix, suffix)
	}
}

func TestInstallReplacesRunningBinary(t *testing.T) {
	t.Parallel()
	// PowerShell reads brackets in a -Path argument as a wildcard.
	dir := filepath.Join(t.TempDir(), "[bin]")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := installedBinary(dir)
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, self, 0o755); err != nil {
		t.Fatal(err)
	}
	// A running process maps its file, as a session does.
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), "BOT_SESSIONS_HELPER=sleep")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()
	srv := releaseServer(t, true)
	if _, stderr, err := runInstall(t, srv, dir); err != nil {
		t.Fatalf("install: %v\n%s", err, stderr)
	}
	if got, want := readFile(t, bin), stubBinary("v9.9.9"); got != want {
		t.Errorf("installed binary = %q, want %q", got, want)
	}
	if old := movedAside(t, dir); len(old) != 1 {
		t.Errorf("moved-aside files = %q, want one", old)
	}
	if !runner.Alive(cmd.Process.Pid, time.Time{}) {
		t.Error("the running process ended during the install")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if _, stderr, err := runInstall(t, srv, dir); err != nil {
		t.Fatalf("second install: %v\n%s", err, stderr)
	}
	if old := movedAside(t, dir); len(old) != 0 {
		t.Errorf("moved-aside files after the process ended = %q, want none", old)
	}
}

// movedAside lists the binaries that an install moved aside in dir.
func movedAside(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "bot-sessions.exe.") && strings.HasSuffix(e.Name(), ".old") {
			names = append(names, e.Name())
		}
	}
	return names
}

func TestInstallThroughIexFails(t *testing.T) {
	t.Parallel()
	srv := emptyReleaseServer(t)
	script := filepath.Join(filepath.Dir(testdataDir), "install.ps1")
	cmd := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", "Get-Content -Raw '"+script+"' | iex")
	cmd.Env = installEnv(srv, t.TempDir())
	out, _ := cmd.CombinedOutput()
	if code := cmd.ProcessState.ExitCode(); code != 1 {
		t.Fatalf("exit code = %d, want 1\n%s", code, out)
	}
	if want := "bot-sessions install: no release found at " + srv.URL + "/releases"; !strings.Contains(string(out), want) {
		t.Errorf("output = %q, want it to contain %q", out, want)
	}
}
