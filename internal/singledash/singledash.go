// Package singledash rejects a long flag written with one dash, such as
// -mode. pflag reads -mode as the short flag -m with the value ode when -m
// takes a value, and the command would run with the wrong value. It also
// finds the first word that pflag reads as an argument, with the same rules
// for short-flag groups.
package singledash

import (
	"fmt"
	"strings"

	"github.com/spf13/pflag"
)

// Check returns an error for the first word in args, before --, that names
// one of flags' long flags with one dash.
func Check(flags *pflag.FlagSet, args []string) error {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return nil
		case strings.HasPrefix(a, "--"):
			name, _, hasValue := strings.Cut(a[2:], "=")
			if f := flags.Lookup(name); f != nil && !hasValue && takesValue(f) {
				i++
			}
		case len(a) > 1 && a[0] == '-':
			body := a[1:]
			name, _, _ := strings.Cut(body, "=")
			if len(name) > 1 && flags.Lookup(name) != nil {
				return fmt.Errorf("unknown flag %s; long flags take two dashes, as in -%s", a, a)
			}
			if valueFollows(flags, body) {
				i++
			}
		}
	}
	return nil
}

// FirstArg returns the first word in args that is neither a flag nor a
// flag's value, as pflag reads them, or "" when every word is one. Cobra
// reads that word as the command's name.
func FirstArg(flags *pflag.FlagSet, args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			if i+1 < len(args) {
				return args[i+1]
			}
			return ""
		case strings.HasPrefix(a, "--"):
			name, _, hasValue := strings.Cut(a[2:], "=")
			if f := flags.Lookup(name); f != nil && !hasValue && takesValue(f) {
				i++
			}
		case len(a) > 1 && a[0] == '-':
			if valueFollows(flags, a[1:]) {
				i++
			}
		default:
			return a
		}
	}
	return ""
}

// valueFollows reports whether the short-flag group body, such as wi in
// -wi, ends in a flag whose value is the next word.
func valueFollows(flags *pflag.FlagSet, body string) bool {
	for j := 0; j < len(body); j++ {
		f := flags.ShorthandLookup(body[j : j+1])
		if f == nil || (j+1 < len(body) && body[j+1] == '=') {
			return false
		}
		if takesValue(f) {
			return j+1 == len(body)
		}
	}
	return false
}

// takesValue reports whether f needs a value, as a string flag does and a
// bool flag doesn't.
func takesValue(f *pflag.Flag) bool {
	return f.NoOptDefVal == ""
}
