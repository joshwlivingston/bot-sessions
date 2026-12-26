//go:build linux || darwin

package keys

import (
	"os"
	"syscall"
	"unsafe"
)

// Raw turns off line input and echo on f, the terminal's input, and returns
// a function that restores its old mode. ISIG stays on, and Ctrl+C still
// raises an interrupt.
func Raw(f *os.File) (restore func(), err error) {
	return raw(f, false)
}

func raw(f *os.File, forward bool) (restore func(), err error) {
	var old syscall.Termios
	if err := ioctl(f, getTermios, &old); err != nil {
		return nil, err
	}
	raw := old
	raw.Lflag &^= syscall.ICANON | syscall.ECHO
	if forward {
		raw.Lflag &^= syscall.ISIG | syscall.IEXTEN
		raw.Iflag &^= syscall.ICRNL | syscall.INLCR | syscall.IGNCR | syscall.IXON | syscall.IXOFF | syscall.ISTRIP | syscall.PARMRK | syscall.BRKINT
	}
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0
	if err := ioctl(f, setTermios, &raw); err != nil {
		return nil, err
	}
	return func() { _ = ioctl(f, setTermios, &old) }, nil
}

func ioctl(f *os.File, req uintptr, t *syscall.Termios) error {
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, uintptr(unsafe.Pointer(t))); errno != 0 {
		return errno
	}
	return nil
}
