package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func init() {
	commands = append(commands, command{
		name:    "init",
		summary: "adopt the current Git repository",
		run:     runInit,
	})
}

func runInit(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions init: unexpected argument %q\n", args[0])
		return 2
	}
	changes, err := adopt()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions init: %v\n", err)
		return 1
	}
	if len(changes) == 0 {
		fmt.Fprintln(stdout, "already adopted; nothing changed")
		return 0
	}
	for _, c := range changes {
		fmt.Fprintln(stdout, c)
	}
	return 0
}

// adopt sets up the repository that holds the working directory and returns
// one line per change.
func adopt() ([]string, error) {
	root, err := repoRoot()
	if err != nil {
		return nil, err
	}
	var changes []string
	created, err := writeIfMissing(filepath.Join(root, configFile), defaultConfig.marshal(), 0o644)
	if err != nil {
		return nil, err
	}
	if created {
		changes = append(changes, "created "+configFile)
	}
	return changes, nil
}

func repoRoot() (string, error) {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if errors.Is(err, exec.ErrNotFound) {
		return "", errors.New("git is not installed or not on PATH")
	}
	if err != nil {
		return "", errors.New("not inside a Git repository")
	}
	return strings.TrimSpace(string(out)), nil
}

func writeIfMissing(path string, data []byte, perm fs.FileMode) (bool, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return false, err
	}
	return true, f.Close()
}
