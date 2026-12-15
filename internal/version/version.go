// Package version reads a program's version output. The adapters that run
// a program's version command call Parse.
package version

import (
	"regexp"
	"strconv"
	"strings"
)

// Info is a program's version output, read.
type Info struct {
	// Output is the whole output, trimmed.
	Output string
	// Line is the output's first line, trimmed.
	Line string
	// Number is the first dotted number in Line, such as 2.49.0. It is
	// empty when Line lacks one.
	Number string
	// Parts are Number's parts, such as 2, 49 and 0.
	Parts []int
}

var pattern = regexp.MustCompile(`\d+(\.\d+)+`)

// Parse reads out, the output of a program's version command.
func Parse(out string) Info {
	info := Info{Output: strings.TrimSpace(out)}
	info.Line, _, _ = strings.Cut(info.Output, "\n")
	info.Line = strings.TrimSpace(info.Line)
	number := pattern.FindString(info.Line)
	if number == "" {
		return info
	}
	var parts []int
	for _, p := range strings.Split(number, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return info
		}
		parts = append(parts, n)
	}
	info.Number, info.Parts = number, parts
	return info
}
