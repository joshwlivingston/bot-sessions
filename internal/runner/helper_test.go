package runner

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/keys"
)

// TestMain lets tests run the test binary as a helper process, chosen by
// BOT_SESSIONS_HELPER.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "pane-input" {
		restore, err := keys.Raw(os.Stdin)
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		defer restore()
		fmt.Println("ready")
		var received []byte
		buf := make([]byte, 64)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil {
				return
			}
			received = append(received, buf[:n]...)
			fmt.Printf("  bytes %x\n", received)
		}
	}
	switch os.Getenv("BOT_SESSIONS_HELPER") {
	case "":
		os.Exit(m.Run())
	case "sleep":
		time.Sleep(time.Minute)
	case "ancestry":
		// Write this process's Ancestry to the file that BOT_SESSIONS_MARKER
		// names, one key per line. An ancestor above go test may have
		// exited, so the chain counts even with an error.
		chain, _ := Ancestry(os.Getpid())
		var keys []string
		for _, p := range chain {
			keys = append(keys, p.Key())
		}
		if err := os.WriteFile(os.Getenv("BOT_SESSIONS_MARKER"), []byte(strings.Join(keys, "\n")), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "tree":
		child := helperCommand("sleep")
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(child.Process.Pid)
		time.Sleep(time.Minute)
	case "orphan":
		// Start a sleep child, print its PID and exit before it.
		child := helperCommand("sleep")
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(child.Process.Pid)
	case "ready":
		fmt.Println("ready")
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

func helperCommand(mode string, args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "BOT_SESSIONS_HELPER="+mode)
	return cmd
}

// startHelper starts a helper process in its own process group and reaps it
// when it ends, so a dead process never lingers as a zombie.
func startHelper(t *testing.T, mode string) (int, *bufio.Reader) {
	t.Helper()
	return startProgram(t, os.Args[0], mode)
}

// startProgram starts a helper from path, which holds a copy of the test
// binary.
func startProgram(t *testing.T, path, mode string) (int, *bufio.Reader) {
	t.Helper()
	cmd := exec.Command(path)
	cmd.Env = append(os.Environ(), "BOT_SESSIONS_HELPER="+mode)
	cmd.SysProcAttr = groupAttr()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return cmd.Process.Pid, bufio.NewReader(out)
}
