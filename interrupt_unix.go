//go:build !windows

package main

// interrupt is nil, because only Windows ends a session with Ctrl+C.
var interrupt func(pid int) error
