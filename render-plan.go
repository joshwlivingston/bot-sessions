package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/planform"
	"github.com/spf13/cobra"
)

const renderPlanSynopsis = "bot-sessions render-plan N"

const renderPlanUsage = "usage: " + renderPlanSynopsis

const renderPlanHelp = `A plan session writes issue N's plan form to plans/N.json in the main worktree, then runs render-plan N. render-plan checks the form, writes the rendered plan to plans/N.draft.md, and prints it. The form holds the branch and the ordered steps. Each step has a title, and at least one bullet in do and in verify:

  {
    "branch": "feat/csv-export",
    "steps": [
      {"title": "Add the CSV writer", "do": ["..."], "verify": ["..."]}
    ]
  }

Each bullet and title is one line. On an invalid form, render-plan names each field to fix, exits 1, and leaves plans/N.draft.md as it is.`

func newRenderPlanCmd(e *env) *cobra.Command {
	const summary = "check issue N's plan form and render it as the plan draft"
	return &cobra.Command{
		Use:         strings.TrimPrefix(renderPlanSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + renderPlanHelp,
		Annotations: withoutApproval(toolsAnnotation("git")),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runRenderPlan(args, stdout, stderr)
		}),
	}
}

func (e *env) runRenderPlan(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, renderPlanUsage)
		return 2
	}
	n, err := strconv.Atoi(args[0])
	if err != nil || n < 1 {
		fmt.Fprintln(stderr, renderPlanUsage)
		return 2
	}
	root, err := e.startRoot()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions render-plan: %v\n", err)
		return 1
	}
	draft, err := renderedPlan(root, n)
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		fmt.Fprintf(stderr, "bot-sessions render-plan: %v\n", err)
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions render-plan: %s is invalid:\n%v\n", planFormFile(n), err)
		return 1
	}
	path := filepath.Join(root, filepath.FromSlash(draftFile(n)))
	if err := writeFileAtomic(filepath.Dir(path), filepath.Base(path), draft); err != nil {
		fmt.Fprintf(stderr, "bot-sessions render-plan: %v\n", err)
		return 1
	}
	stdout.Write(draft)
	return 0
}

// renderedPlan is the rendering of issue n's plan form in root, the main
// worktree.
func renderedPlan(root string, n int) ([]byte, error) {
	f, err := planform.Load(filepath.Join(root, filepath.FromSlash(planFormFile(n))))
	if err != nil {
		return nil, err
	}
	return planform.Render(n, f), nil
}
