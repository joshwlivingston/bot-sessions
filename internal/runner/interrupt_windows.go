package runner

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"
	"unsafe"
)

const ctrlCEvent = 0

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procAttachConsole            = kernel32.NewProc("AttachConsole")
	procFreeConsole              = kernel32.NewProc("FreeConsole")
	procSetConsoleCtrlHandler    = kernel32.NewProc("SetConsoleCtrlHandler")
	procGenerateConsoleCtrlEvent = kernel32.NewProc("GenerateConsoleCtrlEvent")
	procGetConsoleProcessList    = kernel32.NewProc("GetConsoleProcessList")
)

// InterruptConsole sends Ctrl+C to every process on pid's console. Claude
// Code ends its Remote Control session when it exits on Ctrl+C, which a
// forced kill prevents. Claude Code exits on the second Ctrl+C. The second
// one waits for pid to still run, because once Claude Code exits its session
// wrapper runs git, which Ctrl+C would end.
func InterruptConsole(pid int) error {
	_, _, _ = procFreeConsole.Call()
	if r, _, err := procAttachConsole.Call(uintptr(pid)); r == 0 {
		return fmt.Errorf("attaching to the console of process %d: %w", pid, err)
	}
	// Go's own console handler would end this process on the event.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	_, _, _ = procSetConsoleCtrlHandler.Call(0, 1)
	for i := 0; i < 2; i++ {
		if i > 0 {
			time.Sleep(500 * time.Millisecond)
			if !Alive(pid, time.Time{}) {
				break
			}
		}
		if r, _, err := procGenerateConsoleCtrlEvent.Call(ctrlCEvent, 0); r == 0 {
			return fmt.Errorf("sending Ctrl+C to the console of process %d: %w", pid, err)
		}
	}
	return nil
}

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
