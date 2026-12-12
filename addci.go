package main

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
)

//go:embed ci.yml
var workflowTemplate []byte

const workflowFile = ".github/workflows/bot-sessions.yml"

func newAddCICmd() *cobra.Command {
	return &cobra.Command{
		Use:         "add-ci",
		Short:       "add a GitHub Actions workflow that runs bot-sessions check",
		Annotations: toolsAnnotation("git"),
		RunE:        runE(runAddCI),
	}
}

func runAddCI(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions add-ci: unexpected argument %q\n", args[0])
		return 2
	}
	if !preflight("add-ci", stderr) {
		return 1
	}
	root, err := repoRoot()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions add-ci: %v\n", err)
		return 1
	}
	line, err := writeWorkflow(root)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions add-ci: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, line)
	return 0
}

// writeWorkflow returns the line to print. A workflow file that already exists
// may hold the repository's own edits, so it stays as it is.
func writeWorkflow(root string) (string, error) {
	path := filepath.Join(root, filepath.FromSlash(workflowFile))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	err := createFile(path, workflowTemplate, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return workflowFile + " already exists; nothing changed", nil
	}
	if err != nil {
		return "", err
	}
	return "created " + workflowFile, nil
}
