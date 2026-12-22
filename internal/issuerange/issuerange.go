// Package issuerange reads the arguments that name issues: numbers, ranges
// written as FIRST:LAST, such as 395:400, and draft session labels. The
// commands and the approval hook both read ranges, and the hook can't import
// package main.
package issuerange

import (
	"fmt"
	"regexp"
	"slices"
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

// draftLabel matches a draft session's label, such as draft-1.
var draftLabel = regexp.MustCompile(`^draft-[1-9][0-9]*$`)

// IsDraftLabel reports whether arg is a draft session's label, such as
// draft-1.
func IsDraftLabel(arg string) bool { return draftLabel.MatchString(arg) }

// IsArg reports whether arg is an issue number, a range or a draft label,
// which bot-sessions reads as the issues to run the next step for instead of
// a command's name.
func IsArg(arg string) bool {
	_, err := ParseArgs([]string{arg}, true)
	return err == nil
}

// Item is one argument that names issues: a number, a range or a draft
// session's label. Exactly one field is set.
type Item struct {
	Number int
	Range  Range
	Label  string
}

// IsRange reports whether the item is a range.
func (it Item) IsRange() bool { return it.Range != Range{} }

// Selection is a command's arguments in order, each repeated item once.
type Selection []Item

// ParseArgs reads each arg as an issue number, a range FIRST:LAST or, when
// labels is true, a draft session's label. Every command reports an arg that
// is none of these with the same message.
func ParseArgs(args []string, labels bool) (Selection, error) {
	var sel Selection
	for _, a := range args {
		var it Item
		r, isRange, err := Parse(a)
		n, numErr := strconv.Atoi(a)
		switch {
		case err != nil:
			return nil, err
		case isRange:
			it.Range = r
		case numErr == nil && n >= 1:
			it.Number = n
		case labels && IsDraftLabel(a):
			it.Label = a
		default:
			return nil, fmt.Errorf("%q is neither an issue number nor a range FIRST:LAST", a)
		}
		if !slices.Contains(sel, it) {
			sel = append(sel, it)
		}
	}
	return sel, nil
}
