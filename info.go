package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
	"github.com/spf13/cobra"
)

func newInfoCmd(e *env) *cobra.Command {
	var opts infoOptions
	const summary = "print an issue or a pull request from the local copy of GitHub"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(infoUsage, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + infoHelp,
		Annotations: withoutApproval(nil),
	}
	cmd.RunE = runE(func(args []string, stdout, stderr io.Writer) int {
		return e.runInfo(opts, args, stdout, stderr)
	})
	flags := cmd.Flags()
	flags.BoolVar(&opts.logFailed, "log-failed", false, "for a pull request, also print the saved log of each failed CI run on its head")
	flags.BoolVarP(&opts.watch, "watch", "w", false, "for a pull request, wait until CI on its head has finished, then print it")
	return cmd
}

const infoUsage = "bot-sessions info [--log-failed] [--watch] N"

// infoCommand is the command line that prints pull request pr, for the main
// worktree root.
func infoCommand(root string, pr int) string {
	return fmt.Sprintf("bot-sessions -C %s info %d", shellQuote(root), pr)
}

const infoHelp = `N is an issue or pull request number in this repository.

For an issue, info prints its title, state, numeric id, labels, parent, blockers and sub-issues with their states, its body, and its comments. For a pull request, info prints its title, state, numeric id, labels, head branch and commit, base branch, whether it merges without conflicts, the issues that it closes with their states, its body, its comments, each CI check on its head, and a line that says whether CI on the head passed, failed, is running, or has no checks.

--watch waits until the head has at least one check and none is running. info then exits 0 when CI passed, and 1 when a check failed or on Ctrl+C.

info reads only the local copy of GitHub and the files in the clone, and starts no other program. The background refresh reads GitHub. info exits 2 on a usage error, and 1 when the local copy lacks N.`

type infoOptions struct {
	logFailed, watch bool
}

// infoView is what info reads from the copy in one snapshot.
type infoView struct {
	repo ghcopy.Repo
	it   ghcopy.Item
	ok   bool
	// logs holds the saved log of each failed run on a pull request's head,
	// by run id.
	logs       map[string]string
	generation int64
	// refreshError is the message of the repository's last failed refresh.
	refreshError string
}

func (e *env) runInfo(opts infoOptions, args []string, stdout, stderr io.Writer) int {
	e.localOnly = true
	usage := func(msg string) int {
		fmt.Fprintf(stderr, "bot-sessions info: %s\nusage: %s\n", msg, infoUsage)
		return 2
	}
	if len(args) != 1 {
		return usage("needs one issue or pull request number")
	}
	n, err := strconv.Atoi(strings.TrimPrefix(args[0], "#"))
	if err != nil || n < 1 {
		return usage(fmt.Sprintf("%q is not an issue or pull request number", args[0]))
	}
	root, err := e.startRoot()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions info: %v\n", err)
		return 1
	}
	read := func() (infoView, error) {
		return withCopy(e, root, e.upstreamRemote(root), func(db *ghcopy.DB, r ghcopy.Repo) (infoView, error) {
			return readInfo(db, r, n)
		})
	}
	v, err := read()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions info: %v\n", err)
		return 1
	}
	if !v.ok {
		fmt.Fprintf(stderr, "bot-sessions info: the local copy of %s lacks #%d; the background refresh reads it at its next pass\n", v.repo, n)
		return 1
	}
	if !v.it.IsPR {
		switch {
		case opts.logFailed:
			return usage(fmt.Sprintf("--log-failed needs a pull request, and #%d is an issue", n))
		case opts.watch:
			return usage(fmt.Sprintf("--watch needs a pull request, and #%d is an issue", n))
		}
		writeIssueInfo(stdout, v.it, v.repo.Name)
		return 0
	}
	if opts.watch {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		if v, err = e.watchInfo(ctx, v, read, opts.logFailed); err != nil {
			if ctx.Err() == nil {
				fmt.Fprintf(stderr, "bot-sessions info: %v\n", err)
			}
			return 1
		}
	}
	writePRInfo(stdout, v.it, v.repo.Name)
	if opts.logFailed {
		writeFailedLogs(stdout, v)
	}
	if opts.watch {
		if _, failed := v.it.Head.CI(); len(failed) > 0 {
			return 1
		}
	}
	return 0
}

// watchInfo rereads the copy each time its generation changes, until the
// pull request's head has a check and none is running. With logs, it also
// waits until the copy holds the log of each failed run, or until a refresh
// fails, because the refresh reads the logs after it saves the checks.
func (e *env) watchInfo(ctx context.Context, v infoView, read func() (infoView, error), logs bool) (infoView, error) {
	tick := e.copyTick
	if tick <= 0 {
		tick = time.Second
	}
	done := func(v infoView) bool {
		if running, _ := v.it.Head.CI(); len(v.it.Head.Checks) == 0 || len(running) > 0 {
			return false
		}
		// The refresh reads logs only for open pull requests.
		return !logs || v.it.State != "OPEN" || len(v.logs) == len(ghcopy.FailedRuns(v.it.Head)) || v.refreshError != ""
	}
	for !done(v) {
		if !e.sleep(ctx, tick) {
			return v, ctx.Err()
		}
		next, err := read()
		if err != nil {
			return v, err
		}
		if next.generation != v.generation && next.ok {
			v = next
		}
	}
	return v, nil
}

// readInfo reads item n of r, and the saved log of each failed run on a
// pull request's head. A log of an earlier attempt of the run counts as
// missing.
func readInfo(db *ghcopy.DB, r ghcopy.Repo, n int) (infoView, error) {
	v := infoView{repo: r, logs: map[string]string{}}
	var err error
	if v.generation, err = db.Generation(); err != nil {
		return v, err
	}
	if v.it, v.ok, err = db.Item(r, n); err != nil || !v.ok || !v.it.IsPR {
		return v, err
	}
	state, _, err := db.State(r)
	if err != nil {
		return v, err
	}
	v.refreshError = state.Error
	for _, run := range ghcopy.FailedRuns(v.it.Head) {
		log, ok, err := db.Log(r, run.ID)
		if err != nil {
			return v, err
		}
		if ok && log.Attempt == run.Attempt {
			v.logs[run.ID] = log.Text
		}
	}
	return v, nil
}

// infoRef names an issue reference in the item's repository by number, and
// in another repository with OWNER/NAME too.
func infoRef(ref gh.IssueRef, repo string) string {
	name := ref.Repository.NameWithOwner
	if name == "" || strings.EqualFold(name, repo) {
		return fmt.Sprintf("#%d %s", ref.Number, ref.State)
	}
	return fmt.Sprintf("%s#%d %s", name, ref.Number, ref.State)
}

// writeInfoHeader writes the lines that issues and pull requests share.
func writeInfoHeader(w io.Writer, it ghcopy.Item) {
	fmt.Fprintf(w, "#%d %s\n", it.Number, it.Title)
	fmt.Fprintf(w, "State: %s\n", it.State)
	if it.ID != "" {
		fmt.Fprintf(w, "ID: %s\n", it.ID)
	}
	if len(it.Labels) > 0 {
		fmt.Fprintf(w, "Labels: %s\n", strings.Join(ghcopy.SortedLabels(it.Labels), ", "))
	}
}

// writeRefs writes a heading and one indented line for each reference.
func writeRefs(w io.Writer, heading string, refs []gh.IssueRef, repo string) {
	if len(refs) == 0 {
		return
	}
	fmt.Fprintf(w, "%s:\n", heading)
	for _, ref := range refs {
		fmt.Fprintf(w, "  %s\n", infoRef(ref, repo))
	}
}

// writeBody writes the body and each comment, oldest first, as gh issue
// view --comments orders them.
func writeBody(w io.Writer, it ghcopy.Item) {
	fmt.Fprintln(w)
	if body := strings.TrimRight(it.Body, "\n"); body != "" {
		fmt.Fprintln(w, body)
	} else {
		fmt.Fprintln(w, "No description provided.")
	}
	for _, c := range it.Comments {
		author := c.Author
		if author == "" {
			author = "ghost"
		}
		fmt.Fprintf(w, "\n--- %s commented at %s", author, c.CreatedAt.UTC().Format("2006-01-02 15:04 UTC"))
		if c.LastEditedAt != nil {
			fmt.Fprint(w, " (edited)")
		}
		fmt.Fprintf(w, "\n%s\n", strings.TrimRight(c.Body, "\n"))
	}
}

// writeIssueInfo writes issue it of repo, as OWNER/NAME.
func writeIssueInfo(w io.Writer, it ghcopy.Item, repo string) {
	writeInfoHeader(w, it)
	if it.Parent != nil {
		fmt.Fprintf(w, "Parent: %s\n", infoRef(*it.Parent, repo))
	}
	writeRefs(w, "Blocked by", it.BlockedBy, repo)
	writeRefs(w, "Sub-issues", it.SubIssues, repo)
	writeBody(w, it)
}

// writePRInfo writes pull request it of repo, as OWNER/NAME.
func writePRInfo(w io.Writer, it ghcopy.Item, repo string) {
	writeInfoHeader(w, it)
	h := it.Head
	fmt.Fprintf(w, "Head: %s in %s\n", h.Branch, h.Repo)
	fmt.Fprintf(w, "Head commit: %s\n", h.SHA)
	fmt.Fprintf(w, "Base: %s\n", h.Base)
	fmt.Fprintf(w, "Mergeable: %s\n", h.Mergeable)
	writeRefs(w, "Closes", it.Closes, repo)
	writeBody(w, it)
	fmt.Fprintln(w)
	if len(h.Checks) > 0 {
		fmt.Fprintln(w, "Checks:")
		for _, c := range h.Checks {
			name := c.Name
			if c.Workflow != "" {
				name = c.Workflow + " / " + c.Name
			}
			result := c.State
			if c.Status != "" {
				result = strings.TrimSpace(c.Status + " " + c.Conclusion)
			}
			fmt.Fprintf(w, "  %s  %s  %s\n", name, result, c.URL)
		}
	}
	fmt.Fprintln(w, ciSummary(h))
}

// ciSummary says whether CI on the head passed, failed, is running, or has
// no checks.
func ciSummary(h gh.Head) string {
	running, failed := h.CI()
	switch {
	case len(h.Checks) == 0:
		return "CI on the head has no checks."
	case len(running) > 0 && len(failed) > 0:
		return fmt.Sprintf("CI on the head is running: %s. Failed so far: %s.", gh.CheckNames(running), gh.CheckNames(failed))
	case len(running) > 0:
		return fmt.Sprintf("CI on the head is running: %s.", gh.CheckNames(running))
	case len(failed) > 0:
		return fmt.Sprintf("CI on the head failed: %s.", gh.CheckNames(failed))
	}
	return "CI on the head passed."
}

// writeFailedLogs writes the saved log of each failed run on the head. A
// run with a check still running gets a line that says so.
func writeFailedLogs(w io.Writer, v infoView) {
	runs := ghcopy.FailedRuns(v.it.Head)
	finished := map[string]bool{}
	for _, run := range runs {
		finished[run.ID] = true
	}
	noted := map[string]bool{}
	_, failed := v.it.Head.CI()
	for _, c := range failed {
		if id := c.RunID(); id != "" && !finished[id] && !noted[id] {
			noted[id] = true
			fmt.Fprintf(w, "\nFailed run %s is still running; the background refresh saves its log after it finishes.\n", id)
		}
	}
	for _, run := range runs {
		log, ok := v.logs[run.ID]
		switch {
		case ok:
			fmt.Fprintf(w, "\nLog of failed run %s:\n%s\n", run.ID, strings.TrimRight(log, "\n"))
		case v.it.State != "OPEN":
			fmt.Fprintf(w, "\nThe local copy lacks the log of failed run %s; the background refresh saves logs only for open pull requests.\n", run.ID)
		default:
			fmt.Fprintf(w, "\nThe local copy lacks the log of failed run %s; the background refresh saves it at its next pass.\n", run.ID)
		}
	}
}
