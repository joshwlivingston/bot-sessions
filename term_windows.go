package main

import (
	"os"
	"unsafe"
)

var procGetConsoleScreenBufferInfo = kernel32.NewProc("GetConsoleScreenBufferInfo")

type consoleScreenBufferInfo struct {
	size, cursor             [2]int16
	attributes               uint16
	left, top, right, bottom int16
	maxWindowSize            [2]int16
}

// consoleSize returns the size of f's visible console window, or zeros
// when f isn't a console.
func consoleSize(f *os.File) (width, height int) {
	var info consoleScreenBufferInfo
	if r, _, _ := procGetConsoleScreenBufferInfo.Call(f.Fd(), uintptr(unsafe.Pointer(&info))); r == 0 {
		return 0, 0
	}
	return int(info.right-info.left) + 1, int(info.bottom-info.top) + 1
}

var procGetConsoleMode = kernel32.NewProc("GetConsoleMode")

// stdinTerminal reports whether stdin is a console. A file mode check
// can't tell, because Windows reports NUL as a character device.
func stdinTerminal() bool {
	var mode uint32
	r, _, _ := procGetConsoleMode.Call(os.Stdin.Fd(), uintptr(unsafe.Pointer(&mode)))
	return r != 0
}
