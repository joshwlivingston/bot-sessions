package main

import (
	"os"
	"syscall"
	"unsafe"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

const (
	processQueryInformation   = 0x0400
	processVMRead             = 0x0010
	processBasicInformation   = 0
	processWow64Information   = 26
	maxCurrentDirectoryLength = 32767 * 2
)

var (
	kernel32                      = syscall.NewLazyDLL("kernel32.dll")
	ntdll                         = syscall.NewLazyDLL("ntdll.dll")
	procNtQueryInformationProcess = ntdll.NewProc("NtQueryInformationProcess")
	procReadProcessMemory         = kernel32.NewProc("ReadProcessMemory")
)

// Offsets into the process environment block (PEB) and its process
// parameters. A 32-bit process on 64-bit Windows keeps its current folder in
// its own 32-bit block, which uses 4-byte pointers.
var (
	peb64 = pebLayout{parameters: 0x20, currentDir: 0x38, buffer: 8, pointer: 8}
	peb32 = pebLayout{parameters: 0x10, currentDir: 0x24, buffer: 4, pointer: 4}
)

type pebLayout struct {
	parameters, currentDir, buffer, pointer uintptr
}

// otherProcesses lists the processes that work in rec's worktree, other than
// bot-sessions, the session's running wrapper and Claude Code, and the
// processes those two started. Closing the session ends those.
func otherProcesses(rec sessionRecord) []process {
	skip := map[int]bool{os.Getpid(): true}
	r := newRunner()
	for _, pid := range []int{rec.WrapperPID, rec.ClaudePID} {
		if !r.Running(pid, rec.Started) {
			continue
		}
		skip[pid] = true
		for c := range runner.Descendants(pid) {
			skip[c] = true
		}
	}
	var others []process
	for _, p := range processesIn(rec.Worktree) {
		if !skip[p.pid] {
			others = append(others, p)
		}
	}
	return others
}

// processesIn lists the running processes whose current folder is dir or a
// folder inside it. It skips a process that it can't open, such as one that
// runs elevated.
func processesIn(dir string) []process {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer syscall.CloseHandle(snap)
	dir = longPath(dir)
	var found []process
	e := syscall.ProcessEntry32{Size: uint32(unsafe.Sizeof(syscall.ProcessEntry32{}))}
	for err := syscall.Process32First(snap, &e); err == nil; err = syscall.Process32Next(snap, &e) {
		pid := int(e.ProcessID)
		if pid == 0 {
			continue
		}
		if cwd, ok := currentDir(pid); ok && within(dir, longPath(cwd)) {
			found = append(found, process{pid, syscall.UTF16ToString(e.ExeFile[:])})
		}
	}
	return found
}

// longPath expands short 8.3 names, so two spellings of one folder match.
func longPath(path string) string {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	buf := make([]uint16, syscall.MAX_PATH)
	for {
		n, err := syscall.GetLongPathName(p, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 {
			return path
		}
		if int(n) <= len(buf) {
			return syscall.UTF16ToString(buf[:n])
		}
		buf = make([]uint16, n)
	}
}

// currentDir reads pid's current folder from its process environment block.
func currentDir(pid int) (string, bool) {
	h, err := syscall.OpenProcess(processQueryInformation|processVMRead, false, uint32(pid))
	if err != nil {
		return "", false
	}
	defer syscall.CloseHandle(h)
	var wow64 uintptr
	if !queryProcess(h, processWow64Information, unsafe.Pointer(&wow64), unsafe.Sizeof(wow64)) {
		return "", false
	}
	if wow64 != 0 {
		return readCurrentDir(h, wow64, peb32)
	}
	var info struct {
		exitStatus uintptr
		peb        uintptr
		rest       [4]uintptr
	}
	if !queryProcess(h, processBasicInformation, unsafe.Pointer(&info), unsafe.Sizeof(info)) {
		return "", false
	}
	return readCurrentDir(h, info.peb, peb64)
}

func readCurrentDir(h syscall.Handle, peb uintptr, l pebLayout) (string, bool) {
	params, ok := readPointer(h, peb+l.parameters, l.pointer)
	if !ok {
		return "", false
	}
	var length uint16
	if !readMemory(h, params+l.currentDir, unsafe.Pointer(&length), 2) {
		return "", false
	}
	chars := currentDirChars(length)
	if chars == 0 {
		return "", false
	}
	buffer, ok := readPointer(h, params+l.currentDir+l.buffer, l.pointer)
	if !ok {
		return "", false
	}
	path := make([]uint16, chars)
	if !readMemory(h, buffer, unsafe.Pointer(&path[0]), uintptr(chars)*2) {
		return "", false
	}
	return syscall.UTF16ToString(path), true
}

// currentDirChars is the number of UTF-16 characters to read for a path of
// length bytes, or 0 when length is unusable. The length comes from another
// process, which may have set any value.
func currentDirChars(length uint16) int {
	if length > maxCurrentDirectoryLength {
		return 0
	}
	return int(length / 2)
}

func readPointer(h syscall.Handle, addr, size uintptr) (uintptr, bool) {
	var p uint64
	ok := readMemory(h, addr, unsafe.Pointer(&p), size)
	return uintptr(p), ok
}

func readMemory(h syscall.Handle, addr uintptr, dst unsafe.Pointer, size uintptr) bool {
	var n uintptr
	r, _, _ := procReadProcessMemory.Call(uintptr(h), addr, uintptr(dst), size, uintptr(unsafe.Pointer(&n)))
	return r != 0 && n == size
}

func queryProcess(h syscall.Handle, class uintptr, dst unsafe.Pointer, size uintptr) bool {
	status, _, _ := procNtQueryInformationProcess.Call(uintptr(h), class, uintptr(dst), size, 0)
	return status == 0
}
