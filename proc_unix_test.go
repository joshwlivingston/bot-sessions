//go:build !windows

package main

import "syscall"

func groupAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

func isWindows() bool { return false }

func allowCtrlC() {}
