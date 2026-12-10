package main

import (
	"fmt"
	"io"
	"strconv"
)

func init() {
	commands = append(commands, command{
		name:    "interrupt",
		summary: "send Ctrl+C to a process's console",
		hidden:  true,
		usage:   interruptSynopsis,
		run:     runInterrupt,
	})
}

const interruptSynopsis = "bot-sessions interrupt PID"

// runInterrupt is a separate program because attaching to another console
// means leaving its own, which would cut off the prompts of the command that
// ends a session.
func runInterrupt(args []string, stdout, stderr io.Writer) int {
	pid := 0
	if len(args) == 1 {
		pid, _ = strconv.Atoi(args[0])
	}
	if pid < 1 {
		fmt.Fprintln(stderr, "usage: "+interruptSynopsis)
		return 2
	}
	if err := interruptConsole(pid); err != nil {
		fmt.Fprintf(stderr, "bot-sessions interrupt: %v\n", err)
		return 1
	}
	return 0
}
