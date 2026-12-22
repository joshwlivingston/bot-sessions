//go:build !windows

package runner

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

// Tree is a started command with every process that it starts, held in
// the command's own process group. A process that outlives its parent stays
// in the group.
type Tree struct {
	pgid int
}

// StartTree starts cmd in a new process group, so that End can end every
// process it starts. The group leaves the terminal's foreground group, so
// cmd must leave the terminal alone. A process that moves to another group
// escapes End.
func StartTree(cmd *exec.Cmd) (*Tree, error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &Tree{cmd.Process.Pid}, nil
}

// End ends every process in the tree and waits up to DefaultKillWait for
// them to exit. Call it after cmd.Wait, because the group lasts until its
// leader is reaped.
func (t *Tree) End() error {
	if err := syscall.Kill(-t.pgid, syscall.SIGKILL); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return fmt.Errorf("ending process group %d: %w", t.pgid, err)
	}
	deadline := time.Now().Add(DefaultKillWait)
	for !errors.Is(syscall.Kill(-t.pgid, 0), syscall.ESRCH) {
		if time.Now().After(deadline) {
			return fmt.Errorf("process group %d still runs %s after it was told to end", t.pgid, DefaultKillWait)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil
}

// Close leaves the tree's processes running.
func (*Tree) Close() {}
