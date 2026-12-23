package runner

import (
	"syscall"
	"unsafe"
)

var (
	kernel32                  = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
)

// consoleProcesses lists the processes on this process's console, or none
// when it lacks a console.
func consoleProcesses() []uint32 {
	list := make([]uint32, 64)
	for {
		n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&list[0])), uintptr(len(list)))
		if int(n) <= len(list) {
			return list[:n]
		}
		list = make([]uint32, n)
	}
}
