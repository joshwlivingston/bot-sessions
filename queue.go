package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
	"github.com/spf13/cobra"
)

func newQueueCmd(e *env) *cobra.Command {
	var opts queueOptions
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(queueSynopsis, "bot-sessions "),
		Short:       queueSummary,
		Long:        queueSummary + "\n\n" + queueHelp,
		Annotations: toolsAnnotation("git", "gh", "roborev", "claude", "wt", "tmux"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runQueue(opts, args, stdout, stderr)
		}),
	}
	flags := cmd.Flags()
	flags.BoolVarP(&opts.all, "all", "a", false, "queue every open issue without a recorded session that continue --all skips as blocked; with --remove, empty the queue")
	flags.BoolVarP(&opts.yes, "yes", "y", false, "with --all, queue the issues without asking")
	flags.BoolVar(&opts.remove, "remove", false, "take the named issues off the queue")
	return cmd
}

const queueSummary = "keep a list of blocked issues"

const queueHelp = `Each N is an issue number, a pull request number, or a range FIRST:LAST, such as 395:400, which names every issue and pull request numbered from FIRST to LAST. A range of more than 10 numbers asks before the command acts, when stdin is a terminal. ` + prClosesHelp + `

queue N... adds the issues to the queue and prints each one's open blockers and open sub-issues.

Without N, queue lists each queued issue with its open blockers and open sub-issues.

With --all, queue lists every open issue without a recorded session that bot-sessions continue --all skips as blocked, then asks once before it queues them. --yes skips the question.

With --remove, queue takes the named issues off the queue without asking. Each N is an issue number or a range, and a range takes off every queued issue in it. --remove --all empties the queue.`

const queueSynopsis = "bot-sessions queue [N... | --all [--yes] | --remove (N... | --all)]"

const queueUsage = "usage: " + queueSynopsis

const queueFile = "queue.json"

type queueOptions struct {
	all, yes, remove bool
}

// queueState is what queue.json holds.
type queueState struct {
	// Issues are the queued issues, sorted.
	Issues []int `json:"issues"`
}

func (e *env) runQueue(opts queueOptions, args []string, stdout, stderr io.Writer) int {
	usage := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "bot-sessions queue: "+format+"\n%s\n", append(a, queueUsage)...)
		return 2
	}
	switch {
	case opts.yes && !opts.all:
		return usage("--yes needs --all")
	case opts.yes && opts.remove:
		return usage("--yes can't be used with --remove")
	case opts.remove && opts.all && len(args) > 0:
		return usage("--all can't be used with numbers")
	case opts.remove && !opts.all && len(args) == 0:
		return usage("--remove needs at least one number or range, or --all")
	}
	if opts.remove {
		items, err := issuerange.ParseArgs(args, false)
		if err != nil {
			return usage("%v", err)
		}
		return e.dequeue(opts.all, items, stdout, stderr)
	}
	if !opts.all && len(args) == 0 {
		return e.listQueue(stdout, stderr)
	}
	s := selector{name: "queue", usage: queueUsage, ownAll: true}
	sel, code, ok := e.selectIssues(s, opts.all, args, stdout, stderr)
	if !ok {
		return code
	}
	if sel.all {
		return e.queueAll(opts.yes, stdout, stderr)
	}
	return e.enqueue(sel.issues, stdout, stderr)
}

// enqueue adds each issue to the queue and prints its line. A number that
// isn't an issue stays off the queue, and makes the exit code 1.
func (e *env) enqueue(issues []int, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
		return 1
	}
	if len(issues) == 0 {
		return 0
	}
	root, err := e.startRoot()
	if err != nil {
		return fail(err)
	}
	records, err := e.loadSessions()
	if err != nil {
		return fail(err)
	}
	facts, missing, repo, err := e.loadStageFacts(root, issues, records, nil)
	if err != nil {
		return fail(err)
	}
	code := 0
	for _, n := range missing {
		fmt.Fprintf(stderr, "bot-sessions queue: #%d isn't an issue in %s\n", n, repo)
		code = 1
	}
	added := slices.DeleteFunc(slices.Clone(issues), func(n int) bool { return slices.Contains(missing, n) })
	if len(added) == 0 {
		return code
	}
	if err := e.addToQueue(added); err != nil {
		return fail(err)
	}
	slices.Sort(added)
	for _, n := range added {
		fmt.Fprintln(stdout, queueLine(n, facts[n]))
	}
	return code
}

// queueAll queues every open issue without a recorded session that
// continue --all skips as blocked. It lists them and asks once, unless yes
// is set.
func (e *env) queueAll(yes bool, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
		return 1
	}
	root, err := e.startRoot()
	if err != nil {
		return fail(err)
	}
	records, err := e.loadSessions()
	if err != nil {
		return fail(err)
	}
	work, err := e.loadRepo(e, context.Background(), root, e.upstreamRemote(root))
	if err != nil {
		return fail(err)
	}
	var numbers []int
	for _, is := range work.Issues {
		numbers = append(numbers, is.Number)
	}
	slices.Sort(numbers)
	var issues []int
	if len(numbers) > 0 {
		facts, _, _, err := e.loadStageFacts(root, numbers, records, &work)
		if err != nil {
			return fail(err)
		}
		for _, n := range numbers {
			if f, found := facts[n]; found && waiting(f) {
				issues = append(issues, n)
				fmt.Fprintln(stdout, queueLine(n, f))
			}
		}
	}
	if len(issues) == 0 {
		fmt.Fprintln(stdout, "found no blocked issue without a recorded session")
		return 0
	}
	if !yes && !newConfirm(e.stdin, stdout)(fmt.Sprintf("Queue %d issues?", len(issues))) {
		fmt.Fprintln(stdout, "queued no issue")
		return 0
	}
	if err := e.addToQueue(issues); err != nil {
		return fail(err)
	}
	return 0
}

// listQueue prints each queued issue's line.
func (e *env) listQueue(stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
		return 1
	}
	q, err := e.loadQueue()
	if err != nil {
		return fail(err)
	}
	if len(q.Issues) == 0 {
		fmt.Fprintln(stdout, "the queue is empty")
		return 0
	}
	root, err := e.startRoot()
	if err != nil {
		return fail(err)
	}
	records, err := e.loadSessions()
	if err != nil {
		return fail(err)
	}
	facts, missing, repo, err := e.loadStageFacts(root, q.Issues, records, nil)
	if err != nil {
		return fail(err)
	}
	for _, n := range q.Issues {
		if slices.Contains(missing, n) {
			fmt.Fprintf(stdout, "#%d isn't an issue in %s\n", n, repo)
			continue
		}
		fmt.Fprintln(stdout, queueLine(n, facts[n]))
	}
	return 0
}

// dequeue takes the issues that items name off the queue, or every issue
// with all.
func (e *env) dequeue(all bool, items issuerange.Selection, stdout, stderr io.Writer) int {
	var removed, absent []int
	err := e.updateQueue(func(q *queueState) {
		var kept []int
		for _, n := range q.Issues {
			named := all || slices.ContainsFunc(items, func(it issuerange.Item) bool { return it.Number == n || it.Range.Contains(n) })
			if named {
				removed = append(removed, n)
			} else {
				kept = append(kept, n)
			}
		}
		q.Issues = kept
		for _, it := range items {
			if it.Number != 0 && !slices.Contains(removed, it.Number) {
				absent = append(absent, it.Number)
			}
		}
	})
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
		return 1
	}
	for _, n := range removed {
		fmt.Fprintf(stdout, "took #%d off the queue\n", n)
	}
	for _, n := range absent {
		fmt.Fprintf(stdout, "#%d isn't on the queue\n", n)
	}
	if all && len(removed) == 0 {
		fmt.Fprintln(stdout, "the queue is empty")
	}
	return 0
}

// queueLine says why a queued issue waits.
func queueLine(n int, f stageFacts) string {
	switch {
	case !f.open:
		return fmt.Sprintf("#%d is closed", n)
	case len(f.blockers) > 0 && len(f.subs) > 0:
		return fmt.Sprintf("#%d is blocked by %s and has open sub-issues: %s", n, strings.Join(f.blockers, ", "), refs(f.subs))
	case len(f.blockers) > 0:
		return fmt.Sprintf("#%d is blocked by %s", n, strings.Join(f.blockers, ", "))
	case len(f.subs) > 0:
		return fmt.Sprintf("#%d has open sub-issues: %s", n, refs(f.subs))
	}
	return fmt.Sprintf("#%d has no open blockers or sub-issues", n)
}

// addToQueue adds each issue that the queue lacks.
func (e *env) addToQueue(issues []int) error {
	return e.updateQueue(func(q *queueState) {
		for _, n := range issues {
			if !slices.Contains(q.Issues, n) {
				q.Issues = append(q.Issues, n)
			}
		}
		slices.Sort(q.Issues)
	})
}

// loadQueue reads queue.json. A missing file means an empty queue. It takes
// the records' lock, as loadSessions does.
func (e *env) loadQueue() (queueState, error) {
	dir, err := e.sessionsDir(e)
	if err != nil {
		return queueState{}, err
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return queueState{}, nil
	}
	unlock, err := e.lockSessions(dir)
	if err != nil {
		return queueState{}, err
	}
	defer unlock()
	return readQueue(dir)
}

// updateQueue loads queue.json, passes it to change and saves it, under the
// records' lock.
func (e *env) updateQueue(change func(*queueState)) error {
	dir, err := e.sessionsDir(e)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	unlock, err := e.lockSessions(dir)
	if err != nil {
		return err
	}
	defer unlock()
	q, err := readQueue(dir)
	if err != nil {
		return err
	}
	change(&q)
	if q.Issues == nil {
		q.Issues = []int{}
	}
	return writeJSONFile(dir, queueFile, q)
}

func readQueue(dir string) (queueState, error) {
	path := filepath.Join(dir, queueFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return queueState{}, nil
	}
	if err != nil {
		return queueState{}, err
	}
	var q queueState
	if err := json.Unmarshal(data, &q); err != nil {
		return queueState{}, fmt.Errorf("%s: %v", path, err)
	}
	return q, nil
}
