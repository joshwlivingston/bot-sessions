package main

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

func newBuildCmd(e *env) *cobra.Command {
	var all bool
	var kinds kindFlags
	const summary = "approve the plan and open the build session for each named issue, or for every plan session with --all"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(buildSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + buildHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev", "claude", "wt", "tmux"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runBuild(all, kinds, args, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "approve and continue every recorded plan session")
	addKindFlags(cmd.Flags(), &kinds)
	addClaudeArgsFlag(cmd, e)
	return cmd
}

const buildSynopsis = "bot-sessions build (--all | N...)"

const buildHelp = selectionHelp + " " + prClosesHelp + " --all names every recorded plan session. build runs bot-sessions approve on the named issues, then bot-sessions continue on each issue that approve accepted. Run inside the plan session that it replaces, build approves the plan, waits for the session's turn to end, ends the session, and then continues the issue in the session's tab."

const buildUsage = "usage: " + buildSynopsis

func (e *env) runBuild(all bool, kinds kindFlags, args []string, stdout, stderr io.Writer) int {
	sel, code, ok := e.selectIssues(planSelector("build", buildUsage, kinds), all, args, stdout, stderr)
	if !ok {
		return code
	}
	issues, all := sel.issues, sel.all
	if err := e.build(issues, all, true, sel.lookupErr, stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions build: %v\n", err)
		return 1
	}
	return 0
}

// build approves the plan of each issue's plan session, or of every plan
// session with all, and opens the build sessions. With ask false, it skips
// the opt-in question. earlier is an error from before build, which it
// reports with its own.
func (e *env) build(issues []int, all, ask bool, earlier error, stdout io.Writer) error {
	missing, err := e.approve(issues, all, false, stdout)
	if err != nil {
		return errors.Join(earlier, err)
	}
	// approve already reported each issue without a plan session.
	issues = slices.DeleteFunc(issues, func(n int) bool { return slices.Contains(missing, n) })
	if !all && len(issues) == 0 {
		return earlier
	}
	return e.continueSessions(issues, all, ask, earlier, stdout)
}
