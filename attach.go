package main

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

const attachSynopsis = "bot-sessions attach N|draft-N"

func newAttachCmd(e *env) *cobra.Command {
	const summary = "show a session in this terminal"
	return &cobra.Command{
		Use:   strings.TrimPrefix(attachSynopsis, "bot-sessions "),
		Short: summary,
		Long: summary + `

N is an issue number, and draft-N is a draft session's label, such as draft-1. Inside tmux, the terminal switches to the session. Elsewhere, attach shows the session until you detach. A session that failed to start shows its error. attach exits 1 when N lacks a running session. Run attach in a terminal, because it takes the terminal over.`,
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			if len(args) != 1 {
				fmt.Fprintln(stderr, "usage: "+attachSynopsis)
				return 2
			}
			return e.runAttach(args[0], stderr)
		}),
		Annotations: withoutApproval(nil),
	}
}

func (e *env) runAttach(label string, stderr io.Writer) int {
	records, err := e.loadSessions()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions attach: %v\n", err)
		return 1
	}
	name := "#" + label
	if n, err := strconv.Atoi(label); err != nil || n < 1 {
		name = label
	}
	i := slices.IndexFunc(records, func(r session.Session) bool { return r.Label() == name })
	if i < 0 {
		fmt.Fprintf(stderr, "%s has no running session\n", name)
		return 1
	}
	if err := e.newRunner(e).Attach(records[i].Name); err != nil {
		fmt.Fprintf(stderr, "bot-sessions attach: %v\n", err)
		return 1
	}
	return 0
}
