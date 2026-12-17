package issueflags

import (
	"errors"
	"reflect"
	"testing"

	"github.com/spf13/pflag"
)

func TestParse(t *testing.T) {
	t.Parallel()
	got, err := Parse([]string{"--title=Fix it", "--body-file", "b.md", "--label", "bug", "--label=a, b", "--blocked-by", "o/r#3", "--parent", "#9"})
	if err != nil {
		t.Fatal(err)
	}
	want := Request{
		Title:    "Fix it",
		BodyFile: "b.md",
		Labels:   []string{"bug", "a, b", "bot-sessions"},
		Blockers: []Target{{Repo: "o/r", Number: "3"}},
		Parent:   "9",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Parse = %+v, want %+v", got, want)
	}
	got, err = Parse([]string{"-R", "o/r", "-tFix it", "-F", "b.md", "-l", "bug", "-l=a, b", "-B", "o/r#3", "-B5", "-P", "#9"})
	if err != nil {
		t.Fatal(err)
	}
	want.Repo = "o/r"
	want.Blockers = []Target{{Repo: "o/r", Number: "3"}, {Number: "5"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Parse with short flags = %+v, want %+v", got, want)
	}
}

func TestParseAddsReadyLabelOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		labels []string
		want   []string
	}{
		{nil, []string{"bot-sessions"}},
		{[]string{"--label", "bot-sessions", "--label", "bug"}, []string{"bot-sessions", "bug"}},
		{[]string{"--label", "Bot-Sessions"}, []string{"Bot-Sessions"}},
	} {
		got, err := Parse(append([]string{"--title", "x", "--body-file", "b.md"}, tc.labels...))
		if err != nil || !reflect.DeepEqual(got.Labels, tc.want) {
			t.Errorf("Parse(%q) labels = %q, %v, want %q", tc.labels, got.Labels, err, tc.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--body-file", "b.md"}, "--title is required"},
		{[]string{"-title", "x"}, "unknown flag -title; long flags take two dashes, as in --title"},
		{[]string{"--title", "x", "--body-file=b.md", "-parent=3"}, "unknown flag -parent=3; long flags take two dashes, as in --parent=3"},
	} {
		if _, err := Parse(tc.args); err == nil || err.Error() != tc.want {
			t.Errorf("Parse(%q) error = %v, want %q", tc.args, err, tc.want)
		}
	}
	for _, help := range []string{"--help", "-h", "--help=true"} {
		if _, err := Parse([]string{"--title", "x", help}); !errors.Is(err, pflag.ErrHelp) {
			t.Errorf("Parse with %s error = %v, want pflag.ErrHelp", help, err)
		}
	}
	for _, help := range []string{"--help=false", "-h=false"} {
		if _, err := Parse([]string{"--title", "x", "--body-file", "b.md", help}); err != nil {
			t.Errorf("Parse with %s error = %v, want none", help, err)
		}
	}
}
