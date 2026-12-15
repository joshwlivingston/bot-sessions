package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

const (
	processQueryInformation   = 0x0400
	processVMRead             = 0x0010
	processBasicInformation   = 0
	processWow64Information   = 26
	maxCurrentDirectoryLength = 32767 * 2
	// maxEnvironmentSize caps the environment block read from another
	// process, which may have set any size.
	maxEnvironmentSize = 1 << 20
)

var (
	kernel32                      = syscall.NewLazyDLL("kernel32.dll")
	ntdll                         = syscall.NewLazyDLL("ntdll.dll")
	procNtQueryInformationProcess = ntdll.NewProc("NtQueryInformationProcess")
	procReadProcessMemory         = kernel32.NewProc("ReadProcessMemory")
)

// Offsets into the process environment block (PEB) and its process
// parameters, from RTL_USER_PROCESS_PARAMETERS. A 32-bit process on 64-bit
// Windows keeps its current folder and environment in its own 32-bit block,
// which uses 4-byte pointers.
var (
	peb64 = pebLayout{parameters: 0x20, currentDir: 0x38, buffer: 8, pointer: 8, environment: 0x80, environmentSize: 0x3F0}
	peb32 = pebLayout{parameters: 0x10, currentDir: 0x24, buffer: 4, pointer: 4, environment: 0x48, environmentSize: 0x290}
)

type pebLayout struct {
	parameters, currentDir, buffer, pointer, environment, environmentSize uintptr
}

// otherProcesses lists the processes that work in rec's worktree, other than
// bot-sessions, the session's running wrapper and Claude Code, the processes
// those two started, and the session's own processes that ownProcesses
// lists. Closing the session ends those.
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
		if !skip[p.pid] && !ownedBy(p.pid, rec.Worktree) {
			others = append(others, p)
		}
	}
	return others
}

// ownProcesses lists the processes in rec's worktree that the session
// started: their BOT_SESSIONS_WORKTREE names the worktree. Git Bash runs
// each command as a process whose parent has already exited, so the
// command's process is missing from Claude Code's descendants.
func ownProcesses(rec sessionRecord) []process {
	var own []process
	for _, p := range processesIn(rec.Worktree) {
		if ownedBy(p.pid, rec.Worktree) {
			own = append(own, p)
		}
	}
	return own
}

// ownedBy reports whether pid is a process that the session in worktree
// started, other than bot-sessions itself.
func ownedBy(pid int, worktree string) bool {
	if pid == os.Getpid() {
		return false
	}
	wt, ok := sessionWorktree(pid)
	return ok && samePath(wt, worktree)
}

// endLeftovers ends the session's own processes that still work in rec's
// worktree after Claude Code has ended, and the processes they started.
// A leftover shares the session's console, so Ctrl+C can't reach it alone.
// It names each process that it ends on stdout.
func endLeftovers(rec sessionRecord, stdout io.Writer) error {
	// A process created after the listing has reused a PID, and Force
	// leaves it alone.
	listed := time.Now()
	var errs []error
	for _, p := range ownProcesses(rec) {
		// A process may have ended on its own, or with an earlier
		// process's tree, after the listing.
		if !runner.Alive(p.pid, listed) {
			continue
		}
		if err := runner.Force(p.pid, listed); err != nil {
			errs = append(errs, err)
			continue
		}
		fmt.Fprintf(stdout, "ended %s (process %d) in %s\n", p.name, p.pid, rec.Worktree)
	}
	return errors.Join(errs...)
}

// endIdleShells ends the idle shells in rec's worktree, other than the
// session's own, and names each one on stdout.
func endIdleShells(rec sessionRecord, stdout io.Writer) error {
	// A process created after the listing has reused a PID, and Force
	// leaves it alone.
	listed := time.Now()
	var errs []error
	for _, p := range otherProcesses(rec) {
		if !p.idle || !runner.Alive(p.pid, listed) {
			continue
		}
		if err := runner.Force(p.pid, listed); err != nil {
			errs = append(errs, err)
			continue
		}
		fmt.Fprintf(stdout, "ended %s (process %d) in %s\n", p.name, p.pid, rec.Worktree)
	}
	return errors.Join(errs...)
}

// processesIn lists the running processes whose current folder is dir or a
// folder inside it, with each one's host program and start time. It skips a
// process that it can't open, such as one that runs elevated.
func processesIn(dir string) []process {
	table := snapshot()
	dir = longPath(dir)
	var found []process
	for pid := range table.entries {
		if cwd, ok := currentDir(pid); ok && within(dir, longPath(cwd)) {
			p := table.process(pid)
			p.idle = idleShell(pid, table)
			found = append(found, p)
		}
	}
	slices.SortFunc(found, func(a, b process) int { return a.pid - b.pid })
	return found
}

// processEntry is one process in a snapshot.
type processEntry struct {
	name   string
	parent int
}

// processTable holds every process that ran when the snapshot was taken.
// created is runner.Created, and tests replace it.
type processTable struct {
	entries  map[int]processEntry
	children map[int][]int
	created  func(pid int) (time.Time, bool)
}

// snapshot lists the running processes, or none when Windows refuses.
func snapshot() processTable {
	table := processTable{entries: map[int]processEntry{}, children: map[int][]int{}, created: runner.Created}
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return table
	}
	defer syscall.CloseHandle(snap)
	e := syscall.ProcessEntry32{Size: uint32(unsafe.Sizeof(syscall.ProcessEntry32{}))}
	for err := syscall.Process32First(snap, &e); err == nil; err = syscall.Process32Next(snap, &e) {
		pid, parent := int(e.ProcessID), int(e.ParentProcessID)
		if pid == 0 {
			continue
		}
		table.entries[pid] = processEntry{syscall.UTF16ToString(e.ExeFile[:]), parent}
		table.children[parent] = append(table.children[parent], pid)
	}
	return table
}

// shells are the programs that wait for a command when they are idle.
var shells = []string{"cmd.exe", "powershell.exe", "pwsh.exe", "bash.exe"}

// idleShell reports whether pid is a shell whose only children are
// conhost.exe and idle shells. A shell in a console window has a conhost.exe
// child, and Git Bash runs its shell as a child of a bash.exe launcher. A
// child created before pid has only inherited a reused PID. A child whose
// start time is unknown keeps the shell busy.
func idleShell(pid int, t processTable) bool {
	e, ok := t.entries[pid]
	if !ok || !slices.ContainsFunc(shells, func(s string) bool { return strings.EqualFold(s, e.name) }) {
		return false
	}
	started, ok := t.created(pid)
	if !ok {
		return false
	}
	for _, c := range t.children[pid] {
		created, ok := t.created(c)
		switch {
		case c == pid:
		case !ok:
			return false
		case created.Before(started):
		case strings.EqualFold(t.entries[c].name, "conhost.exe"), idleShell(c, t):
		default:
			return false
		}
	}
	return true
}

// process names pid with its host program and start time. A process keeps
// its parent's PID after the parent ends, and Windows hands the PID out
// again, so a parent created after pid isn't its host.
func (t processTable) process(pid int) process {
	e := t.entries[pid]
	p := process{pid: pid, name: e.name}
	started, ok := t.created(pid)
	if !ok {
		return p
	}
	p.started = started
	if parent, running := t.entries[e.parent]; running && e.parent != pid {
		if created, ok := t.created(e.parent); ok && !created.After(started) {
			p.host = parent.name
		}
	}
	return p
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
	return readPEB(pid, readCurrentDir)
}

// sessionWorktree reads pid's BOT_SESSIONS_WORKTREE from its environment.
func sessionWorktree(pid int) (string, bool) {
	return readPEB(pid, func(h syscall.Handle, peb uintptr, l pebLayout) (string, bool) {
		block, ok := readEnvironment(h, peb, l)
		if !ok {
			return "", false
		}
		return envValue(block, worktreeEnv)
	})
}

// readPEB opens pid, finds its process environment block and its layout,
// and passes them to read.
func readPEB(pid int, read func(h syscall.Handle, peb uintptr, l pebLayout) (string, bool)) (string, bool) {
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
		return read(h, wow64, peb32)
	}
	var info struct {
		exitStatus uintptr
		peb        uintptr
		rest       [4]uintptr
	}
	if !queryProcess(h, processBasicInformation, unsafe.Pointer(&info), unsafe.Sizeof(info)) {
		return "", false
	}
	return read(h, info.peb, peb64)
}

// readEnvironment reads the process's environment block as UTF-16.
func readEnvironment(h syscall.Handle, peb uintptr, l pebLayout) ([]uint16, bool) {
	params, ok := readPointer(h, peb+l.parameters, l.pointer)
	if !ok {
		return nil, false
	}
	size, ok := readPointer(h, params+l.environmentSize, l.pointer)
	if !ok {
		return nil, false
	}
	chars := environmentChars(uint64(size))
	if chars == 0 {
		return nil, false
	}
	env, ok := readPointer(h, params+l.environment, l.pointer)
	if !ok {
		return nil, false
	}
	block := make([]uint16, chars)
	if !readMemory(h, env, unsafe.Pointer(&block[0]), uintptr(chars)*2) {
		return nil, false
	}
	return block, true
}

// environmentChars is the number of UTF-16 characters to read for an
// environment block of size bytes, or 0 when size is unusable.
func environmentChars(size uint64) int {
	if size > maxEnvironmentSize {
		return 0
	}
	return int(size / 2)
}

// envValue finds name in an environment block of NAME=value strings, each
// ending in a zero. Windows matches names without regard to case.
func envValue(block []uint16, name string) (string, bool) {
	for len(block) > 0 {
		end := 0
		for end < len(block) && block[end] != 0 {
			end++
		}
		if end == 0 {
			break
		}
		entry := syscall.UTF16ToString(block[:end])
		// A name may start with =, as in the =C: entries that cmd keeps.
		if i := strings.Index(entry[1:], "="); i >= 0 && strings.EqualFold(entry[:i+1], name) {
			return entry[i+2:], true
		}
		block = block[min(end+1, len(block)):]
	}
	return "", false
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
