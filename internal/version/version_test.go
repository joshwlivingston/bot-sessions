package version

import (
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		out  string
		want Info
	}{
		{"git version 2.49.0.windows.1\n", Info{"git version 2.49.0.windows.1", "git version 2.49.0.windows.1", "2.49.0", []int{2, 49, 0}}},
		{"gh version 2.86.0 (2026-01-21)\nhttps://github.com/cli/cli/releases/tag/v2.86.0\n", Info{"gh version 2.86.0 (2026-01-21)\nhttps://github.com/cli/cli/releases/tag/v2.86.0", "gh version 2.86.0 (2026-01-21)", "2.86.0", []int{2, 86, 0}}},
		{"roborev v0.69.0 (no embedded web assets; build with make build)\n", Info{"roborev v0.69.0 (no embedded web assets; build with make build)", "roborev v0.69.0 (no embedded web assets; build with make build)", "0.69.0", []int{0, 69, 0}}},
		{"2.1.332 (Claude Code)\n", Info{"2.1.332 (Claude Code)", "2.1.332 (Claude Code)", "2.1.332", []int{2, 1, 332}}},
		{"roborev dev\n", Info{Output: "roborev dev", Line: "roborev dev"}},
		{"tool dev\nbuilt from 1.2.3\n", Info{Output: "tool dev\nbuilt from 1.2.3", Line: "tool dev"}},
		{"tool 99999999999999999999.1\n", Info{Output: "tool 99999999999999999999.1", Line: "tool 99999999999999999999.1"}},
		{"", Info{}},
	} {
		if got := Parse(tc.out); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Parse(%q) = %#v, want %#v", tc.out, got, tc.want)
		}
	}
}
