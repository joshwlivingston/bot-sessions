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
	"github.com/spf13/cobra"
)

const waitSynopsis = "bot-sessions wait [--all] [--timeout DURATION] [N|draft-K]..."

func newWaitCmd(e *env) *cobra.Command {
	var opts waitOptions
	const summary = "wait until a session is ready for the next step"
	cmd := &cobra.Command{
		Use:   strings.TrimPrefix(waitSynopsis, "bot-sessions "),
		Short: summary,
		Long: summary + `

Name each session by its issue number N, or a draft session by its label, such as draft-1. A range FIRST:LAST, such as 395:400, names every recorded session whose issue number is from FIRST to LAST. Without arguments, wait watches every recorded session. wait returns as soon as one session is ready, or with --all when every one is. Each ready session prints one line, such as "#75 plan session is ready".

A session is ready when it has finished its step's work and ended its turn without a question:

  draft    the session filed its issue
  plan     the session showed a plan
  build    every roborev review on the branch is closed
  review   the branch's pull request is merged

A session stays ready until it gets another message. wait sends no notifications.

wait exits 0 when the sessions are ready. It exits 1 on a usage error, a named session that isn't running, a timeout, Ctrl+C, or a session that ended before it became ready.`,
		Annotations: map[string]string{usageExitAnnotation: "1"},
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runWait(opts, args, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVarP(&opts.all, "all", "a", false, "wait until every named session is ready")
	cmd.Flags().DurationVar(&opts.timeout, "timeout", 0, "give up after `DURATION`, such as 30m; without it, wait has no limit")
	return cmd
}

type waitOptions struct {
	all     bool
	timeout time.Duration
}

// usageExitAnnotation holds the exit code that run uses for a command's
// usage errors, in place of 2.
const usageExitAnnotation = "usageExit"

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
		return fail("--timeout is %s; give a positive duration", opts.timeout)
	}
	// wait's exit code 0 means a session is ready, so a declined range
	// exits 1 too.
	var items issuerange.Selection
	for _, a := range args {
		r, isRange, err := issuerange.Parse(a)
		n, numErr := strconv.Atoi(a)
		switch {
		case err != nil:
			return fail("%v\nusage: %s", err, waitSynopsis)
		case isRange:
			items = append(items, issuerange.Item{Range: r})
		case issuerange.IsDraftLabel(a):
			items = append(items, issuerange.Item{Label: a})
		case numErr != nil || n < 1:
			return fail("%q is neither an issue number nor a draft label such as draft-1\nusage: %s", a, waitSynopsis)
		default:
			items = append(items, issuerange.Item{Number: n})
		}
	}
	s := selector{name: "wait", usage: "usage: " + waitSynopsis, what: "recorded session", lookup: (*env).recordedRangeIssues, kinds: kindFlags{issuesOnly: true}}
	sel, _, ok := e.expandRanges(s, items, stdout, stderr)
	if !ok {
		return 1
	}
	args = sel.labels
	for _, n := range sel.issues {
		args = append(args, strconv.Itoa(n))
	}
	records, err := e.loadSessions()
	if err != nil {
		return fail("%v", err)
	}
	var sessions []*waited
	add := func(r sessionRecord) {
		if !slices.ContainsFunc(sessions, func(s *waited) bool { return e.samePath(s.worktree, r.Worktree) }) {
			sessions = append(sessions, &waited{worktree: r.Worktree, label: r.label(), mode: r.Mode})
		}
	}
	for _, a := range args {
		i := slices.IndexFunc(records, func(r sessionRecord) bool {
			return r.known() && (r.label() == a || r.label() == "#"+a)
		})
		label := a
		if !issuerange.IsDraftLabel(a) {
			label = "#" + a
		}
		if i < 0 {
			return fail("%s has no recorded session", label)
		}
		if !records[i].Ready && !e.sessionRunning(records[i]) {
			return fail("%s has no running session", label)
		}
		add(records[i])
	}
	if len(args) == 0 {
		for _, r := range records {
			if r.known() {
				add(r)
			}
		}
		if len(sessions) == 0 {
			return fail("no sessions are recorded")
		}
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
			i := slices.IndexFunc(records, func(r sessionRecord) bool { return e.samePath(r.Worktree, s.worktree) })
			// A worktree's next session, such as a build session after
			// its plan session, replaces the record.
			if i >= 0 {
				s.mode = records[i].Mode
			}
			switch {
			case s.printed:
				done++
			case i >= 0 && records[i].Ready:
				fmt.Fprintf(stdout, "%s %s session is ready\n", s.label, s.mode)
				s.printed = true
				printed++
				done++
			case i < 0 || !e.sessionRunning(records[i]):
				if opts.all {
					return fail("%s %s session ended before it became ready", s.label, s.mode)
				}
				ended++
			}
		}
		switch {
		case !opts.all && printed > 0, done == len(sessions):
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
