package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

func newQueueCmd(e *env) *cobra.Command {
	var opts queueOptions
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(queueSynopsis, "bot-sessions "),
		Short:       queueSummary,
		Long:        queueSummary + "\n\n" + queueHelp,
		Annotations: withHandOff(toolsAnnotation("git", "gh", "roborev", "tmux")),
	}
	cmd.RunE = runE(func(args []string, stdout, stderr io.Writer) int {
		opts.intervalSet = cmd.Flags().Changed("interval")
		return e.runQueue(opts, args, stdout, stderr)
	})
	addAgentFlags(cmd, e)
	flags := cmd.Flags()
	flags.BoolVarP(&opts.all, "all", "a", false, "queue every open issue without a recorded session that bot-sessions --all skips as blocked; with --remove, empty the queue")
	flags.BoolVarP(&opts.yes, "yes", "y", false, "with --all, queue the issues without asking")
	flags.BoolVar(&opts.remove, "remove", false, "take the named issues off the queue")
	flags.BoolVar(&opts.refresh, "refresh", false, "check the queue now, as the poller does")
	flags.BoolVar(&opts.stop, "stop", false, "stop the poller, and leave the queue as it is")
	flags.BoolVar(&opts.log, "log", false, "print the poller's log")
	flags.DurationVar(&opts.interval, "interval", queueInterval, "wait `DURATION` between the poller's checks, such as 30s, 2m or 1h30m; the queue keeps it")
	// The process that queue starts runs the poller with --poll.
	flags.BoolVar(&opts.poll, "poll", false, "run the poller")
	_ = flags.MarkHidden("poll")
	return cmd
}

const queueSummary = "keep a list of blocked issues, and run each one's next step when its blockers close"

const queueHelp = `To add issues, each N is an issue number, a pull request number, or a range FIRST:LAST, such as 395:400, which names every issue and pull request numbered from FIRST to LAST. A range of more than 10 numbers asks before the command acts, when stdin is a terminal. ` + prClosesHelp + `

queue N... adds the issues to the queue, prints each one's open blockers and open sub-issues, and starts the poller when it is not running.

The poller is a background process. Every 5 minutes, or at the interval that --interval saved, it reads each queued issue's blockers and sub-issues from GitHub. When they have all closed, the poller takes the issue off the queue and runs bot-sessions N without its questions. The poller exits when the queue is empty. It writes its output and errors to queue.log, in the folder that holds the session records. A poller that finds a local copy from a newer bot-sessions starts the installed bot-sessions in its place, and its log names the restart.

Without N, queue prints a table with each queued issue and the open blockers and open sub-issues that it waits on, or the queue is empty when the queue holds no issue.

--interval DURATION sets how long the poller waits between its checks. DURATION is a Go duration, such as 30s, 2m or 1h30m. The queue keeps the interval after the poller exits and after the computer restarts. A running poller uses it after its current wait. Without N or --all, queue --interval only saves the interval.

With --all, queue lists every open issue without a recorded session that bot-sessions --all skips as blocked, then asks once before it queues them and starts the poller. --yes skips the question.

With --remove, queue takes the named issues off the queue without asking. Each N is an issue number or a range, and a range takes off every queued issue in it. --remove --all empties the queue.

With --refresh, queue checks the queue at once, in the terminal, as the poller does. It prints each queued issue's line, takes each issue whose blockers and sub-issues have all closed off the queue, and runs bot-sessions N without its questions. --refresh works whether or not the poller runs, and leaves the poller as it is.

With --stop, queue stops the poller, and the queue stays as it is. Only queue N... and queue --all start the poller. After the computer restarts, run queue N... to start the poller again.

With --log, queue prints the poller's log.

Inside a session whose step is done and that waits for no other command, queue N... and queue --all --yes wait for the session's turn to end, close the session, and then run in the session's tab. Otherwise they run at once. Inside a draft session that has filed no issue, queue runs at once.`

const queueSynopsis = "bot-sessions queue [[N... | --all [--yes]] [--interval DURATION] | --remove (N... | --all) | --refresh | --stop | --log]"

const queueUsage = "usage: " + queueSynopsis

const (
	queueFile = "queue.json"
	queueLog  = "queue.log"
)

// queueInterval is how long the poller waits between its checks when the
// queue lacks a saved interval.
const queueInterval = 5 * time.Minute

type queueOptions struct {
	all, yes, remove, refresh, stop, poll, log bool
	interval                                   time.Duration
	// intervalSet is whether --interval was given.
	intervalSet bool
}

// queueState is what queue.json holds.
type queueState struct {
	// Issues are the queued issues, sorted.
	Issues []int          `json:"issues"`
	Agents map[int]string `json:"providers,omitempty"`
	Poller *pollerState   `json:"poller,omitempty"`
	// Interval is how long the poller waits between checks, as a Go
	// duration. Empty means queueInterval.
	Interval string `json:"interval,omitempty"`
}

// interval is the saved interval, or def without one. readQueue rejects an
// interval that fails to parse.
func (q queueState) interval(def time.Duration) time.Duration {
	return parseInterval(q.Interval, def)
}

func parseInterval(s string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d
	}
	return def
}

// pollerState is the poller's process. Checked is when the poller last
// began a check. Interval is the wait that the poller started last.
type pollerState struct {
	PID      int       `json:"pid"`
	Started  time.Time `json:"started"`
	Checked  time.Time `json:"checked"`
	Interval string    `json:"interval,omitempty"`
}

// pollerRunning reports whether p's process runs and has checked the queue
// recently. The check's age catches a process id that the system reused
// after a restart, which runner.Alive misses outside Windows. The age is
// measured against the poller's own wait, because a saved interval that
// shrinks during a long wait would make a running poller look stale. The
// default interval sets a floor, because a check that runs steps can
// outlast a short wait.
func (e *env) pollerRunning(p *pollerState) bool {
	if p == nil {
		return false
	}
	wait := max(parseInterval(p.Interval, e.queueInterval), e.queueInterval)
	return runner.Alive(p.PID, p.Started) && e.now().Sub(p.Checked) < 3*wait
}

func (e *env) runQueue(opts queueOptions, args []string, stdout, stderr io.Writer) int {
	usage := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "bot-sessions queue: "+format+"\n%s\n", append(a, queueUsage)...)
		return 2
	}
	switch {
	case e.argsSet && !opts.refresh:
		return usage("--agent-args needs --refresh")
	case e.agent != "" && !opts.refresh && (opts.remove || !opts.all && len(args) == 0):
		return usage("--agent needs issues to queue, --all or --refresh")
	case opts.log && (opts.all || opts.yes || opts.remove || opts.refresh || opts.stop || opts.poll || opts.intervalSet || len(args) > 0):
		return usage("--log can't be used with other flags or numbers")
	case opts.poll && (opts.all || opts.yes || opts.remove || opts.refresh || opts.stop || opts.intervalSet || len(args) > 0):
		return usage("--poll can't be used with other flags or numbers")
	case opts.refresh && (opts.all || opts.yes || opts.remove || opts.stop || opts.intervalSet || len(args) > 0):
		return usage("--refresh can't be used with other flags or numbers")
	case opts.stop && (opts.all || opts.yes || opts.remove || opts.intervalSet || len(args) > 0):
		return usage("--stop can't be used with other flags or numbers")
	case opts.intervalSet && opts.remove:
		return usage("--interval can't be used with --remove")
	case opts.intervalSet && opts.interval <= 0:
		return usage("--interval must be more than 0, got %v", opts.interval)
	case opts.yes && !opts.all:
		return usage("--yes needs --all")
	case opts.yes && opts.remove:
		return usage("--yes can't be used with --remove")
	case opts.remove && opts.all && len(args) > 0:
		return usage("--all can't be used with numbers")
	case opts.remove && !opts.all && len(args) == 0:
		return usage("--remove needs at least one number or range, or --all")
	}
	if opts.log {
		return e.printLog(stdout, stderr)
	}
	if opts.poll {
		return e.poll(stdout, stderr)
	}
	if opts.refresh {
		return e.refreshQueue(stdout, stderr)
	}
	if opts.stop {
		return e.stopPoller(stdout, stderr)
	}
	if opts.remove {
		items, err := issuerange.ParseArgs(args, false)
		if err != nil {
			return usage("%v", err)
		}
		return e.dequeue(opts.all, items, stdout, stderr)
	}
	if !opts.all && len(args) == 0 {
		if opts.intervalSet {
			return e.saveInterval(opts.interval, stdout, stderr)
		}
		return e.listQueue(stdout, stderr)
	}
	sel, code, ok := e.selectIssues(actionSelector("queue", kindFlags{}), opts.all, args, stdout, stderr)
	if !ok {
		return code
	}
	// Inside a ready session, the session's tab runs the command after the
	// session's turn ends. --all without --yes asks, and nobody may be at
	// the tab to answer. A draft session that has filed no issue queues as
	// part of its work, before it files.
	if !opts.all || opts.yes {
		unfiled, err := e.inUnfiledDraft()
		if err != nil {
			fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
			return 1
		}
		if !unfiled {
			if ok, err := e.handOff(stdout); err != nil {
				fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
				return 1
			} else if ok {
				return 0
			}
		}
	}
	// The interval is saved before the poller starts, so that its first wait
	// uses it.
	if opts.intervalSet {
		if code := e.saveInterval(opts.interval, stdout, stderr); code != 0 {
			return code
		}
	}
	if sel.all {
		return e.queueAll(sel.picked, opts.yes, stdout, stderr)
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
	e.indexAgents(records)
	if err := e.addToQueue(added); err != nil {
		return fail(err)
	}
	slices.Sort(added)
	for _, n := range added {
		fmt.Fprintln(stdout, queueLine(n, facts[n]))
	}
	if e.ensurePoller(root, stdout, stderr) != 0 {
		return 1
	}
	return code
}

// queueCandidates lists, sorted, every open issue without a recorded
// session that bot-sessions --all skips as blocked. Each candidate's text is
// its queue line.
func (e *env) queueCandidates() ([]candidate, error) {
	root, err := e.startRoot()
	if err != nil {
		return nil, err
	}
	records, err := e.loadSessions()
	if err != nil {
		return nil, err
	}
	work, err := e.loadRepo(e, context.Background(), root, e.upstreamRemote(root))
	if err != nil {
		return nil, err
	}
	var numbers []int
	for _, is := range work.Issues {
		numbers = append(numbers, is.Number)
	}
	if len(numbers) == 0 {
		return nil, nil
	}
	slices.Sort(numbers)
	facts, _, _, err := e.loadStageFacts(root, numbers, records, &work)
	if err != nil {
		return nil, err
	}
	var cands []candidate
	for _, n := range numbers {
		if f, found := facts[n]; found && waiting(f) {
			cands = append(cands, candidate{issue: n, text: queueLine(n, f)})
		}
	}
	return cands, nil
}

// queueAll queues the issues that queueCandidates picked. It lists them and
// asks once, unless yes is set.
func (e *env) queueAll(picked []candidate, yes bool, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
		return 1
	}
	var issues []int
	for _, c := range picked {
		issues = append(issues, c.issue)
		fmt.Fprintln(stdout, c.text)
	}
	if len(issues) == 0 {
		fmt.Fprintln(stdout, "found no blocked issue without a recorded session")
		return 0
	}
	if !yes && !newConfirm(e.stdin, stdout)(fmt.Sprintf("Queue %d issues?", len(issues))) {
		fmt.Fprintln(stdout, "queued no issue")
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
	e.indexAgents(records)
	if err := e.addToQueue(issues); err != nil {
		return fail(err)
	}
	return e.ensurePoller(root, stdout, stderr)
}

// listQueue prints a table of the queued issues and what each one waits on.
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
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "Issue\tWaiting on")
	for _, n := range q.Issues {
		cell := fmt.Sprintf("isn't an issue in %s", repo)
		if !slices.Contains(missing, n) {
			cell = waitingOn(facts[n])
		}
		fmt.Fprintf(tw, "#%d\t%s\n", n, cell)
	}
	tw.Flush()
	return 0
}

// waitingOn lists a queued issue's open blockers, then its open
// sub-issues.
func waitingOn(f stageFacts) string {
	if !f.open {
		return "closed"
	}
	open := slices.Clone(f.blockers)
	for _, n := range f.subs {
		open = append(open, fmt.Sprintf("#%d", n))
	}
	if len(open) == 0 {
		return "nothing"
	}
	return strings.Join(open, ", ")
}

// refreshQueue runs the poller's check once, in the terminal. It leaves
// the poller's entry as it is, and never starts a poller.
func (e *env) refreshQueue(stdout, stderr io.Writer) int {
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
	return e.checkQueue(root, 0, q.Issues, true, stdout, stderr)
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
				delete(q.Agents, n)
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

// saveInterval saves how long the poller waits between checks.
func (e *env) saveInterval(d time.Duration, stdout, stderr io.Writer) int {
	if err := e.updateQueue(func(q *queueState) { q.Interval = d.String() }); err != nil {
		fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "the poller checks GitHub every %v\n", d)
	return 0
}

// addToQueue adds each issue that the queue lacks.
func (e *env) addToQueue(issues []int) error {
	return e.updateQueue(func(q *queueState) {
		for _, n := range issues {
			if !slices.Contains(q.Issues, n) {
				q.Issues = append(q.Issues, n)
			}
			// Without --agent, each step's default or the issue's last
			// choice applies when the step opens.
			if e.agent == "" {
				continue
			}
			if q.Agents == nil {
				q.Agents = make(map[int]string)
			}
			q.Agents[n] = e.agent
		}
		slices.Sort(q.Issues)
	})
}

// loadQueue reads queue.json. A missing file means an empty queue. It takes
// the records' lock, as loadSessions does.
func (e *env) loadQueue() (q queueState, err error) {
	err = e.withSessionsLock(func(dir string) error {
		q, err = readQueue(dir)
		return err
	})
	return q, err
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
	if q.Interval != "" {
		d, err := time.ParseDuration(q.Interval)
		if err == nil && d <= 0 {
			err = fmt.Errorf("interval %q isn't more than 0", q.Interval)
		}
		if err != nil {
			return queueState{}, fmt.Errorf("%s: %v", path, err)
		}
	}
	return q, nil
}

// queueLogPath is the poller's log.
func (e *env) queueLogPath() (string, error) {
	dir, err := e.sessionsDir(e)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, queueLog), nil
}

// printLog copies the poller's log to stdout.
func (e *env) printLog(stdout, stderr io.Writer) int {
	path, err := e.queueLogPath()
	if err == nil {
		var f *os.File
		f, err = os.Open(path)
		if errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintln(stdout, "the poller has written no log")
			return 0
		}
		if err == nil {
			_, err = io.Copy(stdout, f)
			f.Close()
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
		return 1
	}
	return 0
}

// ensurePoller starts the poller when none runs. The lock keeps two queue
// commands from starting two pollers.
func (e *env) ensurePoller(root string, stdout, stderr io.Writer) int {
	log, err := e.queueLogPath()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
		return 1
	}
	var running, started *pollerState
	var startErr error
	err = e.updateQueue(func(q *queueState) {
		if e.pollerRunning(q.Poller) {
			running = q.Poller
			return
		}
		pid, at, err := e.startPoller(e, root, false)
		if err != nil {
			startErr = err
			return
		}
		started = &pollerState{PID: pid, Started: at, Checked: at, Interval: q.interval(e.queueInterval).String()}
		q.Poller = started
	})
	if err == nil && startErr != nil {
		err = fmt.Errorf("can't start the poller: %v", startErr)
	}
	switch {
	case err != nil:
		fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
		return 1
	case running != nil:
		fmt.Fprintf(stdout, "the poller runs as process %d; its log is %s\n", running.PID, log)
	default:
		fmt.Fprintf(stdout, "started the poller as process %d; its log is %s\n", started.PID, log)
	}
	return 0
}

// stopPoller ends the poller's process and clears its entry. It ends the
// process under the lock, so that the poller can't take the queue again
// first.
func (e *env) stopPoller(stdout, stderr io.Writer) int {
	var stopped *pollerState
	var killErr error
	err := e.updateQueue(func(q *queueState) {
		p := q.Poller
		q.Poller = nil
		if !e.pollerRunning(p) {
			return
		}
		proc, err := os.FindProcess(p.PID)
		if err == nil {
			err = proc.Kill()
		}
		if err != nil {
			q.Poller, killErr = p, err
			return
		}
		stopped = p
	})
	if err == nil {
		err = killErr
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
		return 1
	}
	if stopped == nil {
		fmt.Fprintln(stdout, "the poller is not running")
	} else {
		fmt.Fprintf(stdout, "stopped the poller, process %d\n", stopped.PID)
	}
	return 0
}

// poll is the poller. Each check reads the queued issues' blockers and
// sub-issues from GitHub. It takes each issue whose blockers and
// sub-issues have all closed off the queue, then runs bot-sessions N's next step
// for it without questions. poll exits when the queue is empty or names
// another poller. On a local copy from a newer bot-sessions it starts the
// installed bot-sessions in its place.
func (e *env) poll(stdout, stderr io.Writer) int {
	stdout = &timeWriter{w: stdout, now: e.now}
	stderr = &timeWriter{w: stderr, now: e.now}
	root, err := e.startRoot()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
		return 1
	}
	pid := os.Getpid()
	wait := e.queueInterval
	for {
		var ne *ghcopy.NewerError
		if db, err := e.openCopy(); errors.As(err, &ne) {
			return e.restartPoller(root, pid, ne, stdout, stderr)
		} else if err == nil {
			db.Close()
			// A restart that reached a current copy is done, and a later
			// newer copy may restart this poller too.
			e.restarted = false
		}
		issues, done, err := e.beginCheck(pid)
		switch {
		case err != nil:
			fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
		case done != "":
			fmt.Fprintln(stdout, done)
			return 0
		default:
			e.checkQueue(root, pid, issues, false, stdout, stderr)
		}
		if w, err := e.pollerWait(pid); err != nil {
			fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
		} else {
			wait = w
		}
		if !e.sleep(context.Background(), wait) {
			return 0
		}
	}
}

// restartPoller starts the installed bot-sessions's poller in place of
// pid, which met a copy from a newer bot-sessions, and records it in the
// queue's entry. A poller that a restart started exits instead, because
// the installed binary is older than the copy too.
func (e *env) restartPoller(root string, pid int, ne *ghcopy.NewerError, stdout, stderr io.Writer) int {
	if e.restarted {
		fmt.Fprintf(stderr, "bot-sessions queue: %v\n", ne)
		return 1
	}
	var done string
	var started *pollerState
	var startErr error
	err := e.updateQueue(func(q *queueState) {
		switch {
		case q.Poller == nil:
			done = "the poller was stopped; this poller exits"
		case q.Poller.PID != pid:
			done = fmt.Sprintf("the poller in process %d replaced this one; this poller exits", q.Poller.PID)
		default:
			fmt.Fprintf(stdout, "the local copy has schema version %d, and this bot-sessions has schema version %d; starting the installed bot-sessions in its place\n", ne.Copy, ne.Binary)
			p, at, err := e.startPoller(e, root, true)
			if err != nil {
				startErr = err
				return
			}
			started = &pollerState{PID: p, Started: at, Checked: at, Interval: q.Poller.Interval}
			q.Poller = started
		}
	})
	if err == nil && startErr != nil {
		err = fmt.Errorf("can't start the poller: %v", startErr)
	}
	switch {
	case err != nil:
		fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
		return 1
	case done != "":
		fmt.Fprintln(stdout, done)
	default:
		fmt.Fprintf(stdout, "started the poller as process %d; this poller exits\n", started.PID)
	}
	return 0
}

// beginCheck records the check's time and returns the queued issues. done
// says why the poller exits instead: queue --stop cleared its entry, or
// another poller took its place.
func (e *env) beginCheck(pid int) (issues []int, done string, err error) {
	err = e.updateQueue(func(q *queueState) {
		switch {
		case q.Poller == nil:
			done = "the poller was stopped; this poller exits"
		case q.Poller.PID != pid:
			done = fmt.Sprintf("the poller in process %d replaced this one; this poller exits", q.Poller.PID)
		case len(q.Issues) == 0:
			q.Poller = nil
			done = "the queue is empty; the poller exits"
		default:
			q.Poller.Checked = e.now()
			issues = slices.Clone(q.Issues)
		}
	})
	return issues, done, err
}

// pollerWait reads the saved interval and records it in pid's entry as the
// wait that the poller starts.
func (e *env) pollerWait(pid int) (time.Duration, error) {
	var wait time.Duration
	err := e.updateQueue(func(q *queueState) {
		wait = q.interval(e.queueInterval)
		if q.Poller != nil && q.Poller.PID == pid {
			q.Poller.Interval = wait.String()
		}
	})
	return wait, err
}

// checkQueue runs bot-sessions N's next step for each queued issue whose
// blockers and sub-issues have all closed, and returns the exit code. The
// queue never merges: an issue whose pull request passed review gets a new
// review session instead, because that review predates the change that its
// blockers landed on main. A
// GitHub error keeps every issue on the queue until the next check. With a
// pid, checkQueue is the poller's check: it runs a step only for an issue
// that is still queued while pid is still the recorded poller. With pid 0,
// it is queue --refresh, and leaves the poller's entry as it is. lines
// prints each queued issue's line first, except for a number that isn't an
// issue.
func (e *env) checkQueue(root string, pid int, issues []int, lines bool, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "bot-sessions queue: %v\n", err)
		return 1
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
	agents := make(map[int]string)
	var ready, dropped []int
	for _, n := range issues {
		f := facts[n]
		isMissing := slices.Contains(missing, n)
		// A missing issue gets its message after it leaves the queue.
		if lines && !isMissing {
			fmt.Fprintln(stdout, queueLine(n, f))
		}
		switch {
		case isMissing:
			dropped = append(dropped, n)
		case f.open && (len(f.blockers) > 0 || len(f.subs) > 0):
		default:
			ready = append(ready, n)
		}
	}
	if len(ready) == 0 && len(dropped) == 0 {
		return 0
	}
	// The issues leave the queue before bot-sessions N runs, so that a failed
	// step never runs again on the next check.
	err = e.updateQueue(func(q *queueState) {
		if pid != 0 {
			if q.Poller == nil || q.Poller.PID != pid {
				ready, dropped = nil, nil
				return
			}
			q.Poller.Checked = e.now()
		}
		queued := func(n int) bool { return slices.Contains(q.Issues, n) }
		ready = slices.DeleteFunc(ready, func(n int) bool {
			if !queued(n) {
				return true
			}
			if e.agent != "" {
				return false
			}
			if err := validateAgent(recordedAgent(q.Agents[n])); err != nil {
				code = fail(fmt.Errorf("#%d: %w", n, err))
				return true
			}
			if name := q.Agents[n]; name != "" {
				agents[n] = name
			}
			return false
		})
		dropped = slices.DeleteFunc(dropped, func(n int) bool { return !queued(n) })
		q.Issues = slices.DeleteFunc(q.Issues, func(n int) bool {
			if slices.Contains(ready, n) || slices.Contains(dropped, n) {
				delete(q.Agents, n)
				return true
			}
			return false
		})
	})
	if err != nil {
		return fail(err)
	}
	for _, n := range dropped {
		fmt.Fprintf(stderr, "bot-sessions queue: #%d isn't an issue in %s; took it off the queue\n", n, repo)
	}
	if len(ready) == 0 {
		return code
	}
	fmt.Fprintf(stdout, "took %s off the queue\n", refs(ready))
	run := *e
	// The approval prompt for queue --refresh can't list the steps, because
	// they depend on the issues' state when the check runs. The queue holds
	// only issues that an approved queue command added.
	run.approved = nil
	run.dequeuedAgents = agents
	steps, ok := run.issueSteps(ready, nil, "", stderr)
	if !ok {
		return 1
	}
	for i, s := range steps {
		if s.handOff == "" && len(s.args) > 0 && s.args[0] == "merge" {
			steps[i] = modeStep(s.issue, "review", facts[s.issue])
			steps[i].issue = s.issue
		}
	}
	// Every question that a step asks reads no.
	run.stdin = strings.NewReader("")
	if run.runSteps(steps, false, false, stdout, stderr) != 0 {
		return 1
	}
	return code
}

// timeWriter starts each line with the time, for the poller's log.
type timeWriter struct {
	w   io.Writer
	now func() time.Time
	mid bool
}

func (t *timeWriter) Write(p []byte) (int, error) {
	var b []byte
	for _, c := range p {
		if !t.mid {
			b = append(b, t.now().Format(time.RFC3339)+" "...)
			t.mid = true
		}
		b = append(b, c)
		if c == '\n' {
			t.mid = false
		}
	}
	if _, err := t.w.Write(b); err != nil {
		return 0, err
	}
	return len(p), nil
}

// defaultStartPoller starts bot-sessions queue --poll in root as a process
// that outlives this one. Its output goes to the poller's log.
func defaultStartPoller(e *env, root string, restarted bool) (int, time.Time, error) {
	self, err := e.selfPath()
	if err != nil {
		return 0, time.Time{}, err
	}
	path, err := e.queueLogPath()
	if err != nil {
		return 0, time.Time{}, err
	}
	log, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return 0, time.Time{}, err
	}
	defer log.Close()
	null, err := os.Open(os.DevNull)
	if err != nil {
		return 0, time.Time{}, err
	}
	defer null.Close()
	cmd, err := startDetached(func() *exec.Cmd {
		cmd := exec.Command(self, "-C", root, "queue", "--poll")
		cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = root, null, log, log
		cmd.Env = restartEnv(restarted)
		return cmd
	})
	if err != nil {
		return 0, time.Time{}, err
	}
	// runner.Alive on Windows rejects a process created after started.
	started := time.Now()
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, started, nil
}

// inUnfiledDraft reports whether the command runs inside a draft session
// that has filed no issue.
func (e *env) inUnfiledDraft() (bool, error) {
	wt := os.Getenv(worktreeEnv)
	if wt == "" {
		return false, nil
	}
	records, err := e.loadSessions()
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, wt) })
	if i < 0 {
		return false, nil
	}
	d, ok := records[i].Step().(session.Draft)
	return ok && !d.Filed(), nil
}
