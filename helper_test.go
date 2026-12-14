package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/roborev"
)

// TestMain lets tests run the test binary as a helper process, chosen by
// BOT_SESSIONS_HELPER.
func TestMain(m *testing.M) {
	switch os.Getenv("BOT_SESSIONS_HELPER") {
	case "":
		// Tests that close sessions would otherwise ask the developer's
		// roborev daemon for jobs.
		listReviews = func(string, ...string) ([]roborev.Job, error) { return nil, nil }
		// The developer's own rules would change what rules prints.
		userRulesDir = func() (string, error) { return "", errors.New("tests have no user level") }
		machineRulesDir = func() string { return filepath.Join(os.TempDir(), "bot-sessions-tests-lack-a-machine-level") }
		os.Exit(m.Run())
	case "sleep":
		time.Sleep(time.Minute)
	case "tree":
		child := helperCommand("sleep")
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(child.Process.Pid)
		time.Sleep(time.Minute)
	case "main":
		// The test binary runs as bot-sessions, and as a Claude Code that
		// sleeps when its first argument is sleep. A session puts
		// --settings <json> before the arguments it passes on. A check
		// for sleep anywhere would match the wrapper's own arguments.
		args := os.Args[1:]
		if len(args) > 2 && args[0] == "--settings" {
			args = args[2:]
		}
		if len(args) > 0 && args[0] == "sleep" {
			time.Sleep(time.Minute)
			os.Exit(0)
		}
		os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
	case "claude-copy", "claude-closing":
		os.Exit(fakeClaude(os.Getenv("BOT_SESSIONS_HELPER"), os.Args[1:]))
	case "claude-args":
		// The arguments go to the file that BOT_SESSIONS_ARGS names, and
		// the session's mode variable to that name plus .mode.
		data, _ := json.Marshal(os.Args[1:])
		file := os.Getenv("BOT_SESSIONS_ARGS")
		if err := os.WriteFile(file, data, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := os.WriteFile(file+".mode", []byte(os.Getenv(modeEnv)), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "mark":
		// A settings level's hook: append the level and its env value to
		// the file that BOT_SESSIONS_MARKER names.
		level := os.Args[1]
		f, err := os.OpenFile(os.Getenv("BOT_SESSIONS_MARKER"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Fprintf(f, "%s %s\n", level, os.Getenv("BOT_SESSIONS_LEVEL_"+level))
		f.Close()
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
	case "stdout":
		fmt.Println(strings.Join(os.Args[1:], " "))
	case "stderr":
		fmt.Fprintln(os.Stderr, strings.Join(os.Args[1:], " "))
		os.Exit(1)
	case "lock":
		if _, busy, err := tryLock(os.Args[1]); err != nil || busy {
			fmt.Fprintln(os.Stderr, "lock:", busy, err)
			os.Exit(1)
		}
		fmt.Println("locked")
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

func helperCommand(mode string, args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "BOT_SESSIONS_HELPER="+mode)
	return cmd
}
