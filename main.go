// Command bot-sessions sets up repositories for issue, plan and execute sessions.
package main

import (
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
