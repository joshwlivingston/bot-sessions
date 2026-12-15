// Package issuerange reads an issue range written as FIRST:LAST, such as
// 395:400. The commands and the guard both read ranges, and the guard can't
// import package main.
package issuerange

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Expand reads arg as a range. An arg without a colon has isRange false.
func Expand(arg string) (numbers []int, isRange bool, err error) {
	first, last, found := strings.Cut(arg, ":")
	if !found {
		return nil, false, nil
	}
	lo, loErr := strconv.Atoi(first)
	hi, hiErr := strconv.Atoi(last)
	if loErr != nil || hiErr != nil || lo < 1 || hi < 1 {
		return nil, true, fmt.Errorf("%q is not a range FIRST:LAST of two positive issue numbers", arg)
	}
	if lo > hi {
		return nil, true, fmt.Errorf("%q is a range whose FIRST is greater than its LAST", arg)
	}
	for n := lo; n <= hi; n++ {
		numbers = append(numbers, n)
	}
	return numbers, true, nil
}

// Args is args with each range replaced by its numbers, and each repeated
// word dropped. Every other word, such as a draft label, stays as it is.
func Args(args []string) ([]string, error) {
	var out []string
	add := func(word string) {
		if !slices.Contains(out, word) {
			out = append(out, word)
		}
	}
	for _, a := range args {
		numbers, isRange, err := Expand(a)
		if err != nil {
			return nil, err
		}
		if !isRange {
			add(a)
			continue
		}
		for _, n := range numbers {
			add(strconv.Itoa(n))
		}
	}
	return out, nil
}
