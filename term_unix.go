//go:build !windows

package main

import (
	"os"
	"syscall"
	"unsafe"
)

// consoleWidth returns the width of the terminal that f writes to, or 0 when
// f isn't a terminal.
func consoleWidth(f *os.File) int {
	var ws struct{ row, col, xpixel, ypixel uint16 }
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws))); errno != 0 {
		return 0
	}
	return int(ws.col)
}
