package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
	"github.com/joshwlivingston/bot-sessions/internal/keys"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

func newStatusCmd(e *env) *cobra.Command {
	var opts statusOptions
	const summary = "show which open issues are ready, in progress, blocked or not ready"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(statusUsage, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + statusHelp,
		Annotations: withoutApproval(nil),
	}
	cmd.RunE = runE(func(args []string, stdout, stderr io.Writer) int {
		opts.intervalSet = cmd.Flags().Changed("interval")
		return e.runStatus(opts, args, stdout, stderr)
	})
	flags := cmd.Flags()
	flags.BoolVarP(&opts.all, "all", "a", false, "list every open issue, as status does without N")
	addKindFlags(flags, &opts.kinds)
	flags.BoolVarP(&opts.md, "md", "M", false, "print the view as Markdown")
	flags.BoolVarP(&opts.watch, "watch", "w", false, "keep the view open and refresh it; arrow keys, Page Up, Page Down, Home and End scroll it, and q stops it")
	flags.DurationVarP(&opts.interval, "interval", "i", 30*time.Second, "time between redraws with --watch; the view also redraws when the local copy of GitHub changes")
	flags.StringVarP(&opts.filter.search, "search", "S", "", "list only issues whose title contains this text, ignoring case")
	flags.StringVarP(&opts.filter.label, "label", "l", "", "list only issues with this label, ignoring case")
	flags.StringVarP(&opts.blockedBy, "blocked-by", "B", "", "list only issues that this issue blocks directly")
	flags.BoolVarP(&opts.filter.unblocked, "unblocked-by", "u", false, "list only issues whose blockers have all closed")
	flags.BoolVarP(&opts.filter.expand, "expand", "e", false, "with issue numbers, also list each named parent's open sub-issues, at every level")
	flags.BoolVarP(&opts.filter.chain, "chain", "c", false, "with issue numbers, also list every open issue they wait on: blockers, parents' blockers and sub-issues, at every level")
	flags.BoolVarP(&opts.filter.around, "around", "A", false, "with issue numbers, also list every open issue they wait on, as --chain does, and every open issue they block directly")
	return cmd
}

const statusUsage = "bot-sessions status [--search TEXT] [--label LABEL] [--blocked-by N] [--unblocked-by] [--md | --watch [--interval DURATION]] [--expand] [--chain] [--around] [--all | N...]"

// statusHelp explains the numbers that status accepts.
const statusHelp = "Each N is an issue number, a pull request number, or a range FIRST:LAST, such as 395:400. A range lists the open issues numbered from FIRST to LAST. An issue number lists that issue, and a pull request number lists each issue in this repository that the pull request closes. --issues-only limits N to issues, and --prs-only limits N to pull requests; with --prs-only, a range names the pull requests in it. A repeated number counts once. Without N, or with --all, status lists every open issue. Ready to plan and Ready to build list only issues with the " + gh.ReadyLabel + " label. Not ready lists the open issues without it that lack a running session, an open pull request and blockers. A running session whose issue has closed shows under its step, with a note that names bot-sessions end N.\n\nstatus reads the local copy of GitHub, the files in the clone and the multiplexer's sessions. It runs no program but tmux, or psmux on Windows, and git in the worktree of an ended session. It lists only the sessions that bot-sessions started. An issue whose session has ended, and whose worktree holds commits that no remote branch holds, gets the note ended session. When the background refresh is stopped, status says so and names bot-sessions refresh, which starts it."

type statusOptions struct {
	md, watch bool
	interval  time.Duration
	// intervalSet is whether --interval was given.
	intervalSet bool
	// blockedBy is the --blocked-by value as typed.
	blockedBy string
	filter    statusFilter
	all       bool
	kinds     kindFlags
}

func (e *env) runStatus(opts statusOptions, args []string, stdout, stderr io.Writer) int {
	e.localOnly = true
	if opts.blockedBy != "" {
		n, err := strconv.Atoi(opts.blockedBy)
		if err != nil || n < 1 {
			fmt.Fprintf(stderr, "bot-sessions status: --blocked-by: %q is not an issue number\n", opts.blockedBy)
			return 2
		}
		opts.filter.blockedBy = n
	}
	switch named := len(args) > 0; {
	case opts.filter.expand && !named:
		fmt.Fprintln(stderr, "bot-sessions status: --expand needs issue numbers")
		return 2
	case opts.filter.chain && !named:
		fmt.Fprintln(stderr, "bot-sessions status: --chain needs issue numbers")
		return 2
	case opts.filter.around && !named:
		fmt.Fprintln(stderr, "bot-sessions status: --around needs issue numbers")
		return 2
	}
	switch {
	case opts.watch && opts.md:
		fmt.Fprintln(stderr, "bot-sessions status: --watch can't be used with --md")
		return 2
	case opts.intervalSet && !opts.watch:
		fmt.Fprintln(stderr, "bot-sessions status: --interval needs --watch")
		return 2
	case opts.interval <= 0:
		fmt.Fprintf(stderr, "bot-sessions status: --interval must be more than 0, got %v\n", opts.interval)
		return 2
	}
	s := selector{name: "status", usage: "usage: " + statusUsage, noPicker: true, ownAll: true, filterRanges: true, kinds: opts.kinds}
	sel, code, ok := e.selectIssues(s, opts.all, args, stdout, stderr)
	if !ok {
		return code
	}
	if len(args) > 0 && len(sel.issues) == 0 && len(sel.ranges) == 0 {
		// resolvePRs has printed each pull request that lacks a closing issue.
		fmt.Fprintln(stderr, "bot-sessions status: found no issue to list")
		return 1
	}
	opts.filter.numbers, opts.filter.ranges = sel.issues, sel.ranges
	// A closed issue that a pull request or a range named leaves the view
	// quietly, as a closed issue inside an issue range does.
	for _, n := range sel.named {
		if slices.Contains(sel.issues, n) {
			opts.filter.typed = append(opts.filter.typed, n)
		}
	}
	if opts.watch {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		return e.watchStatus(ctx, stdout, stderr, opts.interval, opts.filter)
	}
	items, err := e.status(context.Background())
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions status: %v\n", err)
		return 1
	}
	if !reportMissing(stderr, items, opts.filter.typed) {
		return 2
	}
	if opts.md {
		writeMarkdown(stdout, items, opts.filter)
	} else {
		writeStatus(stdout, items, e.termWidth(stdout), opts.filter)
	}
	return 0
}

// missingIssues lists the numbers missing from the open issues in items.
func missingIssues(items []*item, numbers []int) []int {
	open := map[int]bool{}
	for _, it := range items {
		open[it.Number] = true
	}
	var missing []int
	for _, n := range numbers {
		if !open[n] {
			missing = append(missing, n)
		}
	}
	return missing
}

// reportMissing prints a line for each number missing from the open issues,
// and reports whether every number is an open issue.
func reportMissing(stderr io.Writer, items []*item, numbers []int) bool {
	missing := missingIssues(items, numbers)
	for _, n := range missing {
		fmt.Fprintf(stderr, "bot-sessions status: #%d is not an open issue in this repository\n", n)
	}
	return len(missing) == 0
}

// clearScreen moves the cursor home and clears to the screen's end.
// Clearing the whole screen with 2J pushes the old frame into the scrollback
// on some terminals.
const clearScreen = "\x1b[H\x1b[J"

// The watch draws on the alternate screen, which lacks a scrollback, and old
// frames never pile up above the view. Leaving it brings back the shell prompt
// and the output from before the watch.
const (
	enterAltScreen = "\x1b[?1049h"
	leaveAltScreen = "\x1b[?1049l"
)

// Alternate scroll mode turns the mouse wheel into arrow keys on the alternate
// screen. It stays off unless the watch reads keys, because the console would
// otherwise echo them. Mouse reporting stays off, because it blocks text
// selection.
const (
	wheelOn  = "\x1b[?1007h"
	wheelOff = "\x1b[?1007l"
)

// terminalKeys turns on raw input and returns the keys that the watch reads, with
// a function that restores the console. The channel is nil when stdin or
// stdout isn't a terminal.
func terminalKeys() (<-chan keys.Key, func()) {
	if width, _ := consoleSize(os.Stdout); width == 0 {
		return nil, func() {}
	}
	restore, err := keys.Raw(os.Stdin)
	if err != nil {
		return nil, func() {}
	}
	return keys.Read(os.Stdin), restore
}

// screen draws the watch's frames and spinner. On the alternate screen with a
// known height, it shows a window into the frame, starting at row top, and
// the spinner on the last row. A line wider than the terminal fills several
// rows. Otherwise each frame is written whole, and the
// spinner follows it. A mutex orders the key goroutine's redraws with the
// refreshes.
type screen struct {
	mu            sync.Mutex
	w             io.Writer
	width, height func() int
	// wheel is whether the mouse wheel sends arrow keys.
	wheel bool
	// alt is whether the watch has entered the alternate screen. closed is
	// whether it has left, after which nothing is drawn.
	alt, closed bool
	// shown is whether a frame has been written.
	shown bool
	frame string
	lines []string
	top   int
	// spinning is the spinner's text, empty between refreshes.
	spinning string
}

// enter switches to the alternate screen, and turns on alternate scroll
// mode when s.wheel is set.
func (s *screen) enter() {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprint(s.w, enterAltScreen)
	if s.wheel {
		fmt.Fprint(s.w, wheelOn)
	}
	s.alt = true
}

// leave switches back from the alternate screen and stops drawing.
func (s *screen) leave() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.alt && !s.closed {
		if s.wheel {
			fmt.Fprint(s.w, wheelOff)
		}
		fmt.Fprint(s.w, leaveAltScreen)
	}
	s.closed = true
}

// rows returns the number of rows that the frame's window fills, or 0 when
// frames are written whole.
func (s *screen) rows() int {
	if !s.alt {
		return 0
	}
	// The last row holds the spinner.
	return s.height() - 1
}

// show draws frame, keeping the scroll position.
func (s *screen) show(frame string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frame, s.shown = frame, true
	s.lines = strings.Split(strings.TrimSuffix(frame, "\n"), "\n")
	s.draw()
}

// scroll moves the window for k and redraws it.
func (s *screen) scroll(k keys.Key) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := s.rows()
	if rows <= 0 || !s.shown {
		return
	}
	switch k {
	case keys.Up:
		s.top--
	case keys.Down:
		s.top++
	case keys.PageUp:
		s.top -= rows
	case keys.PageDown:
		s.top += rows
	case keys.Home:
		s.top = 0
	case keys.End:
		// draw pulls top back to the last full window.
		s.top = math.MaxInt
	}
	s.draw()
}

// spin shows text as the spinner, or erases the spinner when text is empty.
func (s *screen) spin(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	old := s.spinning
	s.spinning = text
	if rows := s.rows(); rows > 0 {
		fmt.Fprintf(s.w, "\x1b[%d;1H\x1b[K%s", rows+1, text)
		return
	}
	switch {
	case text == "":
		// \x1b[K erases the spinner's line.
		fmt.Fprint(s.w, "\r\x1b[K")
	case old != "":
		fmt.Fprint(s.w, "\r"+text)
	case s.shown:
		fmt.Fprint(s.w, "\n"+text)
	default:
		fmt.Fprint(s.w, text)
	}
}

// draw writes the frame, or its window and the spinner. The caller holds mu.
func (s *screen) draw() {
	if s.closed {
		return
	}
	rows := s.rows()
	if rows <= 0 {
		wipe := ""
		if s.alt {
			wipe = clearScreen
		}
		fmt.Fprint(s.w, wipe+s.frame)
		return
	}
	// The width is read for each draw, so the window follows a resized
	// terminal.
	display := wrapRows(s.lines, s.width())
	s.top = max(0, min(s.top, len(display)-rows))
	// One write per frame keeps the screen from flickering. A newline after
	// the last row would scroll the screen when the window fills it.
	var b strings.Builder
	b.WriteString(clearScreen)
	b.WriteString(strings.Join(display[s.top:min(s.top+rows, len(display))], "\n"))
	if s.spinning != "" {
		fmt.Fprintf(&b, "\x1b[%d;1H%s", rows+1, s.spinning)
	}
	fmt.Fprint(s.w, b.String())
}

// wrapRows splits each line into rows of at most width runes, the way the
// terminal wraps it. A width of 0 leaves the lines as they are.
func wrapRows(lines []string, width int) []string {
	if width <= 0 {
		return lines
	}
	var rows []string
	for _, line := range lines {
		r := []rune(line)
		for len(r) > width {
			rows = append(rows, string(r[:width]))
			r = r[width:]
		}
		rows = append(rows, string(r))
	}
	return rows
}

// watchStatus redraws the view every interval until ctx ends. After a failed
// refresh, the last view stays on screen with the error under it. When stdout
// isn't a terminal, each view follows the one before it as plain text, and a
// failed refresh adds only its error.
func (e *env) watchStatus(ctx context.Context, stdout, stderr io.Writer, interval time.Duration, f statusFilter) int {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	terminal := e.isTerminal(stdout)
	scr := &screen{
		w:      stdout,
		width:  func() int { return e.termWidth(stdout) },
		height: func() int { return e.termHeight(stdout) },
	}
	// A file or pipe would keep every spinner frame and erase code.
	spin := func(string) {}
	hint := "Press Ctrl+C to stop."
	if terminal {
		spin = scr.spin
		ks, restore := e.watchKeys()
		// The console leaves raw mode before the shell prompt returns.
		defer scr.leave()
		defer restore()
		if ks != nil {
			scr.wheel = true
			hint = "Scroll with the arrow keys. Press q to stop."
			go func() {
				for k := range ks {
					if k == keys.Quit {
						cancel()
						return
					}
					scr.scroll(k)
				}
			}()
		}
	}
	readStamp, closeCopy := e.watchedCopy()
	defer closeCopy()
	stamp := readStamp()
	start := e.now()
	items, err := e.refresh(ctx, spin)
	// Ctrl+C also stops gh and git, and the error they leave means only that
	// the watch is ending.
	if ctx.Err() != nil {
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions status: %v\n", err)
		return 1
	}
	// Later refreshes skip the check, because a named issue that closes
	// during the watch only leaves the view.
	if !reportMissing(stderr, items, f.typed) {
		return 2
	}
	// The interval runs from the start of each refresh, because a read
	// takes time and the header promises the interval. The wait ends early
	// when the local copy's generation changes. A file's modification time
	// would miss a write that stays in the WAL until a checkpoint.
	wait := func() bool {
		deadline := start.Add(interval)
		for {
			step := deadline.Sub(e.now())
			if e.copyTick > 0 && step > e.copyTick {
				step = e.copyTick
			}
			if !e.sleep(ctx, step) {
				return false
			}
			if e.copyTick <= 0 || !e.now().Before(deadline) {
				return true
			}
			if next := readStamp(); next.read && stamp.read && next.generation != stamp.generation {
				return true
			}
		}
	}
	updated := e.now()
	// draw shows the last view, with note under it when note is set.
	draw := func(note string) {
		var frame bytes.Buffer
		fmt.Fprintf(&frame, "Updated %s. Refreshes every %v. %s\n", updated.Format("15:04:05"), interval, hint)
		if stamp.ok && !stamp.state.Refreshed.IsZero() {
			fmt.Fprintf(&frame, "The local copy of %s was refreshed at %s.\n", stamp.state.Repo, stamp.state.Refreshed.Local().Format("15:04:05"))
		}
		if stamp.ok && stamp.state.Error != "" {
			fmt.Fprintf(&frame, "The last refresh failed: %s\n", stamp.state.Error)
		}
		frame.WriteString("\n")
		// The width is read for each frame, so the view follows a resized window.
		writeStatus(&frame, items, e.termWidth(stdout), f)
		if note != "" {
			fmt.Fprintf(&frame, "\n%s\n", note)
		}
		scr.show(frame.String())
	}
	// Errors from the first refresh are written before the switch, on the
	// main screen, and stay readable after the command exits.
	if terminal {
		scr.enter()
	}
	draw("")
	for wait() {
		start = e.now()
		// The stamp is read before the refresh, so a write during the
		// refresh leads to the next one.
		pending := readStamp()
		next, err := e.refresh(ctx, spin)
		if ctx.Err() != nil {
			return 0
		}
		// After a failed read, the header keeps the last state, and the
		// generation is unknown until the next read.
		if pending.read {
			stamp = pending
		} else {
			stamp.read = false
		}
		if err != nil {
			note := fmt.Sprintf("Refresh at %s failed: %v", start.Format("15:04:05"), err)
			if terminal {
				draw(note)
			} else {
				fmt.Fprintf(stdout, "\n%s\n", note)
			}
			continue
		}
		items, updated = next, e.now()
		if !terminal {
			fmt.Fprintln(stdout)
		}
		draw("")
	}
	return 0
}

// stamp is what the watch reads from the local copy: its generation, and
// the state of the watched repository. read is false when the read failed,
// and ok is false when the copy lacks the repository.
type stamp struct {
	generation int64
	state      ghcopy.RepoState
	read, ok   bool
}

// watchedCopy opens the local copy for the watch, and returns a function
// that reads the stamp of the main worktree's upstream repository without
// GitHub, and one that closes the copy. When git can't name the
// repository, or the copy fails to open, each stamp is unread.
func (e *env) watchedCopy() (read func() stamp, closeCopy func()) {
	none := func() stamp { return stamp{} }
	root, err := e.mainWorktree(e.dir)
	if err != nil {
		return none, func() {}
	}
	r, err := e.cloneRepo(root, e.upstreamRemote(root))
	if err != nil {
		return none, func() {}
	}
	db, err := e.openCopy()
	if err != nil {
		return none, func() {}
	}
	read = func() stamp {
		var s stamp
		var err error
		if s.generation, err = db.Generation(); err != nil {
			return stamp{}
		}
		if s.state, s.ok, err = db.State(r); err != nil {
			return stamp{}
		}
		s.read = true
		return s
	}
	return read, func() { db.Close() }
}

const spinner = `|/-\`

// spinEvery is how often the spinner turns.
const spinEvery = 200 * time.Millisecond

// refresh runs status and passes the spinner's text to spin until it ends.
// A fetch can take longer than the interval, and the screen would otherwise
// sit unchanged while it runs. refresh gives up on status when ctx ends,
// because git and gh can take seconds to stop and Ctrl+C would otherwise
// wait for them.
func (e *env) refresh(ctx context.Context, spin func(string)) ([]*item, error) {
	type result struct {
		items []*item
		err   error
	}
	done := make(chan result, 1)
	go func() {
		items, err := e.status(ctx)
		done <- result{items, err}
	}()
	spin(fmt.Sprintf("Refreshing %c", spinner[0]))
	defer spin("")
	tick := time.NewTicker(e.spinEvery)
	defer tick.Stop()
	for i := 1; ; i++ {
		select {
		case r := <-done:
			return r.items, r.err
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
			spin(fmt.Sprintf("Refreshing %c", spinner[i%len(spinner)]))
		}
	}
}

// status reads the repository's open issues and pull requests from the local copy
// and its plan files from disk.
func (e *env) status(ctx context.Context) ([]*item, error) {
	// Plan files are gitignored, so they live in the main worktree only.
	root, err := e.mainWorktree(e.dir)
	if err != nil {
		return nil, err
	}
	repo, err := e.loadRepo(e, ctx, root, e.upstreamRemote(root))
	if err != nil {
		return nil, err
	}
	// One read of the plans folder replaces a check for each issue.
	saved := map[string]time.Time{}
	entries, _ := os.ReadDir(filepath.Join(root, planDir))
	for _, entry := range entries {
		info, err := entry.Info()
		// A link reads as its target, as os.Stat reads it.
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			info, err = os.Stat(filepath.Join(root, planDir, entry.Name()))
		}
		if err == nil && !info.IsDir() {
			saved[planDir+"/"+entry.Name()] = info.ModTime()
		}
	}
	planSaved := func(n int) (time.Time, bool) {
		at, ok := saved[planFile(n)]
		return at, ok
	}
	records, q, err := e.loadSessionsAndQueue()
	if err != nil {
		return nil, err
	}
	failed := map[int]bool{}
	// running maps each issue to the step of its running session.
	running := map[int]string{}
	for _, r := range records {
		if r.Known() && r.HasIssue() && r.Error != "" {
			failed[r.Issue] = true
		}
		if modeRank[r.Mode] > 0 && r.Issue > 0 &&
			r.WrapperPID > 0 && r.AgentPID > 0 && !r.Closing() &&
			e.sessionRunning(r) && e.newRunner(e).Running(r.AgentPID, r.Started) && e.inRepo(r.Worktree) {
			addSession(running, r.Issue, r.Mode)
		}
	}
	items := classify(repo, planSaved, running)
	closed, err := e.closedSessions(ctx, root, repo, running)
	if err != nil {
		return nil, err
	}
	items = append(items, closed...)
	ended := e.endedSessions(root, records)
	for _, it := range items {
		it.failed = failed[it.Number]
		it.queued = slices.Contains(q.Issues, it.Number)
		it.ended = ended[it.Number] && running[it.Number] == ""
	}
	return items, nil
}

// endedSessions lists the issues whose ended session left commits in its
// worktree that no remote branch holds. It runs git only in the worktrees
// of ended sessions.
func (e *env) endedSessions(root string, records []session.Session) map[int]bool {
	ended := map[int]bool{}
	for n, wt := range e.endedWorktrees(root, records) {
		if count, err := e.git.Unpushed(wt); err == nil && count > 0 {
			ended[n] = true
		}
	}
	return ended
}

// endedWorktrees maps each issue whose issue-N worktree lacks a record to
// that worktree. The issue's session has ended, because a running session
// has a multiplexer session, which holds its record. A folder that git no
// longer lists as a worktree stays out. It runs git only when such a folder
// exists.
func (e *env) endedWorktrees(root string, records []session.Session) map[int]string {
	ended := map[int]string{}
	dir := filepath.Join(root, filepath.FromSlash(session.WorktreesFolder))
	entries, _ := os.ReadDir(dir)
	for _, d := range entries {
		label, ok := strings.CutPrefix(d.Name(), "issue-")
		n, err := strconv.Atoi(label)
		if !ok || err != nil || n < 1 || !d.IsDir() {
			continue
		}
		wt := filepath.Join(dir, d.Name())
		if !slices.ContainsFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, wt) }) {
			ended[n] = wt
		}
	}
	if len(ended) == 0 {
		return ended
	}
	paths, err := e.git.AllWorktreePaths(root)
	if err != nil {
		return map[int]string{}
	}
	for n, wt := range ended {
		if !slices.ContainsFunc(paths, func(p string) bool { return e.samePath(filepath.FromSlash(p), wt) }) {
			delete(ended, n)
		}
	}
	return ended
}

// closedSessions lists each issue in running that is missing from the open
// issues and has closed, with its session's step. A session can outlive its
// issue, for example after its pull request merges.
func (e *env) closedSessions(ctx context.Context, root string, repo gh.Repo, running map[int]string) ([]*item, error) {
	var numbers []int
	for n := range running {
		if !slices.ContainsFunc(repo.Issues, func(is gh.Issue) bool { return is.Number == n }) {
			numbers = append(numbers, n)
		}
	}
	if len(numbers) == 0 {
		return nil, nil
	}
	sort.Ints(numbers)
	issues, err := e.fetchClosedIssues(e, root, e.upstreamRemote(root), numbers)
	if err != nil {
		return nil, err
	}
	var items []*item
	for _, is := range issues {
		mode := running[is.Number]
		items = append(items, &item{Issue: is, mode: mode, state: modeState(mode), closed: true, labeled: is.HasLabel(gh.ReadyLabel)})
	}
	return items, nil
}

// defaultLoadRepo reads the open issues and pull requests of the remote's
// repository from the local copy.
func defaultLoadRepo(e *env, _ context.Context, root, remote string) (gh.Repo, error) {
	return withCopy(e, root, remote, func(db *ghcopy.DB, r ghcopy.Repo) (gh.Repo, error) {
		return db.OpenWork(r)
	})
}

// defaultFetchClosedIssues reads from the local copy each of the numbers
// that names a closed issue, with its title and labels.
func defaultFetchClosedIssues(e *env, root, remote string, numbers []int) ([]gh.Issue, error) {
	return withNumbers(e, root, remote, numbers, func(db *ghcopy.DB, r ghcopy.Repo) ([]gh.Issue, error) {
		return db.ClosedIssues(r, numbers)
	})
}

// modeRank orders the session modes by their step, so that an issue with
// sessions in two modes shows under the later step.
var modeRank = map[string]int{"plan": 1, "build": 2, "review": 3}

// addSession records a session in mode for issue n, unless the issue
// already has one in a later step.
func addSession(sessions map[int]string, n int, mode string) {
	if modeRank[mode] > modeRank[sessions[n]] {
		sessions[n] = mode
	}
}

const (
	statePlanning  = "planning"
	stateBuilding  = "building"
	stateReviewing = "reviewing"
	// stateReview is an issue with an open pull request and without a
	// running session.
	stateReview    = "review"
	stateBlocked   = "blocked"
	statePlanned   = "planned"
	stateStale     = "stale"
	stateUnplanned = "unplanned"
)

// item is one open issue and what the view shows about it.
type item struct {
	gh.Issue
	state string
	pr    int
	// mode is the mode of the issue's running session: plan, build or
	// review. It is empty without one.
	mode string
	// failed is set when the issue's recorded session failed to start.
	failed bool
	// queued is set when the issue is on bot-sessions queue's queue.
	queued bool
	// blockers are the open issues that must close first, written as #N in
	// this repository and owner/repo#N elsewhere.
	blockers []string
	// parent is set when the issue has open sub-issues in this repository.
	// The view shows a parent only as a heading over its sub-issues.
	parent bool
	// subs are the issue's open sub-issues in this repository.
	subs []int
	// parentNumber is the issue's parent in this repository, or 0.
	parentNumber int
	// directBlockers are the issue's own open blockers in this repository,
	// without those it gets from its parents.
	directBlockers []int
	// hiddenSubs counts the open sub-issues that a filter left out, when it
	// left out all of them. The parent then shows as a row.
	hiddenSubs int
	// labeled is whether the issue has gh.ReadyLabel.
	labeled bool
	// closed is set when the issue has closed while its session runs.
	closed bool
	// ended is set when the issue's session has ended, and its worktree
	// holds commits that no remote branch holds.
	ended bool
}

// modeState is the state of an issue whose session runs in mode, or empty
// without a session.
func modeState(mode string) string {
	switch mode {
	case "plan":
		return statePlanning
	case "build":
		return stateBuilding
	case "review":
		return stateReviewing
	}
	return ""
}

// classify sorts the issues into states. planSaved returns when the issue's
// plan file was last saved, and false when the file is missing.
func classify(repo gh.Repo, planSaved func(int) (time.Time, bool), sessions map[int]string) []*item {
	open := map[int]*gh.Issue{}
	for i := range repo.Issues {
		open[repo.Issues[i].Number] = &repo.Issues[i]
	}
	prs := map[int]int{}
	for _, pr := range repo.PRs {
		for _, ref := range pr.ClosingIssuesReferences.Nodes {
			if ref.Repository.NameWithOwner == repo.Name {
				if _, ok := prs[ref.Number]; !ok {
					prs[ref.Number] = pr.Number
				}
			}
		}
	}

	var items []*item
	for _, is := range repo.Issues {
		it := &item{Issue: is, pr: prs[is.Number], mode: sessions[is.Number], labeled: is.HasLabel(gh.ReadyLabel)}
		it.blockers = blockers(repo.Name, open, &is)
		for _, ref := range is.BlockedBy.Nodes {
			if ref.State == "OPEN" && ref.Repository.NameWithOwner == repo.Name {
				it.directBlockers = append(it.directBlockers, ref.Number)
			}
		}
		if is.Parent != nil && is.Parent.Repository.NameWithOwner == repo.Name {
			it.parentNumber = is.Parent.Number
		}
		for _, sub := range is.SubIssues.Nodes {
			if sub.State == "OPEN" && sub.Repository.NameWithOwner == repo.Name {
				it.subs = append(it.subs, sub.Number)
			}
		}
		it.parent = len(it.subs) > 0
		saved, planned := planSaved(is.Number)
		switch {
		case it.mode != "":
			it.state = modeState(it.mode)
		case it.pr != 0:
			it.state = stateReview
		case len(it.blockers) > 0 || it.parent:
			it.state = stateBlocked
		case planned && saved.Before(is.Changed()):
			it.state = stateStale
		case planned:
			it.state = statePlanned
		default:
			it.state = stateUnplanned
		}
		items = append(items, it)
	}
	return items
}

// blockers lists the issue's open blockers and those of each open parent
// above it.
func blockers(repoName string, open map[int]*gh.Issue, is *gh.Issue) []string {
	seen := map[string]bool{}
	var names []string
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	visited := map[int]bool{}
	for cur := is; cur != nil && !visited[cur.Number]; {
		visited[cur.Number] = true
		for _, ref := range cur.BlockedBy.Nodes {
			if ref.State != "OPEN" {
				continue
			}
			if ref.Repository.NameWithOwner == repoName {
				add("#" + strconv.Itoa(ref.Number))
			} else {
				add(fmt.Sprintf("%s#%d", ref.Repository.NameWithOwner, ref.Number))
			}
		}
		if cur.Parent == nil || cur.Parent.Repository.NameWithOwner != repoName {
			break
		}
		cur = open[cur.Parent.Number]
	}
	sort.Slice(names, func(i, j int) bool { return blockerLess(names[i], names[j]) })
	return names
}

// blockerLess sorts this repository's issues first, by number.
func blockerLess(a, b string) bool {
	an, aerr := strconv.Atoi(strings.TrimPrefix(a, "#"))
	bn, berr := strconv.Atoi(strings.TrimPrefix(b, "#"))
	switch {
	case aerr == nil && berr == nil:
		return an < bn
	case aerr == nil:
		return true
	case berr == nil:
		return false
	}
	return a < b
}

// entry is one line of a group: an issue, or a parent heading over the
// sub-issues that follow it.
type entry struct {
	*item
	heading bool
	nested  bool
}

type group struct {
	title   string
	entries []entry
}

// groups follows the order of the workflow's steps.
func groups(items []*item) []group {
	var toPlan, planning, toBuild, building, toReview, reviewing, blocked, notReady []*item
	byNum := map[int]*item{}
	for _, it := range items {
		byNum[it.Number] = it
		if it.parent {
			continue
		}
		switch {
		case it.state == statePlanning:
			planning = append(planning, it)
		case it.state == stateBuilding:
			building = append(building, it)
		case it.state == stateReviewing:
			reviewing = append(reviewing, it)
		case it.state == stateReview:
			toReview = append(toReview, it)
		case it.state == stateBlocked:
			blocked = append(blocked, it)
		case !it.labeled:
			notReady = append(notReady, it)
		case it.state == statePlanned:
			toBuild = append(toBuild, it)
		default:
			toPlan = append(toPlan, it)
		}
	}
	return []group{
		{title: "Ready to plan", entries: arrange(toPlan, byNum)},
		{title: "Planning", entries: arrange(planning, byNum)},
		{title: "Ready to build", entries: arrange(toBuild, byNum)},
		{title: "Building", entries: arrange(building, byNum)},
		{title: "Ready to review", entries: arrange(toReview, byNum)},
		{title: "Reviewing", entries: arrange(reviewing, byNum)},
		{title: "Blocked", entries: arrange(blocked, byNum)},
		{title: "Not ready", entries: arrange(notReady, byNum)},
	}
}

// noOpenIssues tells the reader that an empty view comes from an empty
// repository rather than from a failed run.
const noOpenIssues = "This repository has no open issues."

// statusFilter holds the --search, --label, --blocked-by, --unblocked-by,
// --expand, --chain and --around flags and the issue numbers. An empty field matches every
// issue.
type statusFilter struct {
	search, label string
	// blockedBy is the issue that each listed issue must name as its own open
	// blocker, or 0.
	blockedBy int
	// unblocked lists only issues that have blockers, all of them closed.
	unblocked bool
	numbers   []int
	// ranges list the open issues inside them, next to numbers.
	ranges []issuerange.Range
	// typed holds the numbers typed as issues. Each one must be open.
	typed  []int
	expand bool
	chain  bool
	around bool
}

func (f statusFilter) empty() bool {
	return f.search == "" && f.label == "" && f.blockedBy == 0 && !f.unblocked && !f.hasNumbers()
}

// hasNumbers reports whether the filter names issues by number or range.
func (f statusFilter) hasNumbers() bool {
	return len(f.numbers) > 0 || len(f.ranges) > 0
}

// names reports whether n is one of the numbers or inside one of the
// ranges.
func (f statusFilter) names(n int) bool {
	return slices.Contains(f.numbers, n) || slices.ContainsFunc(f.ranges, func(r issuerange.Range) bool { return r.Contains(n) })
}

// named reports whether the issue is one of the numbers, or whether the
// filter lacks numbers. With expand, an issue under a named open parent at
// any level counts as named.
func (f statusFilter) named(it *item, byNum map[int]*item) bool {
	if !f.hasNumbers() || f.names(it.Number) {
		return true
	}
	if !f.expand {
		return false
	}
	visited := map[int]bool{it.Number: true}
	for p := byNum[it.parentNumber]; p != nil && !visited[p.Number]; p = byNum[p.parentNumber] {
		if f.names(p.Number) {
			return true
		}
		visited[p.Number] = true
	}
	return false
}

// closedBlockers reports whether the issue has its own blockers and all of
// them have closed. A parent's blockers are left out.
func (it *item) closedBlockers() bool {
	for _, ref := range it.BlockedBy.Nodes {
		if ref.State == "OPEN" {
			return false
		}
	}
	return len(it.BlockedBy.Nodes) > 0
}

func (f statusFilter) matches(it *item) bool {
	if !strings.Contains(strings.ToLower(it.Title), strings.ToLower(f.search)) {
		return false
	}
	if f.blockedBy != 0 && !slices.Contains(it.directBlockers, f.blockedBy) {
		return false
	}
	if f.unblocked && !it.closedBlockers() {
		return false
	}
	if f.label == "" {
		return true
	}
	for _, l := range it.Labels.Nodes {
		if strings.EqualFold(l.Name, f.label) {
			return true
		}
	}
	return false
}

// emptyMessage explains an empty view. With a filter, the repository may
// still have open issues that the filter left out.
func emptyMessage(f statusFilter) string {
	if f.empty() {
		return noOpenIssues
	}
	subject := "No open issue"
	if f.hasNumbers() {
		subject = "No named issue"
	}
	var conditions []string
	if f.label != "" {
		conditions = append(conditions, fmt.Sprintf("has the label %q", f.label))
	}
	if f.search != "" {
		conditions = append(conditions, fmt.Sprintf("has a title that contains %q", f.search))
	}
	if f.blockedBy != 0 {
		conditions = append(conditions, fmt.Sprintf("is blocked by #%d", f.blockedBy))
	}
	if f.unblocked {
		conditions = append(conditions, "waits only on closed blockers")
	}
	if len(conditions) == 0 {
		// The numbers are checked after the first fetch, so only a named
		// issue that closes during --watch leaves the view empty.
		return subject + " is open."
	}
	// Two "has" conditions share the verb, as in "has the label "bug" and a
	// title that contains "x"".
	if f.label != "" && f.search != "" {
		conditions[1] = strings.TrimPrefix(conditions[1], "has ")
	}
	return subject + " " + strings.Join(conditions, " and ") + "."
}

// filtered lists the issues that are named and match f, and every parent.
// Parents stay because arrange draws a parent's heading only over sub-issues
// that remain. A matching parent whose sub-issues all fail to match becomes a
// row, because its heading would have nothing under it.
func filtered(items []*item, f statusFilter) []*item {
	if f.empty() {
		return items
	}
	byNum := map[int]*item{}
	for _, it := range items {
		byNum[it.Number] = it
	}
	if f.chain || f.around {
		named := slices.Clone(f.numbers)
		for _, it := range items {
			if f.names(it.Number) && !slices.Contains(named, it.Number) {
				named = append(named, it.Number)
			}
		}
		f.ranges = nil
		f.numbers = chainNumbers(named, byNum)
		if f.around {
			f.numbers = append(f.numbers, blockedNumbers(named, items)...)
		}
	}
	matches := func(it *item) bool { return f.named(it, byNum) && f.matches(it) }
	var kept []*item
	for _, it := range items {
		switch {
		case it.parent && matches(it) && !anyMatch(it.subs, byNum, matches):
			// A copy, because --watch filters the same items on every frame.
			row := *it
			row.parent, row.hiddenSubs = false, len(it.subs)
			kept = append(kept, &row)
		case it.parent || matches(it):
			kept = append(kept, it)
		}
	}
	return kept
}

// chainNumbers lists the numbers and every open issue they wait on, at every
// level: each issue in a blocker note and each open sub-issue of a parent.
// A blocker in another repository stays out, because status reads
// blockers only from this repository.
func chainNumbers(numbers []int, byNum map[int]*item) []int {
	seen := map[int]bool{}
	var chain []int
	queue := slices.Clone(numbers)
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		it := byNum[n]
		if seen[n] || it == nil {
			continue
		}
		seen[n] = true
		chain = append(chain, n)
		for _, b := range it.blockers {
			if m, err := strconv.Atoi(strings.TrimPrefix(b, "#")); err == nil && strings.HasPrefix(b, "#") {
				queue = append(queue, m)
			}
		}
		queue = append(queue, it.subs...)
	}
	return chain
}

// blockedNumbers lists the open issues that name one of the numbers as their
// own blocker. An issue blocked only through its parent stays out, as it does
// with --blocked-by.
func blockedNumbers(numbers []int, items []*item) []int {
	var blocked []int
	for _, it := range items {
		if slices.ContainsFunc(it.directBlockers, func(b int) bool { return slices.Contains(numbers, b) }) {
			blocked = append(blocked, it.Number)
		}
	}
	return blocked
}

func anyMatch(numbers []int, byNum map[int]*item, matches func(*item) bool) bool {
	for _, n := range numbers {
		if it := byNum[n]; it != nil && matches(it) {
			return true
		}
	}
	return false
}

// emptyView reports whether every group lacks entries. items alone can't
// tell, because groups leaves parent issues out.
func emptyView(gs []group) bool {
	for _, g := range gs {
		if len(g.entries) > 0 {
			return false
		}
	}
	return true
}

// arrange lists the issues without an open parent first, then each parent
// heading with its sub-issues, all by number.
func arrange(rows []*item, byNum map[int]*item) []entry {
	sort.Slice(rows, func(i, j int) bool { return rows[i].Number < rows[j].Number })
	var entries []entry
	under := map[int][]*item{}
	var parents []int
	for _, r := range rows {
		if p := byNum[r.parentNumber]; p != nil && p.parent {
			if under[p.Number] == nil {
				parents = append(parents, p.Number)
			}
			under[p.Number] = append(under[p.Number], r)
			continue
		}
		entries = append(entries, entry{item: r})
	}
	sort.Ints(parents)
	for _, p := range parents {
		entries = append(entries, entry{item: byNum[p], heading: true})
		for _, r := range under[p] {
			entries = append(entries, entry{item: r, nested: true})
		}
	}
	return entries
}

func (e entry) note() string {
	note := e.stateNote()
	switch {
	case !e.queued:
	case note == "":
		note = "queued"
	default:
		note += ", queued"
	}
	return note
}

// stateNote is the note without the queue's mark.
func (e entry) stateNote() string {
	note := e.sessionNote()
	switch {
	case !e.ended || e.heading:
		return note
	case note == "":
		return "ended session"
	}
	return note + ", ended session"
}

// sessionNote is the note without an ended session's mark.
func (e entry) sessionNote() string {
	failed := ""
	if e.failed {
		failed = ", session failed"
	}
	switch {
	case e.heading:
		return ""
	case e.closed:
		return fmt.Sprintf("issue closed, run bot-sessions end %d", e.Number)
	case e.pr != 0 || e.mode != "":
		label := "session"
		switch {
		case e.pr != 0:
			label = fmt.Sprintf("PR #%d", e.pr) + failed
		case e.failed:
			label = "session failed"
		}
		if len(e.blockers) == 0 {
			return label
		}
		return label + ", blocked by " + strings.Join(e.blockers, ", ")
	case e.hiddenSubs > 0:
		subs := fmt.Sprintf("%d sub-issues", e.hiddenSubs)
		if e.hiddenSubs == 1 {
			subs = "1 sub-issue"
		}
		return strings.Join(append(slices.Clone(e.blockers), subs), ", ") + failed
	case e.state == stateBlocked:
		return strings.Join(e.blockers, ", ") + failed
	}
	return e.state + failed
}

// labels leaves gh.ReadyLabel out, because the group shows it.
func (e entry) labels() []string {
	var names []string
	for _, l := range e.Labels.Nodes {
		if !strings.EqualFold(l.Name, gh.ReadyLabel) {
			names = append(names, l.Name)
		}
	}
	return names
}

func (e entry) number() string {
	if e.nested {
		return "  #" + strconv.Itoa(e.Number)
	}
	return "#" + strconv.Itoa(e.Number)
}

// terminalWidth returns the width of w's terminal, or 0 when w
// isn't a terminal.
func terminalWidth(w io.Writer) int {
	if f, ok := w.(*os.File); ok {
		width, _ := consoleSize(f)
		return width
	}
	return 0
}

// terminalHeight returns the height of w's terminal, or 0 when
// w isn't a terminal.
func terminalHeight(w io.Writer) int {
	if f, ok := w.(*os.File); ok {
		_, height := consoleSize(f)
		return height
	}
	return 0
}

// writesToTerminal reports whether w writes to a terminal.
func writesToTerminal(w io.Writer) bool {
	if f, ok := w.(*os.File); ok {
		width, _ := consoleSize(f)
		return width > 0
	}
	return false
}

// minTitleWidth is the narrowest title column worth wrapping into. Below it,
// the title stays on one row and the terminal wraps it.
const minTitleWidth = 20

// wrapNoteWidth is the state column's width when titles need more room. A
// long list of blockers then wraps instead of pushing the titles to wrap. The
// column never gets narrower than its longest word, which keeps an issue
// reference in another repository on one line.
const wrapNoteWidth = 20

// writeStatus prints the number, the state, the labels and then the title.
// Rows wrap only when they don't fit the terminal: the state column narrows
// first, the labels go one per line, and then each state and title wraps at
// spaces onto lines under its column. Rows stay one column short of width,
// because some consoles add a blank line after a row that fills the last
// column.
func writeStatus(w io.Writer, items []*item, width int, f statusFilter) {
	gs := groups(filtered(items, f))
	if emptyView(gs) {
		fmt.Fprintln(w, emptyMessage(f))
		return
	}
	// text/tabwriter would align each group on its own, because the group
	// headings end its column blocks.
	numWidth, noteWidth, longestNoteWord, labelWidth, longestLabel, longest := 0, 0, 0, 0, 0, 0
	for _, g := range gs {
		for _, e := range g.entries {
			numWidth = max(numWidth, len(e.number()))
			noteWidth = max(noteWidth, utf8.RuneCountInString(e.note()))
			for _, word := range strings.Fields(e.note()) {
				longestNoteWord = max(longestNoteWord, utf8.RuneCountInString(word))
			}
			labelWidth = max(labelWidth, utf8.RuneCountInString(strings.Join(e.labels(), ", ")))
			for _, l := range e.labels() {
				longestLabel = max(longestLabel, utf8.RuneCountInString(l))
			}
			longest = max(longest, utf8.RuneCountInString(e.Title))
		}
	}
	titleWidth := func(noteWidth, labelWidth int) int {
		used := 2 + numWidth + 2 + noteWidth + 2
		if labelWidth > 0 {
			used += labelWidth + 2
		}
		return width - 1 - used
	}
	wrap := false
	if width > 0 && titleWidth(noteWidth, labelWidth) < longest {
		narrow := min(noteWidth, max(wrapNoteWidth, longestNoteWord))
		if wrap = titleWidth(narrow, longestLabel) >= minTitleWidth; wrap {
			noteWidth, labelWidth = narrow, longestLabel
		}
	}
	for _, g := range gs {
		if len(g.entries) == 0 {
			continue
		}
		fmt.Fprintln(w, g.title)
		for _, e := range g.entries {
			notes, labels, titles := []string{e.note()}, []string{strings.Join(e.labels(), ", ")}, []string{e.Title}
			if wrap {
				notes, labels, titles = wrapTitle(e.note(), noteWidth), e.labels(), wrapTitle(e.Title, titleWidth(noteWidth, labelWidth))
			}
			for i := range max(len(notes), len(labels), len(titles)) {
				num := ""
				if i == 0 {
					num = e.number()
				}
				row := "  " + pad(num, numWidth) + "  " + pad(cell(notes, i), noteWidth) + "  "
				if labelWidth > 0 {
					row += pad(cell(labels, i), labelWidth) + "  "
				}
				fmt.Fprintln(w, strings.TrimRight(row+cell(titles, i), " "))
			}
		}
	}
}

// cell returns line i of a wrapped column, or "" below its last line.
func cell(lines []string, i int) string {
	if i < len(lines) {
		return lines[i]
	}
	return ""
}

// wrapTitle splits title into lines of at most width runes, breaking at
// spaces. A word longer than width is cut at width.
func wrapTitle(title string, width int) []string {
	var words []string
	for _, word := range strings.Fields(title) {
		for utf8.RuneCountInString(word) > width {
			r := []rune(word)
			words = append(words, string(r[:width]))
			word = string(r[width:])
		}
		words = append(words, word)
	}
	return packWords(words, width)
}

// packWords joins words with spaces into lines at most width runes wide. A
// word wider than width gets a line of its own.
func packWords(words []string, width int) []string {
	var lines []string
	line := ""
	for _, word := range words {
		switch {
		case line == "":
			line = word
		case utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) <= width:
			line += " " + word
		default:
			lines = append(lines, line)
			line = word
		}
	}
	return append(lines, line)
}

var markdownEscaper = strings.NewReplacer(
	`\`, `\\`, `*`, `\*`, `_`, `\_`, `[`, `\[`, `]`, `\]`, `<`, `\<`, `>`, `\>`,
)

// escapeTitle keeps a title from turning into emphasis, a link or an HTML
// tag. Code spans stay as they are, because GitHub shows them in titles as
// code and a backslash inside one would show.
func escapeTitle(title string) string {
	parts := strings.Split(title, "`")
	for i := range parts {
		// An odd part sits between two backticks, unless it is the last part
		// after an unpaired backtick.
		if i%2 == 0 || i == len(parts)-1 {
			parts[i] = markdownEscaper.Replace(parts[i])
		}
	}
	// An unpaired backtick would pair with the first label's code span.
	if len(parts)%2 == 0 {
		last := len(parts) - 1
		return strings.Join(parts[:last], "`") + "\\`" + parts[last]
	}
	return strings.Join(parts, "`")
}

// writeMarkdown prints each group as a heading over a list, with sub-issues
// nested under their parent. Each row shows the title, then the labels.
func writeMarkdown(w io.Writer, items []*item, f statusFilter) {
	gs := groups(filtered(items, f))
	if emptyView(gs) {
		fmt.Fprintln(w, emptyMessage(f))
		return
	}
	first := true
	for _, g := range gs {
		if len(g.entries) == 0 {
			continue
		}
		if !first {
			fmt.Fprintln(w)
		}
		first = false
		fmt.Fprintf(w, "## %s\n\n", g.title)
		for _, e := range g.entries {
			indent := ""
			if e.nested {
				indent = "  "
			}
			title := escapeTitle(e.Title)
			// A code span shows a label's text as it is, without escaping.
			for _, l := range e.labels() {
				title += " `" + l + "`"
			}
			if e.heading {
				if note := e.note(); note != "" {
					title += " (" + note + ")"
				}
				fmt.Fprintf(w, "- #%d %s\n", e.Number, title)
				continue
			}
			fmt.Fprintf(w, "%s- #%d %s (%s)\n", indent, e.Number, title, e.note())
		}
	}
}

func pad(s string, width int) string {
	return s + strings.Repeat(" ", width-utf8.RuneCountInString(s))
}
