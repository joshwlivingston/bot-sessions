package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

func newInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:         "init",
		Short:       "adopt the current Git repository",
		Annotations: toolsAnnotation("git"),
		RunE:        runE(runInit),
	}
}

func runInit(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions init: unexpected argument %q\n", args[0])
		return 2
	}
	if !preflight("init", stderr) {
		return 1
	}
	changes, err := adopt()
	for _, c := range changes {
		fmt.Fprintln(stdout, c)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions init: %v\n", err)
		return 1
	}
	if len(changes) == 0 {
		fmt.Fprintln(stdout, "already adopted; nothing changed")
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
	// Every write is decided before any is made, so a failed check leaves the
	// repository as it was.
	var writes []fileWrite
	cfg, err := loadConfig(root)
	if errors.Is(err, fs.ErrNotExist) {
		cfg = defaultConfig
		writes = append(writes, fileWrite{name: configFile, data: cfg.marshal(), create: true})
	} else if err != nil {
		return nil, err
	}
	w, err := agentsWrite(root, rulesParamsFor(root, cfg, "main"))
	if err != nil {
		return nil, err
	}
	if w != nil {
		writes = append(writes, *w)
	}
	w, err = claudeSettingsWrite(root)
	if err != nil {
		return nil, err
	}
	if w != nil {
		writes = append(writes, *w)
	}

	var changes []string
	for _, w := range writes {
		if err := w.apply(root); err != nil {
			return changes, err
		}
		changes = append(changes, w.change())
	}
	return changes, nil
}

const agentsFile = "AGENTS.md"

const projectSection = "## This project\n\nRules for this repository go in this section.\n"

// agentsWrite returns nil when AGENTS.md already has a rules block. Updating
// an existing block is the sync command's job.
func agentsWrite(root string, p rulesParams) (*fileWrite, error) {
	old, err := os.ReadFile(filepath.Join(root, agentsFile))
	if errors.Is(err, fs.ErrNotExist) {
		data := rulesBlock(version, p) + "\n" + projectSection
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
	block := rulesBlock(version, p) + "\n"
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

// fileWrite is one file in the repository that init creates or rewrites.
type fileWrite struct {
	name   string
	data   []byte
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
	if !w.create {
		return replaceFile(path, w.data)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return createFile(path, w.data, 0o644)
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

// replaceFile writes data to a temporary file beside path and renames it over
// path, so a failed write leaves the old text in place. It keeps the file's
// permission bits, and it rewrites a symlink's target instead of replacing the
// link. The new file belongs to whoever runs the command, breaks any hard
// links and loses extended attributes.
func replaceFile(path string, data []byte) (err error) {
	// EvalSymlinks reads every parent folder, which fails under a folder the
	// user can't list, so only a link is resolved.
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		if path, err = filepath.EvalSymlinks(path); err != nil {
			return err
		}
	}
	info, err = os.Stat(path)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Chmod(f.Name(), info.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
