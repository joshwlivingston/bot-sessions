package runner

import (
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"github.com/Microsoft/go-winio/pkg/process"
	"golang.org/x/sys/windows"
)

func identify(pid int) (Process, error) {
	found, err := Process{}, fmt.Errorf("couldn't find process %d", pid)
	if e := eachProcess(func(id, parent int) bool {
		if id == pid {
			found, err = describe(id, parent)
		}
		return id != pid
	}); e != nil {
		return Process{}, e
	}
	return found, err
}

// Processes lists every process on the machine, leaving out one that ends
// during the scan or that this user can't open.
func Processes() ([]Process, error) {
	var procs []Process
	err := eachProcess(func(id, parent int) bool {
		if p, err := describe(id, parent); err == nil {
			procs = append(procs, p)
		}
		return true
	})
	return procs, err
}

// eachProcess calls visit for each process in one snapshot, until visit
// returns false.
func eachProcess(visit func(pid, parent int) bool) error {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return err
	}
	defer func() { _ = syscall.CloseHandle(snap) }()
	entry := syscall.ProcessEntry32{Size: uint32(unsafe.Sizeof(syscall.ProcessEntry32{}))}
	for err = syscall.Process32First(snap, &entry); err == nil; err = syscall.Process32Next(snap, &entry) {
		if !visit(int(entry.ProcessID), int(entry.ParentProcessID)) {
			return nil
		}
	}
	if errors.Is(err, syscall.ERROR_NO_MORE_FILES) {
		return nil
	}
	return err
}

func describe(pid, parent int) (Process, error) {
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
	return Process{pid, parent, created.UnixNano(), name}, err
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
