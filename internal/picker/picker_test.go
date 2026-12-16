package picker

import (
	"flag"
	"os"
	"slices"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata/*.golden")

var choices = []Choice{
	{"#409", "Select issues the same way"},
	{"#60", "Short"},
	{"draft-1", ""},
}

// lastFrame is the screen after the last key.
func lastFrame(out string) string {
	frames := strings.Split(out, clearScreen)
	return frames[len(frames)-1]
}

func TestPickChecked(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	got, err := Pick(strings.NewReader(" \x1b[B\x1b[B \r"), &out, 0, 0, "Pick the issues to plan", choices)
	if err != nil || !slices.Equal(got, []int{0, 2}) {
		t.Errorf("Pick = %v, %v; want [0 2], nil", got, err)
	}
	path := "testdata/checked.golden"
	if *update {
		if err := os.WriteFile(path, []byte(lastFrame(out.String())), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := lastFrame(out.String()); got != string(want) {
		t.Errorf("screen mismatch\n--- got\n%s\n--- want\n%s", got, want)
	}
}

func TestPickKeys(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, in string
		height   int
		want     []int
	}{
		{"enter picks the cursor row", "\x1b[B\r", 0, []int{1}},
		{"space twice unchecks", "  \x1b[B\r", 0, []int{1}},
		{"down stops at the last row", "\x1b[B\x1b[B\x1b[B\x1b[B \r", 0, []int{2}},
		{"end and home", "\x1b[F \x1b[H \r", 0, []int{0, 2}},
		{"page down moves one window", "\x1b[6~\r", 4, []int{1}},
		{"page up moves one window", "\x1b[F\x1b[5~\r", 4, []int{1}},
		{"q cancels", " q", 0, nil},
		{"input ends", " \x1b[B", 0, nil},
	} {
		got, err := Pick(strings.NewReader(tc.in), &strings.Builder{}, 0, tc.height, "", choices)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: Pick = %v, %v; want %v, nil", tc.name, got, err, tc.want)
		}
	}
}

func TestPickWindow(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	if _, err := Pick(strings.NewReader("\x1b[B\x1b[Bq"), &out, 12, 5, "Pick", choices); err != nil {
		t.Fatal(err)
	}
	want := "Pick\nUp and Down\n\n  [ ] #60\n> [ ] draft-"
	if got := lastFrame(out.String()); got != want {
		t.Errorf("screen = %q, want %q", got, want)
	}
}
