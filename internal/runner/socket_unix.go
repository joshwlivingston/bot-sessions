//go:build !windows

package runner

import (
	"net"
	"os"
	"time"
)

// A short path also fits sockaddr_un on macOS, where TMPDIR can be long.
func address(key string) string { return "/tmp/bot-sessions-" + key + ".sock" }

func Listen(key string) (net.Listener, error) {
	path := address(key)
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

func dial(key string) (net.Conn, error) { return net.DialTimeout("unix", address(key), time.Second) }

func peerPID(c net.Conn, _ bool) (int, error) {
	raw, err := c.(*net.UnixConn).SyscallConn()
	if err != nil {
		return 0, err
	}
	var pid int
	if e := raw.Control(func(fd uintptr) { pid, err = peer(int(fd)) }); e != nil {
		return 0, e
	}
	return pid, err
}
