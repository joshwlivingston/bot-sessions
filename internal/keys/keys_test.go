package keys

import (
	"io"
	"slices"
	"strings"
	"testing"
)

func collect(r io.Reader) []Key {
	var got []Key
	for k := range Read(r) {
		got = append(got, k)
	}
	return got
}

func TestRead(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, in string
		want     []Key
	}{
		{"up", "\x1b[A\x1bOA", []Key{Up, Up}},
		{"down", "\x1b[B\x1bOB", []Key{Down, Down}},
		{"page up and down", "\x1b[5~\x1b[6~", []Key{PageUp, PageDown}},
		{"home", "\x1b[H\x1bOH\x1b[1~\x1b[7~", []Key{Home, Home, Home, Home}},
		{"end", "\x1b[F\x1bOF\x1b[4~\x1b[8~", []Key{End, End, End, End}},
		{"quit", "qQ", []Key{Quit, Quit}},
		{"plain text", "hello quit", []Key{Space, Quit}},
		{"space and enter", " \r\n", []Key{Space, Enter, Enter}},
		{"unknown sequences", "\x1b[C\x1b[2~\x1b[1;5A\x1b[A", []Key{Up}},
		{"lone escape", "\x1bq", []Key{Quit}},
		{"broken sequence", "\x1b[1\x1b[Aq", []Key{Up, Quit}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := collect(strings.NewReader(tt.in)); !slices.Equal(got, tt.want) {
				t.Errorf("Read(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestReadSplit(t *testing.T) {
	t.Parallel()
	r := io.MultiReader(strings.NewReader("\x1b["), strings.NewReader("6~q"))
	if got, want := collect(r), []Key{PageDown, Quit}; !slices.Equal(got, want) {
		t.Errorf("Read = %v, want %v", got, want)
	}
}
