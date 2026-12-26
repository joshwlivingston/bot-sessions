package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/joshwlivingston/bot-sessions/internal/keys"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

func newTUICmd(e *env) *cobra.Command {
	const summary = "watch running sessions in a terminal"
	return &cobra.Command{
		Use:         "tui",
		Short:       summary,
		Long:        summary + "\n\nRun bot-sessions tui in a terminal to see every main worktree. Use bot-sessions -C DIR tui to see only sessions from DIR's main worktree.\n\nUse the Up and Down arrows to select a session. Press q to quit and leave the sessions running.",
		Annotations: withoutApproval(nil),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			if len(args) != 0 {
				fmt.Fprintln(stderr, "usage: bot-sessions tui")
				return 2
			}
			if err := e.runTUI(stdout); err != nil {
				fmt.Fprintf(stderr, "bot-sessions tui: %v\n", err)
				return 1
			}
			return 0
		}),
	}
}

func (e *env) runTUI(out io.Writer) error {
	if e.termWidth(out) == 0 || !stdinTerminal() {
		return errors.New("run this command in a terminal")
	}
	v, err := e.newTUI()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	restore, err := keys.Raw(os.Stdin)
	if err != nil {
		return err
	}
	defer restore()
	return v.watch(ctx, out, keys.Read(os.Stdin))
}

type paneID struct {
	name    string
	started time.Time
}

type tuiRow struct {
	paneID
	root, heading, label string
}

type tui struct {
	e      *env
	r      runner.Runner
	root   string
	rows   []tuiRow
	index  int
	screen string
}

func (e *env) newTUI() (*tui, error) {
	v := &tui{e: e, r: e.newRunner(e)}
	if len(e.callerDirs) > 0 {
		root, err := e.sessionsRoot(e)
		if err != nil {
			return nil, err
		}
		v.root = root
	}
	return v, nil
}

func (v *tui) list() ([]tuiRow, error) {
	infos, err := v.r.List(v.root)
	if err != nil {
		return nil, err
	}
	var rows []tuiRow
	roots := map[string]string{}
	for _, info := range infos {
		root := info.Options[runner.RootOption]
		if info.Dead || root == "" {
			continue
		}
		s := session.FromInfo(info)
		if v.e.processState(s) != "running" {
			continue
		}
		base := filepath.Base(root)
		if prev, ok := roots[base]; ok && prev != root {
			roots[base] = ""
		} else {
			roots[base] = root
		}
		rows = append(rows, tuiRow{
			paneID: paneID{s.Name, s.Started.UTC()}, root: root, heading: base,
			label: strings.TrimSpace(s.Label() + " " + s.Mode),
		})
	}
	for i, row := range rows {
		if roots[row.heading] == "" {
			rows[i].heading = row.root
		}
	}
	slices.SortFunc(rows, func(a, b tuiRow) int {
		if a.root != b.root {
			return strings.Compare(a.root, b.root)
		}
		return strings.Compare(a.name, b.name)
	})
	return rows, nil
}

func (v *tui) selected() paneID {
	if len(v.rows) == 0 {
		return paneID{}
	}
	return v.rows[v.index].paneID
}

func (v *tui) refresh(rows []tuiRow) {
	old := v.selected()
	v.rows = rows
	v.index = max(0, min(v.index, len(rows)-1))
	for i, row := range rows {
		if row.paneID == old {
			v.index = i
			break
		}
	}
	if v.selected() != old {
		v.screen = ""
	}
}

func (v *tui) move(delta int) {
	i := max(0, min(v.index+delta, len(v.rows)-1))
	if i != v.index {
		v.index, v.screen = i, ""
	}
}

func (v *tui) frame(width, height int) string {
	width, height = max(1, width), max(1, height)
	var lines []string
	cursor, heading := 0, 0
	for i, row := range v.rows {
		if i == 0 || row.root != v.rows[i-1].root {
			if i <= v.index {
				heading = len(lines)
			}
			lines = append(lines, row.heading)
		}
		prefix := "  "
		if i == v.index {
			prefix = "> "
			cursor = len(lines)
		}
		lines = append(lines, prefix+row.label)
	}
	if len(lines) == 0 {
		lines = append(lines, "No running sessions.")
	}
	limit := min(len(lines), max(1, height/3))
	top := max(0, cursor+1-limit)
	if top > 0 && limit > 1 {
		if top > heading {
			lines[top] = lines[heading]
		} else {
			top = min(heading, len(lines)-limit)
		}
	}
	lines = lines[top:min(len(lines), top+limit)]
	lines = append(lines, "List | Up/Down select | q quit")
	pane := wrapRows(strings.Split(strings.TrimRight(v.screen, "\n "), "\n"), width)
	lines = append(lines, pane[max(0, len(pane)-max(0, height-len(lines))):]...)
	lines = lines[:min(height, len(lines))]
	for i, line := range lines {
		runes := []rune(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, line))
		lines[i] = string(runes[:min(width, len(runes))])
	}
	return strings.Join(lines, "\r\n")
}

func (v *tui) watch(ctx context.Context, out io.Writer, input <-chan keys.Key) error {
	s := screen{w: out}
	s.enter()
	defer s.leave()
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	type listing struct {
		rows []tuiRow
		err  error
	}
	lists := make(chan listing, 1)
	listingNow := false
	poll := func() {
		if listingNow {
			return
		}
		listingNow = true
		go func() {
			rows, err := v.list()
			lists <- listing{rows, err}
		}()
	}
	var captures chan string
	capture := func() {
		id := v.selected()
		if id.name == "" {
			captures = nil
			return
		}
		// Replacing the channel discards any late result for the old selection.
		captures = make(chan string, 1)
		go func(ch chan string) {
			text, err := v.r.Capture(id.name)
			if err != nil {
				text = "Pane unavailable."
			}
			ch <- text
		}(captures)
	}
	poll()
	last := ""
	for {
		old := v.selected()
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			poll()
		case list := <-lists:
			listingNow = false
			if list.err != nil {
				return list.err
			}
			v.refresh(list.rows)
			if captures == nil && v.selected() == old {
				capture()
			}
		case text := <-captures:
			v.screen, captures = text, nil
		case key, ok := <-input:
			if !ok || key == keys.Quit {
				return nil
			}
			switch key {
			case keys.Up:
				v.move(-1)
			case keys.Down:
				v.move(1)
			}
		}
		if old != v.selected() {
			capture()
		}
		frame := v.frame(v.e.termWidth(out), v.e.termHeight(out))
		if frame != last {
			if _, err := io.WriteString(out, clearScreen+frame); err != nil {
				return err
			}
			last = frame
		}
	}
}
