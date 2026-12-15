// Package issuerange reads an issue range written as FIRST:LAST, such as
// 395:400. The commands and the guard both read ranges, and the guard can't
// import package main.
package issuerange

import (
	"fmt"
	"strconv"
	"strings"
)

// Range is the issue numbers from First to Last, both included. A range
// keeps only its ends, because the issues inside it come from GitHub.
type Range struct{ First, Last int }

// Contains reports whether n lies from r.First to r.Last.
func (r Range) Contains(n int) bool {
	return r.First <= n && n <= r.Last
}

// Parse reads arg as a range. An arg without a colon has isRange false.
func Parse(arg string) (r Range, isRange bool, err error) {
	first, last, found := strings.Cut(arg, ":")
	if !found {
		return Range{}, false, nil
	}
	lo, loErr := strconv.Atoi(first)
	hi, hiErr := strconv.Atoi(last)
	if loErr != nil || hiErr != nil || lo < 1 || hi < 1 {
		return Range{}, true, fmt.Errorf("%q is not a range FIRST:LAST of two positive issue numbers", arg)
	}
	if lo > hi {
		return Range{}, true, fmt.Errorf("%q is a range whose FIRST is greater than its LAST", arg)
	}
	return Range{lo, hi}, true, nil
}
