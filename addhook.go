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

	"github.com/spf13/cobra"
)

//go:embed hook.sh
var hookBlock string

const hookBegin = "# bot-sessions:begin"

// hookCommand is the line between the markers in hookBlock.
func hookCommand() string {
	return strings.Split(strings.TrimSpace(hookBlock), "\n")[1]
}

func newAddHookCmd() *cobra.Command {
	return &cobra.Command{
		Use:         "add-hook",
		Short:       "add bot-sessions check to the repository's pre-commit hook",
		Annotations: toolsAnnotation("git"),
		RunE:        runE(runAddHook),
	}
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
		marked, err := markExecutable(root, path)
		if err != nil {
			return "", err
		}
		if marked {
			return "created " + name + " and marked it executable for Git", nil
		}
		return "created " + name, nil
	}
	if err != nil {
		return "", err
	}
	mode, why, fix, err := skippedHook(root, path)
	if err != nil {
		return "", err
	}
	if why != "" {
		return "", fmt.Errorf("%s; run %s, then run add-hook again", why, fix)
	}
	// An untracked hook is marked on every run, so a marking that failed after
	// the hook was written is retried.
	markUntracked := func() (bool, error) {
		if mode != "" {
			return false, nil
		}
		return markExecutable(root, path)
	}
	text := string(data)
	if strings.Contains(text, hookBegin) {
		marked, err := markUntracked()
		if err != nil {
			return "", err
		}
		if marked {
			return name + " already runs bot-sessions check; marked it executable for Git", nil
		}
		return name + " already runs bot-sessions check; nothing changed", nil
	}
	shebang, rest, found := strings.Cut(text, "\n")
	eol := "\n"
	if strings.HasSuffix(shebang, "\r") {
		eol = "\r\n"
		shebang = strings.TrimSuffix(shebang, "\r")
	}
	if !isShellShebang(shebang) {
		return "", fmt.Errorf("%s is not a sh script; add this line to it by hand:\n%s", name, hookCommand())
	}
	if !found {
		rest = ""
	}
	block := strings.ReplaceAll(hookBlock, "\n", eol)
	if err := replaceFile(path, []byte(shebang+eol+block+rest)); err != nil {
		return "", err
	}
	marked, err := markUntracked()
	if err != nil {
		return "", err
	}
	if marked {
		return "added bot-sessions check to " + name + " and marked it executable for Git", nil
	}
	return "added bot-sessions check to " + name, nil
}

// skippedHook says why Git skips the existing hook at path, with the command
// that fixes it. why is empty when Git runs the hook. mode is the hook's mode
// in Git's index.
func skippedHook(root, path string) (mode, why, fix string, err error) {
	name := displayPath(root, path)
	// Git skips a hook without the executable bit, so the check would never
	// run. Making it executable would also start the hook's own commands, so
	// that choice stays with the repository's owner.
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			return "", "", "", err
		}
		if info.Mode().Perm()&0o111 == 0 {
			return "", name + " is not executable, so Git skips it", "chmod +x " + name, nil
		}
	}
	mode, err = indexMode(root, path)
	if err != nil {
		return "", "", "", err
	}
	if mode == "100644" {
		return mode, name + " is tracked without the executable bit, so Git skips it in other clones", "git update-index --chmod=+x " + name, nil
	}
	return mode, "", "", nil
}

// markExecutable records the executable bit in the index for a hook in a
// folder the repository tracks. Without it, a hook committed from Windows or
// with core.fileMode=false gets mode 100644, and Git skips it in every clone.
// The entry is intent-to-add, so the hook's content is staged only when the
// owner runs git add.
func markExecutable(root, path string) (bool, error) {
	rel, ok := workTreePath(root, path)
	if !ok {
		return false, nil
	}
	err := exec.Command("git", "-C", root, "check-ignore", "-q", "--", rel).Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return false, nil
	case !errors.As(err, &exit) || exit.ExitCode() != 1:
		return false, fmt.Errorf("checking whether Git ignores %s: %v", rel, err)
	}
	if out, err := exec.Command("git", "-C", root, "add", "-N", "--chmod=+x", "--", rel).CombinedOutput(); err != nil {
		return false, fmt.Errorf("marking %s executable for Git: %v: %s", rel, err, strings.TrimSpace(string(out)))
	}
	return true, nil
}

// workTreePath returns the path relative to root, in Git's form, when the
// path sits in the work tree outside .git.
func workTreePath(root, path string) (string, bool) {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	if strings.HasPrefix(rel, ".git/") {
		return "", false
	}
	return rel, true
}

// indexMode returns the mode Git's index records for the path, or "" when the
// path is untracked or outside the work tree. Git checks out a hook with mode
// 100644 without the executable bit in every clone.
func indexMode(root, path string) (string, error) {
	rel, ok := workTreePath(root, path)
	if !ok {
		return "", nil
	}
	out, err := exec.Command("git", "-C", root, "ls-files", "-s", "--", rel).Output()
	if err != nil {
		return "", fmt.Errorf("reading Git's index for %s: %v", rel, err)
	}
	mode, _, _ := strings.Cut(string(out), " ")
	return mode, nil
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
