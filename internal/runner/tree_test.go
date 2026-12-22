package runner

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// startOrphan starts the orphan helper with StartTree, waits for it to exit
// and returns the tree and the PID of the child it left running.
func startOrphan(t *testing.T) (*Tree, int) {
	t.Helper()
	cmd := helperCommand("orphan")
	var out strings.Builder
	cmd.Stdout = &out
	tree, err := StartTree(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		tree.Close()
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(out.String()))
	if err != nil {
		tree.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = killTree(child, time.Time{}, nil, DefaultKillWait) })
	if !Alive(child, time.Time{}) {
		t.Fatalf("child %d is not running after its parent exited", child)
	}
	return tree, child
}

func TestTreeEndEndsOrphans(t *testing.T) {
	t.Parallel()
	control, _ := startHelper(t, "sleep")
	tree, child := startOrphan(t)
	if err := tree.End(); err != nil {
		t.Fatal(err)
	}
	if Alive(child, time.Time{}) {
		t.Errorf("child %d still runs after End", child)
	}
	if !Alive(control, time.Time{}) {
		t.Error("control process ended")
	}
}

func TestTreeCloseLeavesProcesses(t *testing.T) {
	t.Parallel()
	tree, child := startOrphan(t)
	tree.Close()
	time.Sleep(100 * time.Millisecond)
	if !Alive(child, time.Time{}) {
		t.Errorf("child %d ended after Close", child)
	}
}
