package runner

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func identify(pid int) (Process, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return Process{}, err
	}
	// The process name may itself contain spaces and closing parentheses.
	s := string(data)
	i, j := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	fields := strings.Fields(s[j+1:])
	if i < 0 || j <= i || len(fields) < 20 {
		return Process{}, fmt.Errorf("invalid process record for %d", pid)
	}
	parent, err := strconv.Atoi(fields[1])
	if err != nil {
		return Process{}, err
	}
	start, err := strconv.ParseInt(fields[19], 10, 64)
	name := s[i+1 : j]
	if path, e := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); e == nil {
		name = path
	}
	return Process{pid, parent, start, name}, err
}

// Processes lists every process on the machine, leaving out one that ends
// during the scan.
func Processes() ([]Process, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var procs []Process
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if p, err := identify(pid); err == nil {
			procs = append(procs, p)
		}
	}
	return procs, nil
}

func peer(fd int) (int, error) {
	c, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return 0, err
	}
	return int(c.Pid), nil
}
