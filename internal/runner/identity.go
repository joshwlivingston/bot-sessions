package runner

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Start distinguishes a live ancestor from a reused PID. Its units belong
// to the platform and only processes on this machine compare it.
type Process struct {
	PID, Parent int
	Start       int64
	Name        string
}

func (p Process) Key() string { return fmt.Sprintf("%d-%d", p.PID, p.Start) }

func (p Process) Program() string {
	return strings.TrimSuffix(strings.ToLower(filepath.Base(p.Name)), ".exe")
}

func (p Process) SameProgram(other Process) bool {
	if p.Name == other.Name {
		return p.Name != ""
	}
	x, err := os.Stat(p.Name)
	y, e := os.Stat(other.Name)
	return err == nil && e == nil && os.SameFile(x, y)
}

// TestRootEnv names the test binary that go test started, as its Key. In a
// test binary, Ancestry stops there, so a test sees only its own processes
// and never the session or shell that ran go test.
const TestRootEnv = "BOT_SESSIONS_TEST_ROOT"

func init() {
	if !testing.Testing() || os.Getenv(TestRootEnv) != "" {
		return
	}
	if self, err := Self(); err == nil {
		os.Setenv(TestRootEnv, self.Key())
	}
}

// Ancestry lists pid's process and its ancestors, nearest first. A binary
// from go build ignores TestRootEnv, so an agent can't cut its own chain.
func Ancestry(pid int) ([]Process, error) {
	root := ""
	if testing.Testing() {
		root = os.Getenv(TestRootEnv)
	}
	var chain []Process
	for pid > 0 {
		p, err := identify(pid)
		if err != nil {
			if len(chain) > 0 && pid == 1 {
				break
			}
			return chain, err
		}
		if p.Start == 0 || len(chain) > 0 && p.Start > chain[len(chain)-1].Start || len(chain) >= 128 {
			return chain, errors.New("couldn't verify process ancestry")
		}
		chain = append(chain, p)
		if p.Parent <= 1 || p.Parent == pid || p.Key() == root {
			break
		}
		pid = p.Parent
	}
	return chain, nil
}

func Self() (Process, error) { return identify(os.Getpid()) }

func Connect(parent Process) (net.Conn, error) {
	c, peer, err := Dial(parent.Key())
	if err != nil {
		return nil, err
	}
	if peer != parent {
		c.Close()
		return nil, errors.New("couldn't verify the session wrapper")
	}
	return c, nil
}

// Dial connects to the listener at key and identifies the process that
// listens. The caller decides whether to trust that process.
func Dial(key string) (net.Conn, Process, error) {
	c, err := dial(key)
	if err != nil {
		return nil, Process{}, err
	}
	peer, err := Peer(c, false)
	if err != nil {
		c.Close()
		return nil, Process{}, err
	}
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	return c, peer, nil
}

func Peer(c net.Conn, server bool) (Process, error) {
	pid, err := peerPID(c, server)
	if err != nil || pid <= 0 {
		return Process{}, errors.New("couldn't identify the session peer")
	}
	return identify(pid)
}
