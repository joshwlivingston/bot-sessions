//go:build !windows

package main

// systemInterrupt is nil, because only Windows ends a session with Ctrl+C.
func systemInterrupt() func(e *env, pid int) error {
	return nil
}
