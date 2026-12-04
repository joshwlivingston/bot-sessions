package main

import (
	"os"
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
	if want := "bot-sessions install: could not replace " + bin + "; close any running bot-sessions and run this again"; !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want it to contain %q", stderr, want)
	}
}
