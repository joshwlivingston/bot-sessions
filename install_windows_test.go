package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestInstallReportsLockedBinary(t *testing.T) {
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
	defer syscall.CloseHandle(h)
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

func TestInstallThroughIexFails(t *testing.T) {
	srv := emptyReleaseServer(t)
	script := filepath.Join(filepath.Dir(testdataDir), "install.ps1")
	cmd := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", "Get-Content -Raw '"+script+"' | iex")
	cmd.Env = append(os.Environ(), "BOT_SESSIONS_RELEASES_URL="+srv.URL+"/releases", "BOT_SESSIONS_INSTALL_DIR="+t.TempDir())
	out, _ := cmd.CombinedOutput()
	if code := cmd.ProcessState.ExitCode(); code != 1 {
		t.Fatalf("exit code = %d, want 1\n%s", code, out)
	}
	if want := "bot-sessions install: no release found at " + srv.URL + "/releases"; !strings.Contains(string(out), want) {
		t.Errorf("output = %q, want it to contain %q", out, want)
	}
}
