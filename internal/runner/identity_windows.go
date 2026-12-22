package runner

import (
	"errors"
	"net"
	"syscall"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"github.com/Microsoft/go-winio/pkg/process"
	"golang.org/x/sys/windows"
)

func identify(pid int) (Process, error) {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return Process{}, err
	}
	defer func() { _ = syscall.CloseHandle(snap) }()
	entry := syscall.ProcessEntry32{Size: uint32(unsafe.Sizeof(syscall.ProcessEntry32{}))}
	for err = syscall.Process32First(snap, &entry); err == nil; err = syscall.Process32Next(snap, &entry) {
		if int(entry.ProcessID) != pid {
			continue
		}
		created, ok := Created(pid)
		if !ok {
			return Process{}, errors.New("couldn't read process creation time")
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if err != nil {
			return Process{}, err
		}
		defer func() { _ = windows.CloseHandle(h) }()
		name, err := process.QueryFullProcessImageName(h, 0)
		return Process{pid, int(entry.ParentProcessID), created.UnixNano(), name}, err
	}
	return Process{}, err
}

func address(key string) string { return `\\.\pipe\bot-sessions-` + key }

func Listen(key string) (net.Listener, error) {
	return winio.ListenPipe(address(key), &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;OW)"})
}

func dial(key string) (net.Conn, error) {
	timeout := time.Second
	return winio.DialPipe(address(key), &timeout)
}

func peerPID(c net.Conn, server bool) (int, error) {
	f, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return 0, errors.New("missing pipe handle")
	}
	query := windows.GetNamedPipeServerProcessId
	if server {
		query = windows.GetNamedPipeClientProcessId
	}
	var pid uint32
	err := query(windows.Handle(f.Fd()), &pid)
	return int(pid), err
}
