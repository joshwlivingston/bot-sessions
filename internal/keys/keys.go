// Package keys reads the keys that scroll a view or pick from a list, from a
// console in raw mode.
package keys

import (
	"bufio"
	"io"
	"os"
)

// Forward keeps control keys and terminal sequences intact for another pane.
// Like Read, it owns the input until the process exits.
func Forward(f *os.File) (<-chan string, func(), error) {
	restore, err := raw(f, true)
	if err != nil {
		return nil, nil, err
	}
	out := make(chan string)
	go func() {
		defer close(out)
		read := inputReader(f)
		for {
			data, err := read()
			if data != "" {
				out <- data
			}
			if err != nil {
				return
			}
		}
	}()
	return out, restore, nil
}

// Key is a key that scrolls, picks or ends a view.
type Key int

const (
	Up Key = iota + 1
	Down
	PageUp
	PageDown
	Home
	End
	Quit
	Space
	Enter
)

// finals maps the last byte of an ESC [ or ESC O sequence without digits.
var finals = map[byte]Key{'A': Up, 'B': Down, 'H': Home, 'F': End}

// tildes maps the number in an ESC [ n ~ sequence.
var tildes = map[string]Key{"1": Home, "7": Home, "4": End, "8": End, "5": PageUp, "6": PageDown}

// Read decodes keys from r and drops other input. The channel closes when r
// ends or fails. Read owns r until the process exits, because a blocked
// read can't be stopped.
func Read(r io.Reader) <-chan Key {
	out := make(chan Key)
	go func() {
		defer close(out)
		br := bufio.NewReader(r)
		for {
			k, err := Next(br)
			if err != nil {
				return
			}
			out <- k
		}
	}()
	return out
}

// Next returns the next key in br, and drops other input. A byte that ends
// an unknown sequence is dropped with it. A caller that stops reading
// after a key calls Next instead of Read.
func Next(br *bufio.Reader) (Key, error) {
	for {
		b, err := br.ReadByte()
		if err != nil {
			return 0, err
		}
		switch b {
		case 'q', 'Q':
			return Quit, nil
		case ' ':
			return Space, nil
		// Unix terminals turn Enter into a newline, and the Windows console
		// sends a carriage return.
		case '\r', '\n':
			return Enter, nil
		case 0x1b:
			k, err := escape(br)
			if err != nil {
				return 0, err
			}
			if k != 0 {
				return k, nil
			}
		}
	}
}

// escape decodes the rest of a sequence after ESC, or returns 0 for one it
// doesn't know.
func escape(br *bufio.Reader) (Key, error) {
	b, err := br.ReadByte()
	if err != nil {
		return 0, err
	}
	if b != '[' && b != 'O' {
		// A lone ESC followed by another key: read that key again.
		return 0, br.UnreadByte()
	}
	var params []byte
	for {
		c, err := br.ReadByte()
		if err != nil {
			return 0, err
		}
		// Parameter bytes are 0x20 to 0x3F. Every byte from 0x40 up ends the
		// sequence. A control byte ends a broken sequence and is read again.
		if c < 0x20 {
			return 0, br.UnreadByte()
		}
		if c >= 0x40 {
			if c == '~' {
				return tildes[string(params)], nil
			}
			if len(params) > 0 {
				return 0, nil
			}
			return finals[c], nil
		}
		params = append(params, c)
	}
}
