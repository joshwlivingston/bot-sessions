package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/joshwlivingston/bot-sessions/internal/keys"
	"github.com/joshwlivingston/bot-sessions/internal/transcript"
	"github.com/spf13/cobra"
)

func newStatusCmd() *cobra.Command {
	var opts statusOptions
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(statusUsage, "bot-sessions "),
		Short:       "show which open issues are executing, ready or blocked",
		Annotations: toolsAnnotation("git", "gh"),
	}
	cmd.RunE = runE(func(args []string, stdout, stderr io.Writer) int {
		opts.intervalSet = cmd.Flags().Changed("interval")
		return runStatus(opts, args, stdout, stderr)
	})
	flags := cmd.Flags()
	flags.BoolVarP(&opts.md, "md", "M", false, "print the view as Markdown")
	flags.BoolVarP(&opts.watch, "watch", "w", false, "keep the view open and refresh it. Arrow keys, Page Up, Page Down, Home and End scroll it, and q stops it")
	flags.DurationVarP(&opts.interval, "interval", "i", 30*time.Second, "time between refreshes with --watch")
	flags.StringVarP(&opts.filter.search, "search", "S", "", "list only issues whose title contains this text, ignoring case")
	flags.StringVarP(&opts.filter.label, "label", "l", "", "list only issues with this label, ignoring case")
	flags.StringVarP(&opts.blockedBy, "blocked-by", "B", "", "list only issues that this issue blocks directly")
	flags.BoolVarP(&opts.filter.unblocked, "unblocked-by", "u", false, "list only issues whose blockers have all closed")
	flags.BoolVarP(&opts.filter.expand, "expand", "e", false, "with issue numbers, also list each named parent's open sub-issues, at every level")
	flags.BoolVarP(&opts.filter.chain, "chain", "c", false, "with issue numbers, also list every open issue they wait on: blockers, parents' blockers and sub-issues, at every level")
	flags.BoolVarP(&opts.filter.around, "around", "a", false, "with issue numbers, also list every open issue they wait on, as --chain does, and every open issue they block directly")
	return cmd
}

const statusUsage = "bot-sessions status [--search TEXT] [--label LABEL] [--blocked-by N] [--unblocked-by] [--md | --watch [--interval DURATION]] [--expand] [--chain] [--around] [N...]"

type statusOptions struct {
	md, watch bool
	interval  time.Duration
	// intervalSet is whether --interval was given.
	intervalSet bool
	// blockedBy is the --blocked-by value as typed.
	blockedBy string
	filter    statusFilter
}

func runStatus(opts statusOptions, args []string, stdout, stderr io.Writer) int {
	if opts.blockedBy != "" {
		n, err := strconv.Atoi(opts.blockedBy)
		if err != nil || n < 1 {
			fmt.Fprintf(stderr, "bot-sessions status: --blocked-by: %q is not an issue number\n", opts.blockedBy)
			return 2
		}
		opts.filter.blockedBy = n
	}
	seen := map[int]bool{}
	for _, a := range args {
		n, err := strconv.Atoi(a)
		switch {
		case err != nil || n < 1:
			fmt.Fprintf(stderr, "bot-sessions status: %q is not an issue number\n", a)
			return 2
		case !seen[n]:
			seen[n] = true
			opts.filter.numbers = append(opts.filter.numbers, n)
		}
	}
	if opts.filter.expand && len(opts.filter.numbers) == 0 {
		fmt.Fprintln(stderr, "bot-sessions status: --expand needs issue numbers")
		return 2
	}
	if opts.filter.chain && len(opts.filter.numbers) == 0 {
		fmt.Fprintln(stderr, "bot-sessions status: --chain needs issue numbers")
		return 2
	}
	if opts.filter.around && len(opts.filter.numbers) == 0 {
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
	if !preflight("status", stderr) {
		return 1
	}
	if opts.watch {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		return watchStatus(ctx, stdout, stderr, opts.interval, opts.filter)
	}
	items, err := status(context.Background())
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions status: %v\n", err)
		return 1
	}
	if !reportMissing(stderr, items, opts.filter.numbers) {
		return 2
	}
	if opts.md {
		writeMarkdown(stdout, items, opts.filter)
	} else {
		writeStatus(stdout, items, termWidth(stdout), opts.filter)
	}
	return 0
}

// missingIssues lists the numbers that are not open issues in items.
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

// reportMissing prints a line for each number that is not an open issue,
// and reports whether every number is one.
func reportMissing(stderr io.Writer, items []*item, numbers []int) bool {
	missing := missingIssues(items, numbers)
	for _, n := range missing {
		fmt.Fprintf(stderr, "bot-sessions status: #%d is not an open issue in this repository\n", n)
	}
	return len(missing) == 0
}

// clearScreen moves the cursor home and clears to the end of the screen.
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

// watchKeys turns on raw input and returns the keys that the watch reads, with
// a function that restores the console. The channel is nil when stdin or
// stdout isn't a terminal. Tests replace it.
var watchKeys = func() (<-chan keys.Key, func()) {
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
// known height, it shows the window of the frame that starts at row top, and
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

// enter switches to the alternate screen.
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

// now lets tests fix the clock.
var now = time.Now

// sleep waits for d and reports false if ctx ends first. Tests replace it.
var sleep = func(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// watchStatus redraws the view every interval until ctx ends. After a failed
// refresh, the last view stays on screen with the error under it. When stdout
// isn't a terminal, each view follows the one before it as plain text, and a
// failed refresh adds only its error.
func watchStatus(ctx context.Context, stdout, stderr io.Writer, interval time.Duration, f statusFilter) int {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	terminal := isTerminal(stdout)
	scr := &screen{
		w:      stdout,
		width:  func() int { return termWidth(stdout) },
		height: func() int { return termHeight(stdout) },
	}
	// A file or pipe would keep every spinner frame and erase code.
	spin := func(string) {}
	hint := "Press Ctrl+C to stop."
	if terminal {
		spin = scr.spin
		ks, restore := watchKeys()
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
	start := now()
	items, err := refresh(ctx, spin)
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
	if !reportMissing(stderr, items, f.numbers) {
		return 2
	}
	// The interval runs from the start of each refresh, because a fetch
	// takes seconds and the header promises the interval.
	wait := func() bool { return sleep(ctx, interval-now().Sub(start)) }
	updated := now()
	// draw shows the last view, with note under it when note is set.
	draw := func(note string) {
		var frame bytes.Buffer
		fmt.Fprintf(&frame, "Updated %s. Refreshes every %v. %s\n\n", updated.Format("15:04:05"), interval, hint)
		// The width is read for each frame, so the view follows a resized window.
		writeStatus(&frame, items, termWidth(stdout), f)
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
		start = now()
		next, err := refresh(ctx, spin)
		if ctx.Err() != nil {
			return 0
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
		items, updated = next, now()
		if !terminal {
			fmt.Fprintln(stdout)
		}
		draw("")
	}
	return 0
}

const spinner = `|/-\`

// spinEvery is how often the spinner turns. Tests slow it down.
var spinEvery = 200 * time.Millisecond

// refresh runs status and passes the spinner's text to spin until it ends.
// A fetch can take longer than the interval, and the screen would otherwise
// sit unchanged while it runs. refresh gives up on status when ctx ends,
// because git and gh can take seconds to stop and Ctrl+C would otherwise
// wait for them.
func refresh(ctx context.Context, spin func(string)) ([]*item, error) {
	type result struct {
		items []*item
		err   error
	}
	done := make(chan result, 1)
	go func() {
		items, err := status(ctx)
		done <- result{items, err}
	}()
	spin(fmt.Sprintf("Refreshing %c", spinner[0]))
	defer spin("")
	tick := time.NewTicker(spinEvery)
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

// status reads the repository's open issues and pull requests from GitHub
// and its plan files from disk.
func status(ctx context.Context) ([]*item, error) {
	worktrees, err := worktreePaths()
	if err != nil {
		return nil, err
	}
	// Plan files are gitignored, so they live in the main worktree only.
	root := worktrees[0]
	repo, err := loadRepo(ctx, root, upstreamRemote(root))
	if err != nil {
		return nil, err
	}
	planSaved := func(n int) (time.Time, bool) {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(planFile(n))))
		if err != nil {
			return time.Time{}, false
		}
		return info.ModTime(), true
	}
	sessions, err := executeSessions(worktrees)
	if err != nil {
		return nil, err
	}
	return classify(repo, planSaved, sessions), nil
}

// worktreePaths lists the repository's worktrees, the main one first. The
// main one holds the plan files and the config. In a bare repository, it is
// the linked worktree on the branch that the bare HEAD names, and the bare
// folder leaves the list, since it lacks a working tree.
func worktreePaths() ([]string, error) {
	out, err := exec.Command("git", "worktree", "list", "--porcelain").Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, errors.New("git is not installed or not on PATH")
	}
	if err != nil {
		return nil, errors.New("not inside a Git repository")
	}
	type entry struct {
		path, branch string
		bare         bool
	}
	var entries []entry
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimRight(line, "\r")
		if p, ok := strings.CutPrefix(line, "worktree "); ok {
			entries = append(entries, entry{path: p})
			continue
		}
		if len(entries) == 0 {
			continue
		}
		e := &entries[len(entries)-1]
		if b, ok := strings.CutPrefix(line, "branch "); ok {
			e.branch = b
		} else if line == "bare" {
			e.bare = true
		}
	}
	if len(entries) == 0 {
		return nil, errors.New("git worktree list printed no worktree")
	}
	if !entries[0].bare {
		paths := make([]string, len(entries))
		for i, e := range entries {
			paths[i] = e.path
		}
		return paths, nil
	}
	head, err := exec.Command("git", "-C", entries[0].path, "symbolic-ref", "-q", "HEAD").Output()
	if err != nil {
		return nil, errors.New("bare repository: HEAD names no branch")
	}
	branch := strings.TrimSpace(string(head))
	var main string
	var others []string
	for _, e := range entries[1:] {
		if e.branch == branch && main == "" {
			main = e.path
		} else {
			others = append(others, e.path)
		}
	}
	if main == "" {
		return nil, fmt.Errorf("bare repository: check out %s in a worktree to hold the plan files", strings.TrimPrefix(branch, "refs/heads/"))
	}
	return append([]string{main}, others...), nil
}

type issueRef struct {
	Number     int    `json:"number"`
	State      string `json:"state"`
	Repository struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
}

type refList struct {
	Nodes []issueRef `json:"nodes"`
}

type ghIssue struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	Parent    *issueRef `json:"parent"`
	BlockedBy refList   `json:"blockedBy"`
	SubIssues refList   `json:"subIssues"`
	Labels    struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"labels"`
	changeTimes
}

// changeTimes are the GitHub fields that together tell when an issue last
// changed. updatedAt misses labels, blockers, the parent and sub-issues,
// which show up only as timeline events.
type changeTimes struct {
	UpdatedAt    time.Time  `json:"updatedAt"`
	LastEditedAt *time.Time `json:"lastEditedAt"`
	Timeline     struct {
		UpdatedAt *time.Time `json:"updatedAt"`
	} `json:"timelineItems"`
}

// changed returns when the issue last changed.
func (c changeTimes) changed() time.Time {
	latest := c.UpdatedAt
	later := func(t *time.Time) {
		if t != nil && t.After(latest) {
			latest = *t
		}
	}
	later(c.LastEditedAt)
	later(c.Timeline.UpdatedAt)
	return latest
}

type ghPR struct {
	Number                  int     `json:"number"`
	ClosingIssuesReferences refList `json:"closingIssuesReferences"`
}

type repoData struct {
	name   string
	issues []ghIssue
	prs    []ghPR
}

type repoResponse struct {
	Data struct {
		Repository struct {
			NameWithOwner string `json:"nameWithOwner"`
			Issues        struct {
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
				Nodes []ghIssue `json:"nodes"`
			} `json:"issues"`
			PullRequests struct {
				Nodes []ghPR `json:"nodes"`
			} `json:"pullRequests"`
		} `json:"repository"`
	} `json:"data"`
}

const refFields = `number state repository { nameWithOwner }`

const changeFields = `updatedAt lastEditedAt timelineItems(last: 1) { updatedAt }`

const repoQuery = `query($owner: String!, $name: String!, $cursor: String) {
  repository(owner: $owner, name: $name) {
    nameWithOwner
    issues(states: OPEN, first: 100, after: $cursor, orderBy: {field: CREATED_AT, direction: ASC}) {
      pageInfo { hasNextPage endCursor }
      nodes {
        number title ` + changeFields + `
        parent { ` + refFields + ` }
        blockedBy(first: 50) { nodes { ` + refFields + ` } }
        subIssues(first: 100) { nodes { ` + refFields + ` } }
        labels(first: 20, orderBy: {field: NAME, direction: ASC}) { nodes { name } }
      }
    }
    pullRequests(states: OPEN, first: 100) {
      nodes { number closingIssuesReferences(first: 50) { nodes { ` + refFields + ` } } }
    }
  }
}`

// fetchRepo runs one page of repoQuery. Tests replace it.
var fetchRepo = func(ctx context.Context, root, remote, cursor string) ([]byte, error) {
	// gh fills in {owner} and {repo} from GH_REPO.
	args := []string{"graphql", "-F", "owner={owner}", "-F", "name={repo}", "-f", "query=" + repoQuery}
	if cursor != "" {
		args = append(args, "-f", "cursor="+cursor)
	}
	cmd, err := ghAPI(ctx, root, remote, args...)
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, errors.New("gh is not installed or not on PATH")
	}
	if err != nil {
		return nil, fmt.Errorf("gh api graphql: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func loadRepo(ctx context.Context, root, remote string) (repoData, error) {
	var repo repoData
	cursor := ""
	for {
		out, err := fetchRepo(ctx, root, remote, cursor)
		if err != nil {
			return repoData{}, err
		}
		var resp repoResponse
		if err := json.Unmarshal(out, &resp); err != nil {
			return repoData{}, fmt.Errorf("reading the gh api graphql output: %v", err)
		}
		r := resp.Data.Repository
		if cursor == "" {
			repo.name = r.NameWithOwner
			repo.prs = r.PullRequests.Nodes
		}
		repo.issues = append(repo.issues, r.Issues.Nodes...)
		if !r.Issues.PageInfo.HasNextPage {
			return repo, nil
		}
		cursor = r.Issues.PageInfo.EndCursor
	}
}

// claudeProjectsDir returns the folder where Claude Code keeps one folder of
// session transcripts per working directory. Tests replace it.
var claudeProjectsDir = func() string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "projects")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "projects")
}

// projectSlug is the name Claude Code gives the transcript folder of a
// working directory.
func projectSlug(dir string) string {
	return strings.Map(func(r rune) rune {
		if r < utf8.RuneSelf && isAlnum(byte(r)) {
			return r
		}
		return '-'
	}, dir)
}

// executeSessions finds the issues for which a Claude Code session started
// in one of the worktrees with the execute prompt. A transcript that fails
// to read is skipped, because sessions only add to what GitHub shows.
func executeSessions(worktrees []string) (map[int]bool, error) {
	promptRE := regexp.MustCompile(`^execute (\d+)$`)
	projects := claudeProjectsDir()
	if projects == "" {
		return nil, nil
	}
	dirs, err := os.ReadDir(projects)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Claude Code names a transcript folder after the session's working
	// directory. Drive letters can differ in case.
	slugs := map[string]bool{}
	for _, w := range worktrees {
		slugs[strings.ToLower(projectSlug(w))] = true
	}
	sessions := map[int]bool{}
	for _, d := range dirs {
		if !d.IsDir() || !slugs[strings.ToLower(d.Name())] {
			continue
		}
		folder := filepath.Join(projects, d.Name())
		files, err := os.ReadDir(folder)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			prompt, cwd, err := firstPrompt(filepath.Join(folder, f.Name()))
			if err != nil {
				continue
			}
			m := promptRE.FindStringSubmatch(prompt)
			if m == nil || !inWorktree(cwd, worktrees) {
				continue
			}
			n, _ := strconv.Atoi(m[1])
			sessions[n] = true
		}
	}
	return sessions, nil
}

// firstPrompt reads a transcript up to its first user message that Claude
// Code did not add itself.
func firstPrompt(path string) (prompt, cwd string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 64<<20)
	for sc.Scan() {
		var line transcript.Line
		if json.Unmarshal(sc.Bytes(), &line) != nil || line.Type != "user" || line.IsMeta {
			continue
		}
		return strings.TrimSpace(transcript.ContentText(line.Message.Content)), line.Cwd, nil
	}
	return "", "", sc.Err()
}

func inWorktree(cwd string, worktrees []string) bool {
	if cwd == "" {
		return false
	}
	cwd = filepath.Clean(cwd)
	for _, w := range worktrees {
		w = filepath.Clean(w)
		if cwd == w || runtime.GOOS == "windows" && strings.EqualFold(cwd, w) {
			return true
		}
	}
	return false
}

const (
	stateExecuting = "executing"
	stateBlocked   = "blocked"
	statePlanned   = "planned"
	stateStale     = "stale"
	stateUnplanned = "unplanned"
)

// item is one open issue and what the view shows about it.
type item struct {
	ghIssue
	state string
	pr    int
	// session is set when a Claude Code session started with the issue's
	// execute prompt.
	session bool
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
}

// classify sorts the issues into states. planSaved returns when the issue's
// plan file was last saved, and false when the file is missing.
func classify(repo repoData, planSaved func(int) (time.Time, bool), sessions map[int]bool) []*item {
	open := map[int]*ghIssue{}
	for i := range repo.issues {
		open[repo.issues[i].Number] = &repo.issues[i]
	}
	prs := map[int]int{}
	for _, pr := range repo.prs {
		for _, ref := range pr.ClosingIssuesReferences.Nodes {
			if ref.Repository.NameWithOwner == repo.name {
				if _, ok := prs[ref.Number]; !ok {
					prs[ref.Number] = pr.Number
				}
			}
		}
	}

	var items []*item
	for _, is := range repo.issues {
		it := &item{ghIssue: is, pr: prs[is.Number], session: sessions[is.Number]}
		it.blockers = blockers(repo.name, open, &is)
		for _, ref := range is.BlockedBy.Nodes {
			if ref.State == "OPEN" && ref.Repository.NameWithOwner == repo.name {
				it.directBlockers = append(it.directBlockers, ref.Number)
			}
		}
		if is.Parent != nil && is.Parent.Repository.NameWithOwner == repo.name {
			it.parentNumber = is.Parent.Number
		}
		for _, sub := range is.SubIssues.Nodes {
			if sub.State == "OPEN" && sub.Repository.NameWithOwner == repo.name {
				it.subs = append(it.subs, sub.Number)
			}
		}
		it.parent = len(it.subs) > 0
		saved, planned := planSaved(is.Number)
		switch {
		case it.pr != 0 || it.session:
			it.state = stateExecuting
		case len(it.blockers) > 0 || it.parent:
			it.state = stateBlocked
		case planned && saved.Before(is.changed()):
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
func blockers(repoName string, open map[int]*ghIssue, is *ghIssue) []string {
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

func groups(items []*item) []group {
	var executing, ready, blocked []*item
	byNum := map[int]*item{}
	for _, it := range items {
		byNum[it.Number] = it
		if it.parent {
			continue
		}
		switch it.state {
		case stateExecuting:
			executing = append(executing, it)
		case stateBlocked:
			blocked = append(blocked, it)
		default:
			ready = append(ready, it)
		}
	}
	return []group{
		{title: "Executing", entries: arrange(executing, byNum)},
		{title: "Ready now", entries: arrange(ready, byNum)},
		{title: "Blocked", entries: arrange(blocked, byNum)},
	}
}

// noOpenIssues tells the reader that an empty view comes from an empty
// repository and not from a failed run.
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
	expand    bool
	chain     bool
	around    bool
}

func (f statusFilter) empty() bool {
	return f.search == "" && f.label == "" && f.blockedBy == 0 && !f.unblocked && len(f.numbers) == 0
}

// named reports whether the issue is one of the numbers, or whether the
// filter lacks numbers. With expand, an issue under a named open parent at
// any level counts as named.
func (f statusFilter) named(it *item, byNum map[int]*item) bool {
	if len(f.numbers) == 0 || slices.Contains(f.numbers, it.Number) {
		return true
	}
	if !f.expand {
		return false
	}
	visited := map[int]bool{it.Number: true}
	for p := byNum[it.parentNumber]; p != nil && !visited[p.Number]; p = byNum[p.parentNumber] {
		if slices.Contains(f.numbers, p.Number) {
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
	if len(f.numbers) > 0 {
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
		named := f.numbers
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
// A blocker in another repository stays out, because its blockers are
// unknown here.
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

// readyNow lists the issues that the view shows under "Ready now", by
// number. Parent headings stay out, because a parent gets no session.
func readyNow(items []*item) []int {
	var issues []int
	for _, g := range groups(items) {
		if g.title != "Ready now" {
			continue
		}
		for _, e := range g.entries {
			if !e.heading {
				issues = append(issues, e.Number)
			}
		}
	}
	sort.Ints(issues)
	return issues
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
	switch {
	case e.heading:
		return ""
	case e.pr != 0 || e.session:
		label := "session"
		if e.pr != 0 {
			label = fmt.Sprintf("PR #%d", e.pr)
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
		return strings.Join(append(slices.Clone(e.blockers), subs), ", ")
	case e.state == stateBlocked:
		return strings.Join(e.blockers, ", ")
	}
	return e.state
}

func (e entry) labels() []string {
	var names []string
	for _, l := range e.Labels.Nodes {
		names = append(names, l.Name)
	}
	return names
}

func (e entry) number() string {
	if e.nested {
		return "  #" + strconv.Itoa(e.Number)
	}
	return "#" + strconv.Itoa(e.Number)
}

// termWidth returns the width of the terminal that w writes to, or 0 when w
// isn't a terminal. Tests replace it.
var termWidth = func(w io.Writer) int {
	if f, ok := w.(*os.File); ok {
		width, _ := consoleSize(f)
		return width
	}
	return 0
}

// termHeight returns the height of the terminal that w writes to, or 0 when
// w isn't a terminal. Tests replace it.
var termHeight = func(w io.Writer) int {
	if f, ok := w.(*os.File); ok {
		_, height := consoleSize(f)
		return height
	}
	return 0
}

// isTerminal reports whether w writes to a terminal. Tests replace it.
var isTerminal = func(w io.Writer) bool {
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
// long list of blockers then wraps instead of pushing the titles to wrap.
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
	numWidth, noteWidth, labelWidth, longestLabel, longest := 0, 0, 0, 0, 0
	for _, g := range gs {
		for _, e := range g.entries {
			numWidth = max(numWidth, len(e.number()))
			noteWidth = max(noteWidth, utf8.RuneCountInString(e.note()))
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
		narrow := min(noteWidth, wrapNoteWidth)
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
	var lines []string
	line := ""
	for _, word := range strings.Fields(title) {
		for utf8.RuneCountInString(word) > width {
			if line != "" {
				lines = append(lines, line)
				line = ""
			}
			r := []rune(word)
			lines = append(lines, string(r[:width]))
			word = string(r[width:])
		}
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

func isAlnum(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}
