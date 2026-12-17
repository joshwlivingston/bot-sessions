package keys

import (
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode = kernel32.NewProc("SetConsoleMode")
)

const (
	enableLineInput            = 0x0002
	enableEchoInput            = 0x0004
	enableVirtualTerminalInput = 0x0200
)

// Raw turns off line input and echo on f, the console's input, and returns a
// function that restores its old mode. Processed input stays on, and Ctrl+C
// still raises an interrupt. Virtual terminal input makes arrow keys arrive
// as the same escape sequences as on Unix.
func Raw(f *os.File) (restore func(), err error) {
	var old uint32
	if r, _, err := procGetConsoleMode.Call(f.Fd(), uintptr(unsafe.Pointer(&old))); r == 0 {
		return nil, err
	}
	raw := old&^(enableLineInput|enableEchoInput) | enableVirtualTerminalInput
	if r, _, err := procSetConsoleMode.Call(f.Fd(), uintptr(raw)); r == 0 {
		return nil, err
	}
	return func() { _, _, _ = procSetConsoleMode.Call(f.Fd(), uintptr(old)) }, nil
}
