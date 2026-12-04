package main

import (
	"bytes"
	_ "embed"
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
	res, err := adopt()
	for _, c := range res.changes {
		fmt.Fprintln(stdout, c)
	}
	for _, w := range res.warnings {
		fmt.Fprintln(stderr, "warning: "+w)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions init: %v\n", err)
		return 1
	}
	if len(res.changes) == 0 {
		fmt.Fprintln(stdout, "already adopted; nothing changed")
	}
	return 0
}

type adoptResult struct {
	changes  []string
	warnings []string
}

const (
	hooksDir     = ".githooks"
	preCommit    = hooksDir + "/pre-commit"
	hookCheckCmd = "bot-sessions check"
)

//go:embed templates/pre-commit
var preCommitHook string

// adopt sets up the repository that holds the working directory.
func adopt() (adoptResult, error) {
	var res adoptResult
	root, err := repoRoot()
	if err != nil {
		return res, err
	}
	// Every write is decided before any is made, so a failed check leaves the
	// repository as it was.
	hooksPath, err := gitOutput(root, "config", "--get", "core.hooksPath")
	if err != nil {
		hooksPath = ""
	}
	if hooksPath != "" && hooksPath != hooksDir {
		return res, fmt.Errorf("core.hooksPath is already set to %q; bot-sessions needs %q", hooksPath, hooksDir)
	}
	var writes []fileWrite
	if _, err := os.Stat(filepath.Join(root, configFile)); errors.Is(err, fs.ErrNotExist) {
		writes = append(writes, fileWrite{name: configFile, data: defaultConfig.marshal(), create: true})
	} else if err != nil {
		return res, err
	}
	w, err := agentsWrite(root)
	if err != nil {
		return res, err
	}
	if w != nil {
		writes = append(writes, *w)
	}
	w, err = hookWrite(root)
	if err != nil {
		return res, err
	}
	if w != nil {
		writes = append(writes, *w)
	}
	if hooksPath == "" {
		res.warnings, err = strandedHooks(root)
		if err != nil {
			return res, err
		}
	}

	for _, w := range writes {
		if err := w.apply(root); err != nil {
			return res, err
		}
		res.changes = append(res.changes, w.change())
	}
	if hooksPath == "" {
		if _, err := gitOutput(root, "config", "core.hooksPath", hooksDir); err != nil {
			return res, err
		}
		res.changes = append(res.changes, "set core.hooksPath to "+hooksDir)
	}
	return res, nil
}

// hookWrite returns nil when the pre-commit hook already runs the check.
func hookWrite(root string) (*fileWrite, error) {
	old, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(preCommit)))
	if errors.Is(err, fs.ErrNotExist) {
		return &fileWrite{name: preCommit, data: []byte(preCommitHook), perm: 0o755, create: true}, nil
	}
	if err != nil {
		return nil, err
	}
	if !strings.Contains(string(old), hookCheckCmd) {
		return nil, fmt.Errorf("%s exists and does not run the check; add this line to it: %s", preCommit, hookCheckCmd)
	}
	return nil, nil
}

// strandedHooks names the hooks in .git/hooks that stop running once
// core.hooksPath points elsewhere.
func strandedHooks(root string) ([]string, error) {
	dir, err := gitOutput(root, "rev-parse", "--path-format=absolute", "--git-path", "hooks")
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && !strings.HasSuffix(e.Name(), ".sample") {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	return []string{fmt.Sprintf(
		"Git stops running these hooks in %s: %s. Reinstall them into %s, for example with `roborev install-hook`.",
		filepath.ToSlash(dir), strings.Join(names, ", "), hooksDir)}, nil
}

func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(exitErr.Stderr)))
	}
	return strings.TrimSpace(string(out)), err
}

const agentsFile = "AGENTS.md"

const projectSection = "## This project\n\nRules for this repository go here.\n"

// agentsWrite returns nil when AGENTS.md already has a rules block. Updating
// an existing block is the sync command's job.
func agentsWrite(root string) (*fileWrite, error) {
	old, err := os.ReadFile(filepath.Join(root, agentsFile))
	if errors.Is(err, fs.ErrNotExist) {
		data := rulesBlock(version) + "\n" + projectSection
		return &fileWrite{name: agentsFile, data: []byte(data), create: true}, nil
	}
	if err != nil {
		return nil, err
	}
	_, err = findRulesBlock(string(old))
	if err == nil {
		return nil, nil
	}
	if err != errNoRulesBlock {
		return nil, fmt.Errorf("%s: %v", agentsFile, err)
	}
	block := rulesBlock(version) + "\n"
	if strings.Contains(string(old), "\r\n") {
		block = strings.ReplaceAll(block, "\n", "\r\n")
	}
	// A byte-order mark is only valid at the start of the file.
	bom := []byte("\xEF\xBB\xBF")
	rest, hasBOM := bytes.CutPrefix(old, bom)
	var data []byte
	if hasBOM {
		data = append(data, bom...)
	}
	data = append(append(data, block...), rest...)
	return &fileWrite{name: agentsFile, data: data, verb: "added shared rules to"}, nil
}

// fileWrite is one file that init creates or rewrites, relative to the root.
type fileWrite struct {
	name   string
	data   []byte
	perm   fs.FileMode
	create bool
	verb   string
}

func (w fileWrite) change() string {
	if w.create {
		return "created " + w.name
	}
	return w.verb + " " + w.name
}

func (w fileWrite) apply(root string) error {
	path := filepath.Join(root, filepath.FromSlash(w.name))
	perm := w.perm
	if perm == 0 {
		perm = 0o644
	}
	if !w.create {
		return os.WriteFile(path, w.data, perm)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return createFile(path, w.data, perm)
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

// createFile fails when path exists, so init never overwrites a file that
// appeared after its checks.
func createFile(path string, data []byte, perm fs.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
