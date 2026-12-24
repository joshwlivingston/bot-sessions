package main

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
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
			sel, err := issuerange.ParseArgs(args, true)
			if err == nil && (len(sel) != 1 || sel[0].IsRange()) {
				err = errors.New("name one issue or draft session")
			}
			if err != nil || len(args) != 1 {
				if err != nil {
					fmt.Fprintf(stderr, "bot-sessions attach: %v\n", err)
				}
				fmt.Fprintln(stderr, "usage: "+attachSynopsis)
				return 2
			}
			name := sel[0].Label
			if name == "" {
				name = fmt.Sprintf("#%d", sel[0].Number)
			}
			return e.runAttach(name, stderr)
		}),
		Annotations: withoutApproval(nil),
	}
}

// runAttach attaches to the session that name labels, such as #12 or
// draft-1.
func (e *env) runAttach(name string, stderr io.Writer) int {
	records, err := e.loadSessions()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions attach: %v\n", err)
		return 1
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
