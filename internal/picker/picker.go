// Package picker shows a list of checkboxes on a terminal and returns the
// rows that a person checks.
package picker

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/keys"
)

// Choice is one row: a label, such as #409, and a text, such as the issue's
// title.
type Choice struct{ Label, Text string }

// clearScreen moves the cursor home and erases the screen. The caller
// switches to the alternate screen and turns on raw input.
const clearScreen = "\x1b[H\x1b[J"

// hint tells the person which keys the list reads.
const hint = "Up and Down move, Space checks, Enter confirms, q cancels."

// headerRows is the number of rows above the list: the title, the hint and a
// blank row.
const headerRows = 3

// Pick draws choices on out and reads keys from in until Enter or q. Enter
// returns the checked rows in list order, or the row under the cursor when
// none is checked. q, or the end of in, returns none. width and height are
// the terminal's size. A row wider than width is cut. When the list is
// taller than the screen, a window follows the cursor. A width or height of
// 0 lifts that limit.
func Pick(in io.Reader, out io.Writer, width, height int, title string, choices []Choice) ([]int, error) {
	if len(choices) == 0 {
		return nil, nil
	}
	checked := make([]bool, len(choices))
	rows := len(choices)
	if height > headerRows {
		rows = min(rows, height-headerRows)
	}
	cursor, top := 0, 0
	br := bufio.NewReader(in)
	for {
		top = min(top, cursor)
		top = max(top, cursor-rows+1)
		if _, err := io.WriteString(out, clearScreen+frame(width, title, choices, checked, cursor, top, rows)); err != nil {
			return nil, err
		}
		k, err := keys.Next(br)
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		last := len(choices) - 1
		switch k {
		case keys.Up:
			cursor = max(0, cursor-1)
		case keys.Down:
			cursor = min(last, cursor+1)
		case keys.PageUp:
			cursor = max(0, cursor-rows)
		case keys.PageDown:
			cursor = min(last, cursor+rows)
		case keys.Home:
			cursor = 0
		case keys.End:
			cursor = last
		case keys.Space:
			checked[cursor] = !checked[cursor]
		case keys.Enter:
			var picked []int
			for i, c := range checked {
				if c {
					picked = append(picked, i)
				}
			}
			if picked == nil {
				picked = []int{cursor}
			}
			return picked, nil
		case keys.Quit:
			return nil, nil
		}
	}
}

// frame is the screen's text: the header, then the rows from top.
func frame(width int, title string, choices []Choice, checked []bool, cursor, top, rows int) string {
	labelWidth := 0
	for _, c := range choices {
		labelWidth = max(labelWidth, len([]rune(c.Label)))
	}
	lines := []string{title, hint, ""}
	for i := top; i < top+rows; i++ {
		pointer, box := " ", "[ ]"
		if i == cursor {
			pointer = ">"
		}
		if checked[i] {
			box = "[x]"
		}
		c := choices[i]
		line := fmt.Sprintf("%s %s %-*s  %s", pointer, box, labelWidth, c.Label, c.Text)
		lines = append(lines, line)
	}
	for i, l := range lines {
		lines[i] = strings.TrimRight(cut(l, width), " ")
	}
	// A newline after the last row would scroll a full screen.
	return strings.Join(lines, "\n")
}

// cut shortens s to width runes. A width of 0 leaves s as it is.
func cut(s string, width int) string {
	if r := []rune(s); width > 0 && len(r) > width {
		return string(r[:width])
	}
	return s
}
