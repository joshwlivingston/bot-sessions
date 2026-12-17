package issuerange

import (
	"math"
	"slices"
	"testing"
)

func TestParse(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		arg     string
		want    Range
		isRange bool
	}{
		{"395:400", Range{395, 400}, true},
		{"5:5", Range{5, 5}, true},
		{"1:9223372036854775807", Range{1, math.MaxInt}, true},
		{"5", Range{}, false},
		{"draft-1", Range{}, false},
	} {
		got, isRange, err := Parse(tc.arg)
		if err != nil || isRange != tc.isRange || got != tc.want {
			t.Errorf("Parse(%q) = %v, %v, %v; want %v, %v, nil", tc.arg, got, isRange, err, tc.want, tc.isRange)
		}
	}
}

func TestParseErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ arg, want string }{
		{"400:395", `"400:395" is a range whose FIRST is greater than its LAST`},
		{"395:", `"395:" is not a range FIRST:LAST of two positive issue numbers`},
		{":400", `":400" is not a range FIRST:LAST of two positive issue numbers`},
		{"0:3", `"0:3" is not a range FIRST:LAST of two positive issue numbers`},
		{"a:b", `"a:b" is not a range FIRST:LAST of two positive issue numbers`},
		{"1:2:3", `"1:2:3" is not a range FIRST:LAST of two positive issue numbers`},
	} {
		got, isRange, err := Parse(tc.arg)
		if err == nil || err.Error() != tc.want || !isRange || got != (Range{}) {
			t.Errorf("Parse(%q) = %v, %v, %v; want {}, true, %q", tc.arg, got, isRange, err, tc.want)
		}
	}
}

func TestContains(t *testing.T) {
	t.Parallel()
	r := Range{395, 400}
	for n, want := range map[int]bool{394: false, 395: true, 398: true, 400: true, 401: false} {
		if got := r.Contains(n); got != want {
			t.Errorf("%v.Contains(%d) = %v, want %v", r, n, got, want)
		}
	}
}

func TestParseArgs(t *testing.T) {
	t.Parallel()
	got, err := ParseArgs([]string{"5", "395:400", "draft-1", "5", "395:400", "draft-1", "7"}, true)
	want := Selection{{Number: 5}, {Range: Range{395, 400}}, {Label: "draft-1"}, {Number: 7}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("ParseArgs = %v, %v; want %v, nil", got, err, want)
	}
	got, err = ParseArgs([]string{"12"}, false)
	if err != nil || !slices.Equal(got, Selection{{Number: 12}}) {
		t.Errorf("ParseArgs(12) = %v, %v; want [{12}], nil", got, err)
	}
}

func TestIsArg(t *testing.T) {
	t.Parallel()
	for arg, want := range map[string]bool{"42": true, "395:400": true, "draft-1": true, "status": false, "0": false, "400:395": false, "draft-0": false, "-m": false} {
		if got := IsArg(arg); got != want {
			t.Errorf("IsArg(%q) = %v, want %v", arg, got, want)
		}
	}
}

func TestParseArgsErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		arg    string
		labels bool
		want   string
	}{
		{"abc", true, `"abc" is neither an issue number nor a range FIRST:LAST`},
		{"0", true, `"0" is neither an issue number nor a range FIRST:LAST`},
		{"draft-1", false, `"draft-1" is neither an issue number nor a range FIRST:LAST`},
		{"draft-0", true, `"draft-0" is neither an issue number nor a range FIRST:LAST`},
		{"400:395", true, `"400:395" is a range whose FIRST is greater than its LAST`},
	} {
		got, err := ParseArgs([]string{"5", tc.arg}, tc.labels)
		if err == nil || err.Error() != tc.want || got != nil {
			t.Errorf("ParseArgs(%q, %v) = %v, %v; want nil, %q", tc.arg, tc.labels, got, err, tc.want)
		}
	}
}
