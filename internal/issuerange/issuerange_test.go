package issuerange

import (
	"math"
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
