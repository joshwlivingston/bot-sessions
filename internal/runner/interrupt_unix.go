//go:build !windows

package runner

import "errors"

// InterruptConsole fails, because only Windows has consoles to interrupt.
func InterruptConsole(pid int) error {
	return errors.New("console interrupts exist only on Windows")
}
