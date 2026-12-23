package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// RestartDaemon restarts Codex's background server, which keeps the PATH
// and the programs it started with until it restarts.
const RestartDaemon = "codex app-server daemon restart"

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
