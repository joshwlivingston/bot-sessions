// Command bot-sessions sets up repositories for issue, plan and execute sessions.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

// version is set at build time.
var version = "dev"

type command struct {
	name    string
	summary string
	// tools are the programs the command runs. preflight checks them.
	tools []string
	run   func(args []string, stdout, stderr io.Writer) int
	// hidden keeps the command out of the usage text.
	hidden bool
	// usage names the command's arguments, e.g. "bot-sessions end N...".
	usage string
	// notes explain the arguments or how the command is run.
	notes string
	// flags returns a new set of the command's flags, the same set that the
	// command parses. It is nil for a command without flags.
	flags func() *flag.FlagSet
}

var commands []command

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stdout)
		return 0
	}
	if isHelpFlag(args[0]) {
		printUsage(stdout)
		return 0
	}
	if args[0] == "--version" || args[0] == "-version" {
		fmt.Fprintln(stdout, version)
		return 0
	}
	for _, c := range commands {
		if c.name == args[0] {
			// Help is handled here because some commands read standard input
			// or start other programs before they look at their arguments.
			if len(args) > 1 && isHelpFlag(args[1]) {
				printCommandUsage(c, stdout)
				return 0
			}
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, "unknown command %q\n", args[0])
	printUsage(stderr)
	return 2
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: bot-sessions <command>")
	if len(commands) == 0 {
		return
	}
	fmt.Fprintln(w, "\ncommands:")
	for _, c := range commands {
		if !c.hidden {
			fmt.Fprintf(w, "  %-8s %s\n", c.name, c.summary)
		}
	}
	fmt.Fprintln(w, "\nRun bot-sessions <command> -h for a command's usage.")
}

// isHelpFlag accepts -help as well because the flag package does.
func isHelpFlag(arg string) bool {
	return arg == "-h" || arg == "-help" || arg == "--help"
}

func lookupCommand(name string) command {
	for _, c := range commands {
		if c.name == name {
			return c
		}
	}
	panic("bot-sessions: no command named " + name)
}

func printCommandUsage(c command, w io.Writer) {
	fmt.Fprintf(w, "usage: %s\n\n%s\n", c.usage, c.summary)
	if c.notes != "" {
		fmt.Fprintf(w, "\n%s\n", c.notes)
	}
	if c.flags != nil {
		fmt.Fprintln(w, "\nflags:")
		flags := c.flags()
		flags.SetOutput(w)
		flags.PrintDefaults()
	}
}

// parseCommandFlags parses the named command's flags. The flag package
// stops at -h after other flags, so help is handled here as well. When ok
// is false, the command returns code.
func parseCommandFlags(name string, flags *flag.FlagSet, args []string, stdout, stderr io.Writer) (code int, ok bool) {
	flags.SetOutput(stderr)
	flags.Usage = func() {}
	err := flags.Parse(args)
	switch {
	case err == nil:
		return 0, true
	case errors.Is(err, flag.ErrHelp):
		printCommandUsage(lookupCommand(name), stdout)
		return 0, false
	default:
		printCommandUsage(lookupCommand(name), stderr)
		return 2, false
	}
}
