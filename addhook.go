package main

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

//go:embed hook.sh
var hookBlock string

const hookBegin = "# bot-sessions:begin"

func init() {
	commands = append(commands, command{
		name:    "add-hook",
		summary: "add bot-sessions check to the repository's pre-commit hook",
		tools:   []string{"git"},
		run:     runAddHook,
	})
}

func runAddHook(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions add-hook: unexpected argument %q\n", args[0])
		return 2
	}
	if !preflight("add-hook", stderr) {
		return 1
	}
	root, err := repoRoot()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions add-hook: %v\n", err)
		return 1
	}
	dir, err := hooksDir(root)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions add-hook: %v\n", err)
		return 1
	}
	line, err := installHook(root, filepath.Join(dir, "pre-commit"))
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions add-hook: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, line)
	return 0
}

// hooksDir asks Git where it runs hooks from, so the hook lands in
// core.hooksPath when that is set and in the shared folder of a linked worktree.
func hooksDir(root string) (string, error) {
	out, err := exec.Command("git", "-C", root, "rev-parse", "--git-path", "hooks").Output()
	if err != nil {
		return "", fmt.Errorf("finding the hooks folder: %v", err)
	}
	dir := filepath.FromSlash(strings.TrimSpace(string(out)))
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(root, dir)
	}
	return dir, nil
}

// installHook returns the line to print. The block goes right after the
// shebang so that the hook's own commands still run, even one that ends in exec.
func installHook(root, path string) (string, error) {
	name := displayPath(root, path)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", err
		}
		if err := createFile(path, []byte("#!/bin/sh\n"+hookBlock), 0o755); err != nil {
			return "", err
		}
		return "created " + name, nil
	}
	if err != nil {
		return "", err
	}
	// Git skips a hook without the executable bit, so the check would never
	// run. Making it executable would also start the hook's own commands, so
	// that choice stays with the repository's owner.
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			return "", err
		}
		if info.Mode().Perm()&0o111 == 0 {
			return "", fmt.Errorf("%s is not executable, so Git skips it; run chmod +x %s, then run add-hook again", name, name)
		}
	}
	text := string(data)
	if strings.Contains(text, hookBegin) {
		return name + " already runs bot-sessions check; nothing changed", nil
	}
	shebang, rest, found := strings.Cut(text, "\n")
	eol := "\n"
	if strings.HasSuffix(shebang, "\r") {
		eol = "\r\n"
		shebang = strings.TrimSuffix(shebang, "\r")
	}
	if !isShellShebang(shebang) {
		return "", fmt.Errorf("%s is not a sh script; add the bot-sessions check to it by hand (see README)", name)
	}
	if !found {
		rest = ""
	}
	block := strings.ReplaceAll(hookBlock, "\n", eol)
	if err := replaceFile(path, []byte(shebang+eol+block+rest)); err != nil {
		return "", err
	}
	return "added bot-sessions check to " + name, nil
}

func isShellShebang(line string) bool {
	fields := strings.Fields(strings.TrimPrefix(line, "#!"))
	if !strings.HasPrefix(line, "#!") || len(fields) == 0 {
		return false
	}
	shell := path.Base(fields[0])
	if shell == "env" && len(fields) > 1 {
		shell = fields[1]
	}
	return shell == "sh" || shell == "bash" || shell == "dash"
}

// displayPath shows a path inside the repository relative to its root, the
// way Git prints paths.
func displayPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}
