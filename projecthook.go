package main

import (
	"io"

	"github.com/joshwlivingston/bot-sessions/internal/codex"
	"github.com/spf13/cobra"
)

func newProjectHookCmd(e *env) *cobra.Command {
	var root string
	cmd := &cobra.Command{
		Use:    "project-hook --root <folder>",
		Short:  "put a new Codex conversation in its repository's Codex project",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: runE(func(_ []string, stdout, _ io.Writer) int {
			_, _ = stdout.Write(codex.AssignPrompt(root, e.stdin))
			return 0
		}),
		Annotations: withoutApproval(nil),
	}
	cmd.Flags().StringVar(&root, "root", "", "the repository's main worktree")
	_ = cmd.MarkFlagRequired("root")
	return cmd
}
