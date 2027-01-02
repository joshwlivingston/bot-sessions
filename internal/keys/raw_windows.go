package keys

import (
	"os"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode = kernel32.NewProc("SetConsoleMode")
)

const (
	enableProcessedInput       = 0x0001
	enableLineInput            = 0x0002
	enableEchoInput            = 0x0004
	enableVirtualTerminalInput = 0x0200
)

// Raw turns off line input and echo on f, the console's input, and returns a
// function that restores its old mode. Processed input stays on, and Ctrl+C
// still raises an interrupt. Virtual terminal input makes arrow keys arrive
// as the same escape sequences as on Unix.
func Raw(f *os.File) (restore func(), err error) {
	return raw(f, false)
}

func raw(f *os.File, forward bool) (restore func(), err error) {
	var old uint32
	if r, _, err := procGetConsoleMode.Call(f.Fd(), uintptr(unsafe.Pointer(&old))); r == 0 {
		return nil, err
	}
	raw := old&^(enableLineInput|enableEchoInput) | enableVirtualTerminalInput
	if forward {
		raw &^= enableProcessedInput
	}
	if r, _, err := procSetConsoleMode.Call(f.Fd(), uintptr(raw)); r == 0 {
		return nil, err
	}
	return func() { _, _, _ = procSetConsoleMode.Call(f.Fd(), uintptr(old)) }, nil
}

// os.File.Read treats Ctrl+Z as EOF on a Windows console.
func inputReader(f *os.File) func() (string, error) {
	buf := make([]uint16, 1024)
	pending := 0
	return func() (string, error) {
		var n uint32
		if err := syscall.ReadConsole(syscall.Handle(f.Fd()), &buf[pending], uint32(len(buf)-pending), &n, nil); err != nil {
			return "", err
		}
		units := buf[:pending+int(n)]
		pending = 0
		if end := len(units) - 1; end >= 0 && units[end] >= 0xd800 && units[end] <= 0xdbff {
			pending = 1
			text := string(utf16.Decode(units[:end]))
			buf[0] = units[end]
			return text, nil
		}
		return string(utf16.Decode(units)), nil
	}
}
