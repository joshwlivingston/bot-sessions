package issuerange

import (
	"reflect"
	"testing"
)

func TestExpand(t *testing.T) {
	for _, tc := range []struct {
		arg     string
		want    []int
		isRange bool
	}{
		{"395:400", []int{395, 396, 397, 398, 399, 400}, true},
		{"5:5", []int{5}, true},
		{"5", nil, false},
		{"draft-1", nil, false},
	} {
		got, isRange, err := Expand(tc.arg)
		if err != nil || isRange != tc.isRange || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Expand(%q) = %v, %v, %v; want %v, %v, nil", tc.arg, got, isRange, err, tc.want, tc.isRange)
		}
	}
}

func TestExpandErrors(t *testing.T) {
	for _, tc := range []struct{ arg, want string }{
		{"400:395", `"400:395" is a range whose FIRST is greater than its LAST`},
		{"395:", `"395:" is not a range FIRST:LAST of two positive issue numbers`},
		{":400", `":400" is not a range FIRST:LAST of two positive issue numbers`},
		{"0:3", `"0:3" is not a range FIRST:LAST of two positive issue numbers`},
		{"a:b", `"a:b" is not a range FIRST:LAST of two positive issue numbers`},
		{"1:2:3", `"1:2:3" is not a range FIRST:LAST of two positive issue numbers`},
	} {
		got, isRange, err := Expand(tc.arg)
		if err == nil || err.Error() != tc.want || !isRange || got != nil {
			t.Errorf("Expand(%q) = %v, %v, %v; want nil, true, %q", tc.arg, got, isRange, err, tc.want)
		}
	}
}

func TestArgs(t *testing.T) {
	for _, tc := range []struct{ args, want []string }{
		{[]string{"380", "395:397", "396"}, []string{"380", "395", "396", "397"}},
		{[]string{"3", "4", "5"}, []string{"3", "4", "5"}},
		{[]string{"draft-1", "2:3", "draft-1"}, []string{"draft-1", "2", "3"}},
	} {
		got, err := Args(tc.args)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Args(%q) = %q, %v; want %q", tc.args, got, err, tc.want)
		}
	}
	if got, err := Args([]string{"3", "400:395"}); err == nil || err.Error() != `"400:395" is a range whose FIRST is greater than its LAST` || got != nil {
		t.Errorf("Args with a reversed range = %q, %v", got, err)
	}
}
