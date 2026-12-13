// Package keys reads scroll keys from a console in raw mode.
package keys

import (
	"bufio"
	"io"
)

// Key is a key that scrolls or ends a view.
type Key int

const (
	Up Key = iota + 1
	Down
	PageUp
	PageDown
	Home
	End
	Quit
)

// finals maps the last byte of an ESC [ or ESC O sequence without digits.
var finals = map[byte]Key{'A': Up, 'B': Down, 'H': Home, 'F': End}

// tildes maps the number in an ESC [ n ~ sequence.
var tildes = map[string]Key{"1": Home, "7": Home, "4": End, "8": End, "5": PageUp, "6": PageDown}

// Read decodes keys from r and drops other input. The channel closes when r
// ends or fails. Read owns r for the life of the process, because a blocked
// read can't be stopped.
func Read(r io.Reader) <-chan Key {
	out := make(chan Key)
	go func() {
		defer close(out)
		br := bufio.NewReader(r)
		for {
			k, err := next(br)
			if err != nil {
				return
			}
			out <- k
		}
	}()
	return out
}

// next returns the next key in br. A byte that ends an unknown sequence is
// dropped with it.
func next(br *bufio.Reader) (Key, error) {
	for {
		b, err := br.ReadByte()
		if err != nil {
			return 0, err
		}
		switch b {
		case 'q', 'Q':
			return Quit, nil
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
		// Parameter bytes are 0x20 to 0x3F. Any other byte that isn't a
		// final byte ends a broken sequence and is read again as a key.
		if c < 0x20 || c > 0x7e {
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
