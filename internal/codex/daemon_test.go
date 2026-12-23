package codex

import "testing"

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
