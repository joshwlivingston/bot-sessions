//go:build !windows

package main

import (
	"os"
	"syscall"
	"unsafe"
)

// consoleSize returns the size of the terminal that f writes to, or zeros
// when f isn't a terminal.
func consoleSize(f *os.File) (width, height int) {
	var ws struct{ row, col, xpixel, ypixel uint16 }
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws))); errno != 0 {
		return 0, 0
	}
	return int(ws.col), int(ws.row)
}
