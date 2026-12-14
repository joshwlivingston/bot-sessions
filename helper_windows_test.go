package main

import "syscall"

func groupAttr() *syscall.SysProcAttr { return nil }

// allowCtrlC undoes an ignore of Ctrl+C inherited from the process that
// runs the tests.
func allowCtrlC() { kernel32.NewProc("SetConsoleCtrlHandler").Call(0, 0) }
