//go:build !windows

package main

import "errors"

func interruptConsole(pid int) error {
	return errors.New("console interrupts exist only on Windows")
}
