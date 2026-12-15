package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/spf13/cobra"
)

func newOptInCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:         "opt-in",
		Short:       "write the hooks that load the rules and the guard into every Claude session in this repository",
		Long:        "write the hooks that load the rules and the guard into every Claude session in this repository\n\nThe hooks go into .claude/settings.json, and every other setting in the file stays as it is. bot-sessions leaves the file uncommitted. Review it and commit it.",
		Annotations: toolsAnnotation("git"),
		RunE:        runE(e.runOptIn),
	}
}

func (e *env) runOptIn(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions opt-in: unexpected argument %q\n", args[0])
		return 2
	}
	if !e.preflight("opt-in", stderr) {
		return 1
	}
	root, err := git.Root(e.dir)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions opt-in: %v\n", err)
		return 1
	}
	changed, err := writeOptIn(root)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions opt-in: %v\n", err)
		return 1
	}
	if changed {
		fmt.Fprintf(stdout, "wrote %s; review and commit it\n", claude.SettingsFile)
	} else {
		fmt.Fprintf(stdout, "%s already holds the current hooks; nothing changed\n", claude.SettingsFile)
	}
	return 0
}

// writeOptIn adds the opt-in hooks to root's .claude/settings.json. It
// never stages the file, because the maintainer reviews it first.
func writeOptIn(root string) (changed bool, err error) {
	path := filepath.Join(root, filepath.FromSlash(claude.SettingsFile))
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	data, changed, err := claude.MergeProjectSettings(old, optInHooks(), isManagedHandler)
	if err != nil || !changed {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	return true, os.WriteFile(path, data, 0o644)
}
