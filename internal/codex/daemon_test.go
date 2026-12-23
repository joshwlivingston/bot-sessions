package codex

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestParseDaemon(t *testing.T) {
	t.Parallel()
	program, running, err := parseDaemon([]byte(`{"status":"running","backend":"pid","managedCodexPath":"C:\\codex\\bin\\codex.exe","cliVersion":"0.179.0"}`))
	if err != nil || program != `C:\codex\bin\codex.exe` || !running {
		t.Errorf("parseDaemon for a running server = %q, %v, %v, want %q, true, nil", program, running, err, `C:\codex\bin\codex.exe`)
	}
	if _, running, err := parseDaemon([]byte(`{"status":"stopped","managedCodexPath":"/codex"}`)); err != nil || running {
		t.Errorf("parseDaemon for a stopped server = %v, %v, want false, nil", running, err)
	}
	if _, running, err := parseDaemon([]byte("daemon is not installed")); err == nil || running {
		t.Errorf("parseDaemon for text = %v, %v, want false and an error", running, err)
	}
}

func TestStartRemoteControl(t *testing.T) {
	t.Parallel()
	var got []string
	var stderr strings.Builder
	startRemoteControl(func(argv []string) ([]byte, error) {
		got = argv
		return []byte("remote control started\n"), nil
	}, &stderr)
	if want := []string{"codex", "remote-control", "start"}; !slices.Equal(got, want) {
		t.Errorf("startRemoteControl ran %q, want %q", got, want)
	}
	if stderr.Len() != 0 {
		t.Errorf("startRemoteControl wrote %q to stderr, want nothing", stderr.String())
	}
}

func TestStartRemoteControlWarns(t *testing.T) {
	t.Parallel()
	var stderr strings.Builder
	startRemoteControl(func([]string) ([]byte, error) {
		return []byte("remote control host is owned by another process\n"), errors.New("exit status 1")
	}, &stderr)
	want := "warning: codex remote-control start failed: remote control host is owned by another process. The run tool's form shows only in this terminal tab.\n"
	if stderr.String() != want {
		t.Errorf("startRemoteControl wrote %q, want %q", stderr.String(), want)
	}
}
