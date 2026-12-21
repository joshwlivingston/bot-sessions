package runner

import "golang.org/x/sys/unix"

func identify(pid int) (Process, error) {
	p, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return Process{}, err
	}
	return Process{pid, int(p.Eproc.Ppid), p.Proc.P_starttime.Nano(), unix.ByteSliceToString(p.Proc.P_comm[:])}, nil
}

func peer(fd int) (int, error) {
	return unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
}
