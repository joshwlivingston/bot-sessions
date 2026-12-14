//go:build !windows

package runner

import "syscall"

func groupAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

func isWindows() bool { return false }

func allowCtrlC() {}

// interruptHelper is nil, because only Windows sends Ctrl+C.
var interruptHelper func(pid int) error
