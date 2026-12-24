package runner

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestMain lets tests run the test binary as a helper process, chosen by
// BOT_SESSIONS_HELPER.
func TestMain(m *testing.M) {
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
	case "interrupt":
		// The test binary sends Ctrl+C as bot-sessions interrupt does.
		pid, _ := strconv.Atoi(os.Args[1])
		if err := InterruptConsole(pid); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "interruptible":
		// On Ctrl+C, write the file that BOT_SESSIONS_MARKER names and exit.
		got := make(chan os.Signal, 1)
		signal.Notify(got, os.Interrupt)
		allowCtrlC()
		fmt.Println("ready")
		<-got
		if err := os.WriteFile(os.Getenv("BOT_SESSIONS_MARKER"), nil, 0o644); err != nil {
			os.Exit(1)
		}
	case "deaf":
		// Append a line to the file that BOT_SESSIONS_MARKER names for each
		// Ctrl+C, and keep running.
		got := make(chan os.Signal, 1)
		signal.Notify(got, os.Interrupt)
		allowCtrlC()
		fmt.Println("ready")
		for range got {
			f, err := os.OpenFile(os.Getenv("BOT_SESSIONS_MARKER"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			if err != nil {
				os.Exit(1)
			}
			fmt.Fprintln(f, "interrupted")
			f.Close()
		}
	case "deaf-parent":
		// Start a deaf child on this console, print its PID and exit on
		// Ctrl+C.
		child := helperCommand("deaf")
		out, err := child.StdoutPipe()
		if err == nil {
			err = child.Start()
		}
		if err == nil {
			_, err = out.Read(make([]byte, 5))
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		got := make(chan os.Signal, 1)
		signal.Notify(got, os.Interrupt)
		allowCtrlC()
		fmt.Println(child.Process.Pid)
		<-got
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
