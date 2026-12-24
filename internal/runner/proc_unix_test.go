//go:build !windows

package runner

import "syscall"

func groupAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

func isWindows() bool { return false }
