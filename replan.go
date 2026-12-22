package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
)

func newReplanCmd(e *env) *cobra.Command {
	var reason string
	var kinds kindFlags
	const summary = "start each issue over in a new plan session, and close the old session"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(replanSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\nFor each issue, the command deletes plans/N.md and plans/N.json, recreates each worktree of the issue from the default branch, and discards the worktree's uncommitted files. Then it opens a plan session, which starts a new conversation with the reason in its first prompt. The new session's tab closes the old session before the new session starts, so a session can replan its own issue.\n\n" + selectionArgsHelp + " " + prClosesHelp,
		Annotations: withHandOff(toolsAnnotation("git", "gh", "roborev", "wt", "tmux")),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runReplan(reason, kinds, args, stdout, stderr)
		}),
	}
	cmd.Flags().StringVar(&reason, "reason", "", "add this reason for starting over to each new session's first prompt")
	addKindFlags(cmd.Flags(), &kinds)
	addAgentFlags(cmd, e)
	return cmd
}

const replanSynopsis = "bot-sessions replan [--reason TEXT] N..."

const replanUsage = "usage: " + replanSynopsis

// runReplan needs numbers because replan discards work, and one command
// line must start over only the issues that it names.
func (e *env) runReplan(reason string, kinds kindFlags, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintf(stderr, "bot-sessions replan: name at least one issue number or range\n%s\n", replanUsage)
		return 2
	}
	sel, code, ok := e.selectIssues(actionSelector("replan", kinds), false, args, stdout, stderr)
	if !ok {
		return code
	}
	if err := e.restart(sel.issues, "plan", reason, true, sel.lookupErr, stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions replan: %v\n", err)
		return 1
	}
	return 0
}
