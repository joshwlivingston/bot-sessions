package main

import "syscall"

func groupAttr() *syscall.SysProcAttr { return nil }

func isWindows() bool { return true }
