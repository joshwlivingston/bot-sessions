package main

import (
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

func newSessionsCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:         "sessions",
		Short:       "show each session that bot-sessions opened, its issue's state and its process",
		Annotations: withoutApproval(toolsAnnotation("git", "gh")),
		RunE:        runE(e.runSessions),
	}
}

func (e *env) runSessions(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions sessions: unexpected argument %q\n", args[0])
		return 2
	}
	if !e.preflight("sessions", stderr) {
		return 1
	}
	if err := e.showSessions(stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "bot-sessions sessions: %v\n", err)
		return 1
	}
	return 0
}

func (e *env) showSessions(stdout, stderr io.Writer) error {
	worktrees, err := e.git.WorktreePaths(e.dir)
	if err != nil {
		return err
	}
	records, err := e.loadSessions()
	if err != nil {
		return err
	}
	// The records are local, so the table prints without GitHub.
	states, err := e.issueStates(filepath.FromSlash(worktrees[0]), records)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions sessions: issue states are unknown: %v\n", err)
	}
	e.writeSessionsTable(stdout, filepath.FromSlash(worktrees[0]), records, states)
	return nil
}

func (e *env) writeSessionsTable(w io.Writer, root string, records []session.Session, states map[int]string) {
	if len(records) == 0 {
		fmt.Fprintln(w, "no recorded sessions")
		return
	}
	sort.SliceStable(records, func(i, j int) bool {
		if records[i].Issue != records[j].Issue {
			return records[i].Issue < records[j].Issue
		}
		return records[i].Mode < records[j].Mode
	})
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ISSUE\tMODE\tAGENT\tISSUE STATE\tPROCESS\tWORKTREE")
	for _, r := range records {
		state := strings.ToLower(states[r.Issue])
		switch {
		case !r.HasIssue():
			state = "-"
		case state == "":
			state = "unknown"
		}
		mode := r.Mode
		if mode == "" {
			mode = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Label(), mode, recordedAgent(r.Agent), state, e.processState(r), displayPath(root, r.Worktree))
	}
	tw.Flush()
	for _, r := range records {
		if r.Error != "" && !r.Closing() {
			fmt.Fprintf(w, "%s: %s\n", strings.TrimSpace(r.Label()+" "+r.Mode), r.Error)
		}
	}
}

func (e *env) processState(r session.Session) string {
	switch {
	case r.Closing():
		return "closing"
	case r.Error != "":
		return "failed"
	case r.WrapperPID == 0 && time.Since(r.Started) < startGrace:
		return "starting"
	case e.sessionRunning(r):
		return "running"
	default:
		return "ended"
	}
}

// displayPath shows a path inside the repository relative to its root, the
// way Git prints paths.
func displayPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}
