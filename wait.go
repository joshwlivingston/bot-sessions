package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

const waitSynopsis = "bot-sessions wait [--any] [--timeout DURATION] (--all | N...)"

const waitUsage = "usage: " + waitSynopsis

func newWaitCmd(e *env) *cobra.Command {
	var opts waitOptions
	const summary = "wait until a session is ready for the next step"
	cmd := &cobra.Command{
		Use:   strings.TrimPrefix(waitSynopsis, "bot-sessions "),
		Short: summary,
		Long: summary + `

` + selectionHelp + ` A pull request number names the sessions of the issues in this repository that the pull request closes. N may also be a draft session's label, such as draft-1. A range names the recorded sessions in it, and the sessions of the pull requests in it. --all names every recorded session that is running or ready, draft sessions included.

wait returns when every named session is ready, or with --any as soon as one is. Each ready session prints one line, such as "#75 plan session is ready".

A session is ready when it has finished its step's work and ended its turn without a question:

  draft    the session filed its issues, or ended without filing one
  plan     the session showed a plan
  build    every roborev review on the branch is closed
  review   the branch's pull request is merged

A session stays ready until it gets another message. wait sends no notifications.

wait exits 0 when the sessions are ready. It exits 2 on a usage error. It exits 1 on a named session that isn't running, a timeout, Ctrl+C, a session that ended before it became ready, or a declined range.`,
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runWait(opts, args, stdout, stderr)
		}),
		Annotations: withoutApproval(nil),
	}
	cmd.Flags().BoolVarP(&opts.all, "all", "a", false, "wait on every running or ready recorded session")
	cmd.Flags().BoolVar(&opts.any, "any", false, "return as soon as one named session is ready")
	cmd.Flags().DurationVar(&opts.timeout, "timeout", 0, "give up after `DURATION`, such as 30m; without it, wait has no limit")
	addKindFlags(cmd.Flags(), &opts.kinds)
	return cmd
}

type waitOptions struct {
	all, any bool
	timeout  time.Duration
	kinds    kindFlags
}

// waitInterval is how often wait reads the records.
const waitInterval = time.Second

// waited is a session that wait watches, found by its worktree.
type waited struct {
	worktree, label, mode string
	printed               bool
}

func (e *env) runWait(opts waitOptions, args []string, stdout, stderr io.Writer) int {
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "bot-sessions wait: "+format+"\n", a...)
		return 1
	}
	if opts.timeout < 0 {
		fmt.Fprintf(stderr, "bot-sessions wait: --timeout is %s; give a positive duration\n%s\n", opts.timeout, waitUsage)
		return 2
	}
	s := selector{
		name: "wait", usage: waitUsage, labels: true, what: "recorded session",
		lookup: (*env).recordedRangeIssues, kinds: opts.kinds, recorded: true,
		candidates: func(e *env) ([]candidate, error) {
			// A stopped session that never became ready has nothing to
			// wait for.
			return recordCandidates(e, func(r session.Session) bool { return r.Ready() || e.sessionRunning(r) })
		},
	}
	sel, code, ok := e.selectIssues(s, opts.all, args, stdout, stderr)
	if !ok {
		// wait's exit code 0 means that the sessions are ready, so a
		// declined range, an empty pick or a missing session exits 1.
		return max(code, 1)
	}
	if sel.lookupErr != nil {
		return fail("%v", sel.lookupErr)
	}
	args = nil
	for _, n := range sel.issues {
		args = append(args, strconv.Itoa(n))
	}
	args = append(args, sel.labels...)
	records, err := e.loadSessions()
	if err != nil {
		return fail("%v", err)
	}
	var sessions []*waited
	add := func(r session.Session) {
		if !slices.ContainsFunc(sessions, func(s *waited) bool { return e.samePath(s.worktree, r.Worktree) }) {
			sessions = append(sessions, &waited{worktree: r.Worktree, label: r.Label(), mode: r.Mode})
		}
	}
	for _, a := range args {
		i := slices.IndexFunc(records, func(r session.Session) bool {
			return r.Known() && (r.Label() == a || r.Label() == "#"+a)
		})
		label := a
		if !issuerange.IsDraftLabel(a) {
			label = "#" + a
		}
		if i < 0 {
			return fail("%s has no recorded session", label)
		}
		if !records[i].Ready() && !e.sessionRunning(records[i]) {
			return fail("%s has no running session", label)
		}
		add(records[i])
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if opts.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.timeout)
		defer cancel()
	}
	tick := time.NewTicker(e.waitInterval)
	defer tick.Stop()
	for {
		records, err := e.loadSessions()
		if err != nil {
			return fail("%v", err)
		}
		printed, done, ended := 0, 0, 0
		for _, s := range sessions {
			i := slices.IndexFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, s.worktree) })
			// A worktree's next session, such as a build session after
			// its plan session, replaces the record.
			if i >= 0 {
				s.mode = records[i].Mode
			}
			switch {
			case s.printed:
				done++
			case i >= 0 && records[i].Ready():
				fmt.Fprintf(stdout, "%s %s session is ready\n", s.label, s.mode)
				s.printed = true
				printed++
				done++
			case i < 0 || !e.sessionRunning(records[i]):
				if !opts.any {
					return fail("%s %s session ended before it became ready", s.label, s.mode)
				}
				ended++
			}
		}
		switch {
		case opts.any && printed > 0, done == len(sessions):
			return 0
		case ended == len(sessions):
			return fail("every session ended before it became ready")
		}
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fail("timed out after %s", opts.timeout)
			}
			return fail("interrupted")
		case <-tick.C:
		}
	}
}
