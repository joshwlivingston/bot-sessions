// Package gittest runs a test binary's git commands without the developer's
// Git configuration. A global or system setting, such as commit.gpgsign or
// core.hooksPath, or a variable such as GIT_DIR from a Git hook, would
// otherwise change what the tests' git commands do. Each TestMain of a
// package whose tests run git calls Run.
package gittest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Run isolates git from the developer's configuration, then calls run and
// returns its exit code. It returns 1 when the isolation fails.
func Run(run func() int) int {
	cleanup, err := isolate()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gittest:", err)
		return 1
	}
	defer cleanup()
	return run()
}

// isolate points git's global configuration at a file without the developer's
// settings, turns off the system configuration, and unsets the variables that
// name a repository.
// Child processes inherit the environment, so the git that bot-sessions and
// helper processes run is isolated too. HOME stays as it is, because it also
// locates the Go cache and the roborev and Claude Code folders.
func isolate() (cleanup func(), err error) {
	dir, err := os.MkdirTemp("", "gittest-")
	if err != nil {
		return nil, err
	}
	cleanup = func() { os.RemoveAll(dir) }
	global := filepath.Join(dir, "gitconfig")
	// Without these settings, git reads the ignore and attributes files in
	// the developer's XDG_CONFIG_HOME. The named files don't exist. Quotes
	// keep a # or ; in the temporary folder from starting a comment.
	missing := filepath.ToSlash(filepath.Join(dir, "missing"))
	config := fmt.Sprintf("[core]\n\texcludesFile = \"%s\"\n\tattributesFile = \"%s\"\n", missing, missing)
	if err := os.WriteFile(global, []byte(config), 0o644); err != nil {
		cleanup()
		return nil, err
	}
	// GIT_CONFIG_GLOBAL needs git 2.32 or later.
	os.Setenv("GIT_CONFIG_GLOBAL", global)
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	out, err := exec.Command("git", "rev-parse", "--local-env-vars").Output()
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("git rev-parse --local-env-vars: %w", err)
	}
	for _, name := range strings.Fields(string(out)) {
		os.Unsetenv(name)
	}
	return cleanup, nil
}
