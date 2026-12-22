package runner

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

func identify(pid int) (Process, error) {
	p, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return Process{}, err
	}
	return describe(p), nil
}

// Processes lists every process on the machine.
func Processes() ([]Process, error) {
	all, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	procs := make([]Process, 0, len(all))
	for i := range all {
		procs = append(procs, describe(&all[i]))
	}
	return procs, nil
}

func describe(p *unix.KinfoProc) Process {
	pid := int(p.Proc.P_pid)
	name, err := executablePath(pid)
	if err != nil {
		// P_comm is truncated to 16 bytes, but still names the program.
		name = unix.ByteSliceToString(p.Proc.P_comm[:])
	}
	return Process{pid, int(p.Eproc.Ppid), p.Proc.P_starttime.Nano(), name}
}

// executablePath does what libproc's proc_pidpath does, without cgo.
// KERN_PROCARGS2 is avoided because it keeps the path as passed to execve,
// which can be relative.
func executablePath(pid int) (string, error) {
	const (
		callPIDInfo   = 2    // PROC_INFO_CALL_PIDINFO
		pidPathInfo   = 11   // PROC_PIDPATHINFO
		pathInfoBytes = 4096 // PROC_PIDPATHINFO_MAXSIZE, 4 * MAXPATHLEN
	)
	buf := make([]byte, pathInfoBytes)
	_, _, errno := unix.Syscall6(unix.SYS_PROC_INFO, callPIDInfo, uintptr(pid), pidPathInfo, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))) //nolint:staticcheck // x/sys lacks a libSystem wrapper for proc_pidpath, and calling libSystem without cgo needs assembly.
	if errno != 0 {
		return "", errno
	}
	if buf[0] == 0 {
		return "", unix.ENOENT
	}
	return unix.ByteSliceToString(buf), nil
}

func peer(fd int) (int, error) {
	return unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
}
