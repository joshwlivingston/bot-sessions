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

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/codex"
	"github.com/joshwlivingston/bot-sessions/internal/keys"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/rivo/uniseg"
	"github.com/spf13/cobra"
)

func newTUICmd(e *env) *cobra.Command {
	const summary = "watch running sessions in a terminal"
	return &cobra.Command{
		Use:         "tui",
		Short:       summary,
		Long:        summary + "\n\nRun bot-sessions tui in a terminal to see every main worktree. Use bot-sessions -C DIR tui to see only sessions from DIR's main worktree.\n\nUse the Up and Down arrows to select a session. Press q to quit and leave the sessions running.\n\nPress n to select the next session marked waiting. Press a number shown on the permission menu or Esc to answer. Use typing mode to enter a Codex confirmation code.\n\nPress i to type in the selected session. Every key goes to the session until you press Ctrl+] to return to the list.",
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
	input, restore, err := keys.Forward(os.Stdin)
	if err != nil {
		return err
	}
	defer restore()
	return v.watch(ctx, out, input)
}

type paneID struct {
	name    string
	started time.Time
}

type tuiRow struct {
	paneID
	root, heading, label string
	agent, answers       string
}

type tui struct {
	e         *env
	r         runner.Runner
	root      string
	rows      []tuiRow
	index     int
	screen    string
	typing    bool
	discard   bool
	escape    string
	escScreen string
	capturing map[paneID]bool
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
			agent: recordedAgent(s.Agent), label: strings.TrimSpace(s.Label() + " " + s.Mode),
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
	answers := map[paneID]string{}
	for _, row := range v.rows {
		answers[row.paneID] = row.answers
	}
	for i, row := range rows {
		rows[i].answers = answers[row.paneID]
	}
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
		v.discard = v.discard || v.typing
		v.typing = false
		v.escape = ""
	}
}

func (v *tui) move(delta int) {
	i := max(0, min(v.index+delta, len(v.rows)-1))
	if i != v.index {
		v.index, v.screen = i, ""
	}
}

// A wide character must fit on one row, even when the terminal is narrower
// than the captured pane. Count grapheme clusters to keep accents together.
func tuiLines(lines []string, text string, width int, wrap bool) []string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	start, used := 0, 0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		from, to := g.Positions()
		cells := g.Width()
		if used+cells > width {
			if !wrap {
				return append(lines, text[start:from])
			}
			if used > 0 {
				lines = append(lines, text[start:from])
			}
			start, used = from, 0
			if cells > width {
				start = to
				continue
			}
		}
		used += cells
	}
	if start > 0 && start == len(text) {
		return lines
	}
	return append(lines, text[start:])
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
		label := row.label
		if row.answers != "" {
			label += " [waiting]"
		}
		lines = append(lines, prefix+label)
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
	if v.discard {
		lines = append(lines, "Session ended | Ctrl+] list")
	} else if v.typing {
		lines = append(lines, "Typing | Ctrl+] list")
	} else {
		lines = append(lines, "List | Up/Down select | n waiting | number/Esc answer | i type | q quit")
	}
	var frame, pane []string
	for _, line := range lines[:min(height, len(lines))] {
		frame = tuiLines(frame, line, width, false)
	}
	for line := range strings.SplitSeq(strings.TrimRight(v.screen, "\n "), "\n") {
		pane = tuiLines(pane, line, width, true)
	}
	frame = append(frame, pane[max(0, len(pane)-(height-len(frame))):]...)
	return strings.Join(frame, "\r\n")
}

func (v *tui) observe(id paneID, text string) {
	for i, row := range v.rows {
		if row.paneID != id {
			continue
		}
		switch row.agent {
		case claude.Program:
			v.rows[i].answers = claude.PermissionKeys(text)
		case codex.Program:
			v.rows[i].answers = codex.PermissionKeys(text)
		}
		if i == v.index {
			v.screen = text
		}
		return
	}
}

func (v *tui) nextWaiting() {
	for n := 1; n < len(v.rows); n++ {
		i := (v.index + n) % len(v.rows)
		if v.rows[i].answers != "" {
			v.move(i - v.index)
			return
		}
	}
}

func (v *tui) answer(key string) (bool, error) {
	if v.screen == "" || len(v.rows) == 0 || !strings.Contains(v.rows[v.index].answers, key) {
		return false, nil
	}
	_, err := v.send(key)
	return true, err
}

func (v *tui) send(text string) (bool, error) {
	unlock, err := v.e.lockPaneNames()
	if err != nil {
		return false, err
	}
	defer unlock()
	id := v.selected()
	rows, err := v.list()
	if err != nil {
		return false, err
	}
	if !slices.ContainsFunc(rows, func(row tuiRow) bool { return row.paneID == id }) {
		v.refresh(rows)
		return false, nil
	}
	if !v.typing {
		fresh, err := v.r.Capture(id.name)
		if _, busy := v.capturing[id]; busy {
			v.capturing[id] = false
		}
		if err != nil {
			v.observe(id, "Pane unavailable.")
			return false, nil
		}
		if fresh != v.screen {
			v.observe(id, fresh)
			return false, nil
		}
		v.rows[v.index].answers = ""
	}
	return true, v.r.Send(id.name, []byte(text))
}

func (v *tui) handle(data string) (quit bool, err error) {
	for len(data) > 0 {
		if v.discard {
			_, rest, leave := strings.Cut(data, "\x1d")
			data, v.discard = rest, !leave
			continue
		}
		if v.typing {
			text, rest, leave := strings.Cut(data, "\x1d")
			if text != "" {
				if sent, err := v.send(text); err != nil {
					return false, err
				} else if !sent {
					continue
				}
			}
			v.typing = !leave
			data = rest
			continue
		}
		b := data[0]
		data = data[1:]
		if v.escape == "\x1b" && (b == '[' || b == 'O') {
			v.escape += string(b)
			continue
		}
		if len(v.escape) > 1 && b >= 0x20 {
			if b < 0x40 {
				v.escape = "params"
				continue
			}
			if len(v.escape) == 2 {
				switch b {
				case 'A':
					v.move(-1)
				case 'B':
					v.move(1)
				}
			}
			v.escape = ""
			continue
		}
		v.escape = ""
		switch b {
		case 3, 'q', 'Q':
			return true, nil
		case 0x1b:
			v.escape = "\x1b"
			v.escScreen = v.screen
		case 'n':
			v.nextWaiting()
		case '1', '2', '3', '4', '5', '6', '7', '8', '9':
			if offered, err := v.answer(string(b)); offered {
				return false, err
			}
		case 'i':
			v.typing = len(v.rows) > 0
		}
	}
	return false, nil
}

func (v *tui) watch(ctx context.Context, out io.Writer, input <-chan string) error {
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
	type capture struct {
		id   paneID
		text string
	}
	captures := make(chan capture, 2)
	// A false entry drops a capture that began before a prompt recheck.
	v.capturing = map[paneID]bool{}
	var pending []paneID
	var esc <-chan time.Time
	poll()
	last := ""
	for {
		old := v.selected()
		refreshSelected := false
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
			refreshSelected = true
			if len(pending) == 0 {
				for _, row := range v.rows {
					if _, busy := v.capturing[row.paneID]; !busy && row.paneID != v.selected() {
						pending = append(pending, row.paneID)
					}
				}
			}
		case result := <-captures:
			if v.capturing[result.id] {
				v.observe(result.id, result.text)
			}
			delete(v.capturing, result.id)
		case <-esc:
			esc = nil
			if v.escape == "\x1b" && v.escScreen == v.screen {
				if _, err := v.answer("\x1b"); err != nil {
					return err
				}
			}
			v.escape = ""
		case data, ok := <-input:
			if !ok {
				return nil
			}
			if quit, err := v.handle(data); quit || err != nil {
				return err
			}
			esc = nil
			if v.escape == "\x1b" {
				esc = time.After(100 * time.Millisecond)
			}
		}
		// Navigation gets the next free slot, even during a background scan.
		selected := v.selected()
		if _, busy := v.capturing[selected]; selected.name != "" && !busy && (old != selected || refreshSelected) {
			pending = slices.DeleteFunc(pending, func(p paneID) bool { return p == selected })
			pending = append([]paneID{selected}, pending...)
		}
		for len(pending) > 0 && len(v.capturing) < cap(captures) {
			id := pending[0]
			pending = pending[1:]
			if !slices.ContainsFunc(v.rows, func(row tuiRow) bool { return row.paneID == id }) {
				continue
			}
			v.capturing[id] = true
			go func() {
				text, err := v.r.Capture(id.name)
				if err != nil {
					text = "Pane unavailable."
				}
				captures <- capture{id, text}
			}()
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
