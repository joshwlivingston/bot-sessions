package singledash

import (
	"testing"

	"github.com/spf13/pflag"
)

func newFlags() *pflag.FlagSet {
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.StringP("mode", "m", "", "")
	flags.StringP("title", "t", "", "")
	flags.StringP("search", "S", "", "")
	flags.BoolP("watch", "w", false, "")
	flags.DurationP("interval", "i", 0, "")
	flags.Bool("md", false, "")
	return flags
}

func TestCheck(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-mode", "plan"}, "unknown flag -mode; long flags take two dashes, as in --mode"},
		{[]string{"1", "-mode=plan"}, "unknown flag -mode=plan; long flags take two dashes, as in --mode=plan"},
		{[]string{"-title"}, "unknown flag -title; long flags take two dashes, as in --title"},
		{[]string{"--md", "-md"}, "unknown flag -md; long flags take two dashes, as in --md"},
		{[]string{"-w", "-watch"}, "unknown flag -watch; long flags take two dashes, as in --watch"},
	} {
		if err := Check(newFlags(), tc.args); err == nil || err.Error() != tc.want {
			t.Errorf("Check(%q) = %v, want %q", tc.args, err, tc.want)
		}
	}
}

func TestCheckPasses(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"--mode", "plan"},
		{"--search", "-md"},
		{"-S", "-md"},
		{"-wi", "-md"},
		{"-m", "-title"},
		{"--", "-mode"},
		{"-x"},
		{"-mplan"},
		{"--search=x", "1"},
	} {
		if err := Check(newFlags(), args); err != nil {
			t.Errorf("Check(%q) = %v, want nil", args, err)
		}
	}
}

func TestFirstArg(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-m", "plan", "stat"}, "stat"},
		{[]string{"-wm", "plan", "stat", "--md"}, "stat"},
		{[]string{"-wmplan", "14"}, "14"},
		{[]string{"--mode", "plan", "14"}, "14"},
		{[]string{"--mode=plan", "14"}, "14"},
		{[]string{"--md", "--unknown", "stat"}, "stat"},
		{[]string{"--", "-x"}, "-x"},
		{[]string{"-w", "--mode", "plan"}, ""},
	} {
		if got := FirstArg(newFlags(), tc.args); got != tc.want {
			t.Errorf("FirstArg(%q) = %q, want %q", tc.args, got, tc.want)
		}
	}
}
