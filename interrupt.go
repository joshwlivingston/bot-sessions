package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/spf13/cobra"
)

func newInterruptCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:         strings.TrimPrefix(interruptSynopsis, "bot-sessions "),
		Short:       "send Ctrl+C to a process's console",
		Hidden:      true,
		RunE:        runE(e.runInterrupt),
		Annotations: withoutApproval(nil),
	}
}

const interruptSynopsis = "bot-sessions interrupt PID"

// runInterrupt is a separate program because attaching to another console
// means leaving its own, which would cut off the prompts from the command that
// ends a session.
func (e *env) runInterrupt(args []string, stdout, stderr io.Writer) int {
	pid := 0
	if len(args) == 1 {
		pid, _ = strconv.Atoi(args[0])
	}
	if pid < 1 {
		fmt.Fprintln(stderr, "usage: "+interruptSynopsis)
		return 2
	}
	if err := runner.InterruptConsole(pid); err != nil {
		fmt.Fprintf(stderr, "bot-sessions interrupt: %v\n", err)
		return 1
	}
	return 0
}
