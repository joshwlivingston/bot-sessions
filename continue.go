package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
)

func newContinueCmd(e *env) *cobra.Command {
	var all bool
	var kinds kindFlags
	const summary = "open a build session for each plan session whose plan is saved, or for every one with --all"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(continueSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + continueHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev", "claude", "wt", "tmux"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runContinue(all, kinds, args, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "continue every recorded plan session whose plan is saved")
	addKindFlags(cmd.Flags(), &kinds)
	addClaudeArgsFlag(cmd, e)
	return cmd
}

const continueSynopsis = "bot-sessions continue (--all | N...)"

const continueUsage = "usage: " + continueSynopsis

const continueHelp = selectionHelp + " " + prClosesHelp + " --all names every recorded plan session."

func (e *env) runContinue(all bool, kinds kindFlags, args []string, stdout, stderr io.Writer) int {
	sel, code, ok := e.selectIssues(planSelector("continue", continueUsage, kinds), all, args, stdout, stderr)
	if !ok {
		return code
	}
	issues, all, lookupErr := sel.issues, sel.all, sel.lookupErr
	err := lookupErr
	if all || len(issues) > 0 || lookupErr == nil {
		err = e.continueSessions(issues, all, true, lookupErr, stdout)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions continue: %v\n", err)
		return 1
	}
	return 0
}
