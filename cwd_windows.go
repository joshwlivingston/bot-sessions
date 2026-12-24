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
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

const (
	processQueryInformation = 0x0400
	processVMRead           = 0x0010
	processBasicInformation = 0
	processWow64Information = 26
	maxUnicodeStringLength  = 32767 * 2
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
// Windows keeps its current folder, command line and environment in its own
// 32-bit block, which uses 4-byte pointers.
var (
	peb64 = pebLayout{parameters: 0x20, currentDir: 0x38, commandLine: 0x70, buffer: 8, pointer: 8, environment: 0x80, environmentSize: 0x3F0}
	peb32 = pebLayout{parameters: 0x10, currentDir: 0x24, commandLine: 0x40, buffer: 4, pointer: 4, environment: 0x48, environmentSize: 0x290}
)

type pebLayout struct {
	parameters, currentDir, commandLine, buffer, pointer, environment, environmentSize uintptr
}

// multiplexerProcess reports whether p is psmux's, such as the server of a
// multiplexer session that an older release started in the worktree, or the
// console that the server hosts. The server can outlive the wrapper for a
// moment after the session ends. A psmux server started by hand in the worktree
// counts too; a removal that then fails puts the worktree back.
func multiplexerProcess(p process) bool {
	mux := func(name string) bool {
		name = strings.TrimSuffix(strings.ToLower(name), ".exe")
		return name == "tmux" || name == "psmux"
	}
	return mux(p.name) || strings.EqualFold(p.name, "conhost.exe") && mux(p.host)
}

// waitMultiplexerGone waits up to wait for psmux's processes to leave dir,
// because Windows refuses to remove a folder that a process works in.
func (e *env) waitMultiplexerGone(dir string, wait time.Duration) {
	deadline := time.Now().Add(wait)
	for slices.ContainsFunc(e.processesIn(dir), multiplexerProcess) && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
}

// otherProcesses lists the processes that work in rec's worktree, other than
// bot-sessions, the session's running wrapper and the agent, the processes
// those two started, and the session's own processes that ownProcesses
// lists. Closing the session ends those. Another session's wrapper and
// the agent inherit the worktree variable too, and stay in the list.
func (e *env) otherProcesses(rec session.Session) []process {
	skip := map[int]bool{os.Getpid(): true}
	r := e.newRunner(e)
	for _, pid := range []int{rec.WrapperPID, rec.AgentPID} {
		if !r.Running(pid, rec.Started) {
			continue
		}
		skip[pid] = true
		for c := range runner.Descendants(pid) {
			skip[c] = true
		}
	}
	var others []process
	for _, p := range e.processesIn(rec.Worktree) {
		if multiplexerProcess(p) {
			continue
		}
		if e.sharedHelper(p) || !skip[p.pid] && (p.session != nil || !e.ownedBy(p.pid, rec.Worktree)) {
			others = append(others, p)
		}
	}
	return others
}

// ownProcesses lists the processes in rec's worktree that the session
// started: their BOT_SESSIONS_WORKTREE names the worktree. Git Bash runs
// each command as a process whose parent has already exited, so the
// command's process is missing from the agent's descendants. A session's
// wrapper and the agent are left out, because another session may have
// started them.
func (e *env) ownProcesses(rec session.Session) []process {
	var own []process
	for _, p := range e.processesIn(rec.Worktree) {
		if !e.sharedHelper(p) && p.session == nil && e.ownedBy(p.pid, rec.Worktree) {
			own = append(own, p)
		}
	}
	return own
}

// ownedBy reports whether pid is a process that the session in worktree
// started, other than bot-sessions itself.
func (e *env) ownedBy(pid int, worktree string) bool {
	if pid == os.Getpid() {
		return false
	}
	wt, ok := sessionWorktree(pid)
	return ok && e.samePath(wt, worktree)
}

// adoptSessions records a running session for issue n that works in the
// issue's worktree, or in the worktree of a record for n, when that worktree
// lacks a record or its record's wrapper has ended. end then closes the
// session as it closes every recorded session. It names each session that
// it records on stdout.
func (e *env) adoptSessions(root string, n int, stdout io.Writer) error {
	records, err := e.loadSessions()
	if err != nil {
		return err
	}
	dirs := []string{session.IssueDir(root, n)}
	for _, r := range records {
		if r.Issue == n && !slices.ContainsFunc(dirs, func(d string) bool { return e.samePath(d, r.Worktree) }) {
			dirs = append(dirs, r.Worktree)
		}
	}
	for _, dir := range dirs {
		i := slices.IndexFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, dir) })
		if i >= 0 && (e.sessionRunning(records[i]) || records[i].Closing()) {
			continue
		}
		found := e.processesIn(dir)
		j := slices.IndexFunc(found, func(p process) bool { return p.session != nil && p.session.Issue == n })
		if j < 0 {
			continue
		}
		p := found[j]
		rec := session.Session{Agent: p.session.Agent, Issue: n, Mode: p.session.Mode, WrapperPID: p.session.WrapperPID, Worktree: dir, Started: e.now()}
		// Without an agent PID, endSession ends the wrapper's tree.
		if p.pid != p.session.WrapperPID {
			rec.AgentPID = p.pid
		}
		err := e.updateSessions(func(records []session.Session) ([]session.Session, error) {
			records = slices.DeleteFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, dir) })
			return append(records, rec), nil
		})
		if err != nil {
			return err
		}
		why := "which lacks a record"
		if i >= 0 {
			why = "whose record names a wrapper that has ended"
		}
		fmt.Fprintf(stdout, "found %s in %s, %s\n", p.session.Describe(), dir, why)
	}
	return nil
}

// endLeftovers ends the session's own processes that still work in rec's
// worktree after the agent has ended, and the processes they started.
// A leftover shares the session's console, so Ctrl+C can't reach it alone.
// It names each process that it ends on stdout.
func (e *env) endLeftovers(rec session.Session, stdout io.Writer) error {
	// A process created after the listing has reused a PID, and Force
	// leaves it alone.
	listed := time.Now()
	var errs []error
	for _, p := range e.ownProcesses(rec) {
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
func (e *env) endIdleShells(rec session.Session, stdout io.Writer) error {
	// A process created after the listing has reused a PID, and Force
	// leaves it alone.
	listed := time.Now()
	var errs []error
	for _, p := range e.otherProcesses(rec) {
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
// folder inside it, with each one's host program, start time and session.
// It skips a process that it can't open, such as one that runs elevated.
func (e *env) processesIn(dir string) []process {
	table := snapshot()
	dir = longPath(dir)
	var found []process
	for pid := range table.entries {
		if cwd, ok := currentDir(pid); ok && e.within(dir, longPath(cwd)) {
			p := table.process(pid)
			p.idle = idleShell(pid, table)
			p.session, _ = table.session(pid)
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
	defer func() { _ = syscall.CloseHandle(snap) }()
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
	p.codexHelper = strings.EqualFold(p.name, "node_repl.exe") && strings.EqualFold(p.host, "codex.exe")
	return p
}

// The worktree variable cannot distinguish threads in a shared server.
// A missing parent also leaves ownership uncertain.
func (e *env) sharedHelper(p process) bool {
	return e.closingCodexPlan && strings.EqualFold(p.name, "node_repl.exe")
}

// session finds the bot-sessions session that pid belongs to: pid is the
// session's wrapper, or its parent is. A parent created after pid has only
// reused the PID of pid's ended parent.
func (t processTable) session(pid int) (*session.Session, bool) {
	if s, ok := wrapperSession(pid); ok {
		return s, true
	}
	e, ok := t.entries[pid]
	if _, running := t.entries[e.parent]; !ok || !running || e.parent == pid {
		return nil, false
	}
	started, ok := t.created(pid)
	if !ok {
		return nil, false
	}
	if created, ok := t.created(e.parent); !ok || created.After(started) {
		return nil, false
	}
	return wrapperSession(e.parent)
}

// wrapperSession reads the session from pid's command line when pid is a
// session's wrapper.
func wrapperSession(pid int) (*session.Session, bool) {
	argv, ok := processArgs(pid)
	if !ok {
		return nil, false
	}
	s, ok := parseSessionArgs(argv)
	if !ok {
		return nil, false
	}
	s.WrapperPID = pid
	return s, true
}

// processArgs reads pid's command line and splits it as Windows programs
// do.
func processArgs(pid int) ([]string, bool) {
	line, ok := readPEB(pid, readCommandLine)
	if !ok || line == "" {
		return nil, false
	}
	p, err := syscall.UTF16PtrFromString(line)
	if err != nil {
		return nil, false
	}
	var n int32
	argv, err := syscall.CommandLineToArgv(p, &n)
	if err != nil {
		return nil, false
	}
	defer func() { _, _ = syscall.LocalFree(syscall.Handle(unsafe.Pointer(argv))) }()
	args := make([]string, n)
	for i, a := range argv[:n:n] {
		args[i] = syscall.UTF16ToString((*a)[:])
	}
	return args, true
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
	defer func() { _ = syscall.CloseHandle(h) }()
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
	return readUnicodeString(h, peb, l, l.currentDir)
}

func readCommandLine(h syscall.Handle, peb uintptr, l pebLayout) (string, bool) {
	return readUnicodeString(h, peb, l, l.commandLine)
}

// readUnicodeString reads the UNICODE_STRING at offset in the process
// parameters.
func readUnicodeString(h syscall.Handle, peb uintptr, l pebLayout, offset uintptr) (string, bool) {
	params, ok := readPointer(h, peb+l.parameters, l.pointer)
	if !ok {
		return "", false
	}
	var length uint16
	if !readMemory(h, params+offset, unsafe.Pointer(&length), 2) {
		return "", false
	}
	chars := unicodeStringChars(length)
	if chars == 0 {
		return "", false
	}
	buffer, ok := readPointer(h, params+offset+l.buffer, l.pointer)
	if !ok {
		return "", false
	}
	text := make([]uint16, chars)
	if !readMemory(h, buffer, unsafe.Pointer(&text[0]), uintptr(chars)*2) {
		return "", false
	}
	return syscall.UTF16ToString(text), true
}

// unicodeStringChars is the number of UTF-16 characters to read for a
// string of length bytes, or 0 when length is unusable. The length comes
// from another process, which may have set any value. A path and a command
// line both hold at most 32,767 characters.
func unicodeStringChars(length uint16) int {
	if length > maxUnicodeStringLength {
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
