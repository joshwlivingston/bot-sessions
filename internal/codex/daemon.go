package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// RestartDaemon restarts Codex's background server, which keeps the PATH
// and the programs it started with until it restarts.
const RestartDaemon = "codex app-server daemon restart"

// RemoteControl starts Codex's background server with remote control, which
// sends a session's forms to each paired device.
const RemoteControl = "codex remote-control start"

// Daemon reports the program that Codex's background server runs, and
// whether the server runs. The command only reads the server's state, and
// starts no server.
func Daemon() (program string, running bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := command(ctx, []string{Program, "app-server", "daemon", "version"}).Output()
	if err != nil {
		return "", false, err
	}
	return parseDaemon(out)
}

func parseDaemon(out []byte) (program string, running bool, err error) {
	var v struct {
		Status           string `json:"status"`
		ManagedCodexPath string `json:"managedCodexPath"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return "", false, fmt.Errorf("codex app-server daemon version: %w", err)
	}
	return v.ManagedCodexPath, v.Status == "running", nil
}

// runCodex runs argv with a 30-second limit, and returns its combined output.
func runCodex(argv []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return command(ctx, argv).CombinedOutput()
}

// startRemoteControl turns on remote control with run. A failure only warns
// on stderr, because the form still shows in the session's terminal tab.
func startRemoteControl(run func(argv []string) ([]byte, error), stderr io.Writer) {
	out, err := run(strings.Fields(RemoteControl))
	if err == nil {
		return
	}
	detail := strings.TrimSpace(string(out))
	if detail == "" {
		detail = err.Error()
	}
	fmt.Fprintf(stderr, "warning: %s failed: %s. The run tool's form shows only in this terminal tab.\n", RemoteControl, detail)
}
