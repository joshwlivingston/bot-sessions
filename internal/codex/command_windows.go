package codex

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Command builds the command that runs argv. When argv[0] is an npm shim,
// the command runs the shim's Node script without the shim, because cmd.exe
// ends an argument at its first newline.
func (Codex) Command(argv []string) *exec.Cmd {
	return command(context.Background(), argv)
}

// command is Command with a context that kills the process when it ends.
func command(ctx context.Context, argv []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if cmd.Err != nil || !strings.EqualFold(filepath.Ext(cmd.Path), ".cmd") {
		return cmd
	}
	node, script, err := npmTarget(cmd.Path)
	if err == nil {
		return exec.CommandContext(ctx, node, append([]string{script}, argv[1:]...)...)
	}
	for _, a := range argv[1:] {
		if strings.ContainsAny(a, "\r\n") {
			cmd.Err = fmt.Errorf("%s runs through cmd.exe, which would cut the first prompt at its first newline: %w", cmd.Path, err)
			break
		}
	}
	return cmd
}

// npmTarget finds the Node program and the script that the npm shim at shim
// runs. Like the shim, it prefers the node.exe beside the shim to the one on
// PATH.
func npmTarget(shim string) (node, script string, err error) {
	dir := filepath.Dir(shim)
	script = filepath.Join(dir, "node_modules", "@openai", "codex", "bin", "codex.js")
	if _, err := os.Stat(script); err != nil {
		return "", "", err
	}
	node = filepath.Join(dir, "node.exe")
	if _, err := os.Stat(node); err == nil {
		return node, script, nil
	}
	// node.exe instead of node keeps a node.js file on PATH from matching.
	node, err = exec.LookPath("node.exe")
	return node, script, err
}
