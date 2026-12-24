package main

import (
	"bufio"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/gittest"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/spf13/cobra"
)

// TestMain lets tests run the test binary as a helper process, chosen by
// BOT_SESSIONS_HELPER. The tests unset a developer's own gh.TokenEnv and
// GH_REPO, and run git without the developer's Git configuration, so none
// can change them.
func TestMain(m *testing.M) {
	if strings.HasPrefix(filepath.Base(os.Args[0]), "codex") {
		logCodexArgs(os.Args[1:])
	}
	if slices.Contains(os.Args[1:], "app-server") && slices.Contains(os.Args[1:], "stdio://") {
		fakeCodexConfig(os.Args[1:])
		os.Exit(0)
	}
	if len(os.Args) > 1 && os.Args[1] == "sandbox" {
		os.Exit(fakeCodexSandbox(os.Args[2:]))
	}
	if slices.Equal(os.Args[1:], []string{"remote-control", "start"}) {
		os.Exit(fakeRemoteControl())
	}
	if slices.Equal(os.Args[1:], []string{"app-server", "proxy"}) {
		os.Exit(fakeCodexProxy())
	}
	if strings.HasPrefix(filepath.Base(os.Args[0]), paneProgram) {
		os.Exit(runPane())
	}
	switch os.Getenv("BOT_SESSIONS_HELPER") {
	case "":
		os.Unsetenv(gh.TokenEnv)
		os.Unsetenv("GH_REPO")
		os.Exit(gittest.Run(func() int { return runWithFixtures(m) }))
	case "report-pid":
		if err := os.WriteFile(os.Getenv("BOT_SESSIONS_ARGS"), []byte(fmt.Sprint(os.Getpid())), 0o644); err != nil {
			os.Exit(1)
		}
		time.Sleep(time.Minute)
		if err := os.Remove(os.Getenv("BOT_SESSIONS_ARGS")); err != nil {
			os.Exit(1)
		}
	case "sleep":
		time.Sleep(time.Minute)
	case "codex-server":
		for _, delay := range os.Args[4:] {
			child := helperCommand("thread-helper", os.Args[3], delay)
			child.Path, child.Dir = os.Args[1], os.Args[2]
			if delay == "stay" {
				child.Env = append(child.Env, worktreeEnv+"="+child.Dir)
			}
			if err := child.Start(); err != nil {
				panic(err)
			}
			fmt.Println(child.Process.Pid)
		}
		time.Sleep(time.Minute)
	case "thread-helper":
		var wrapper int
		if _, err := fmt.Sscan(os.Args[1], &wrapper); err != nil {
			panic(err)
		}
		if os.Args[2] == "stay" {
			time.Sleep(time.Minute)
		} else {
			_ = runner.WaitDead(wrapper, time.Time{}, time.Minute)
			delay, _ := time.ParseDuration(os.Args[2])
			time.Sleep(delay)
		}
	case "spawn":
		// Start a sleep helper, print its PID and exit, so the helper's
		// parent has ended, as a Git Bash command's parent has.
		child := helperCommand("sleep")
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(child.Process.Pid)
	case "wrapper":
		// The helper's arguments are a session wrapper's. It starts a
		// sleep helper, as Claude Code, in the folder that
		// BOT_SESSIONS_HELPER_DIR names, prints its PID and sleeps.
		child := helperCommand("sleep")
		child.Dir = os.Getenv("BOT_SESSIONS_HELPER_DIR")
		child.Env = append(child.Env, worktreeEnv+"="+child.Dir)
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(child.Process.Pid)
		time.Sleep(time.Minute)
	case "main":
		// The test binary runs as bot-sessions, and as a Claude Code that
		// sleeps when its first argument is sleep. A session puts
		// --mcp-config <json>, --settings <json> and, for an issue's
		// session, --session-id <id> before the arguments
		// it passes on. A check for sleep anywhere would match the
		// wrapper's own arguments.
		args := os.Args[1:]
		if len(args) > 2 && args[0] == "--mcp-config" {
			args = args[2:]
		}
		if len(args) > 2 && args[0] == "--settings" {
			args = args[2:]
		}
		if len(args) > 2 && args[0] == "--session-id" {
			args = args[2:]
		}
		if len(args) > 0 && args[0] == "sleep" {
			time.Sleep(time.Minute)
			os.Exit(0)
		}
		os.Exit(runMain())
	case "shell":
		os.Exit(relayShell(filepath.SplitList(os.Getenv("BOT_SESSIONS_RELAY")), os.Args[1:]))
	case "claude-copy", "claude-closing", "claude-dirty":
		os.Exit(fakeClaude(os.Getenv("BOT_SESSIONS_HELPER"), os.Args[1:]))
	case "claude-handoff":
		// The wrapper runs Claude Code with --mcp-config first. Any other
		// call runs bot-sessions, such as the next command.
		if len(os.Args) < 2 || os.Args[1] != "--mcp-config" {
			// fail-next stands in for a next command that warns, then
			// fails before its tab opens.
			if slices.Contains(os.Args, "fail-next") {
				fmt.Fprintln(os.Stderr, "bot-sessions session: a warning")
				fmt.Fprintln(os.Stderr, "bot-sessions review: the terminal refused the tab")
				os.Exit(1)
			}
			os.Exit(runMain())
		}
		os.Exit(fakeHandOff())
	case "codex-handoff":
		// The wrapper runs the stand-in named codex. Any other call runs
		// bot-sessions, such as the next command.
		if !strings.HasPrefix(filepath.Base(os.Args[0]), "codex") {
			os.Exit(runMain())
		}
		os.Exit(fakeHandOff())
	case "claude-draft-handoff":
		// The wrapper runs Claude Code with --mcp-config first and
		// --settings next. Any other call runs bot-sessions. plan writes its arguments to the file
		// that BOT_SESSIONS_CALLS names, and every other command runs.
		if len(os.Args) < 5 || os.Args[1] != "--mcp-config" || os.Args[3] != "--settings" {
			if slices.Contains(os.Args, "plan") {
				data, _ := json.Marshal(os.Args[1:])
				if err := os.WriteFile(os.Getenv("BOT_SESSIONS_CALLS"), data, 0o644); err != nil {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
				os.Exit(0)
			}
			os.Exit(runMain())
		}
		os.Exit(fakeDraftHandOff(os.Args[4]))
	case "codex-args", "claude-args":
		if os.Getenv(runner.AgentEnv) != "" {
			wd, err := os.Getwd()
			if err != nil || os.WriteFile(os.Getenv("BOT_SESSIONS_ARGS")+".cwd", []byte(wd), 0o644) != nil {
				os.Exit(1)
			}
			e, _ := newEnv()
			if _, err := waitRecorded(e, wd); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
		// The arguments go to the file that BOT_SESSIONS_ARGS names, and
		// the session's mode variable to that name plus .mode, its
		// worktree variable to that name plus .worktree, its gh tokens
		// to that name plus .tokens, and its TEMP and TMP to that name
		// plus .temp.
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
		if err := os.WriteFile(file+".program", []byte(os.Getenv(runner.ProgramEnv)), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := os.WriteFile(file+".worktree", []byte(os.Getenv(worktreeEnv)), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := os.WriteFile(file+".temp", []byte(tempVars()), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		ghVars := os.Getenv(gh.GHPathEnv) + "\n" + os.Getenv("PATH")
		if err := os.WriteFile(file+".gh", []byte(ghVars), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		tokens := "GH_TOKEN=" + os.Getenv("GH_TOKEN") + " GH_ENTERPRISE_TOKEN=" + os.Getenv("GH_ENTERPRISE_TOKEN")
		if err := os.WriteFile(file+".tokens", []byte(tokens), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if os.Getenv("BOT_SESSIONS_SECOND_HELPER") != "" {
			os.Exit(fakeSecondHelper(file))
		}
	case "second-helper":
		// Two approval helpers register with the session's broker. The
		// first stays connected until the process exits.
		first, _, err := broker.Dial(agentList(claude.Claude{}), broker.Request{Role: "helper"}, os.Getenv(runner.AgentEnv), false)
		if err != nil {
			fmt.Fprintln(os.Stderr, "first helper:", err)
			os.Exit(1)
		}
		defer first.Close()
		if _, _, err := broker.Dial(agentList(claude.Claude{}), broker.Request{Role: "helper"}, os.Getenv(runner.AgentEnv), false); err != broker.ErrApproval {
			fmt.Fprintln(os.Stderr, "second helper:", err)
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
	case "console":
		fmt.Println(consoleState())
	case "console-child":
		child := helperCommand("console")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Run(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "issue-stdin":
		body, err := io.ReadAll(os.Stdin)
		if err != nil || string(body) != os.Args[1] {
			os.Exit(1)
		}
		fmt.Println("https://github.com/o/r/issues/3")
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

// relayShell runs the first copy of the test binary in paths with args,
// and that copy runs the next one, as Claude Code runs a command from its
// shell and bot-sessions test --draft runs bot-sessions draft. The last
// copy runs bot-sessions' approval check of args, without the command.
func relayShell(paths, args []string) int {
	if len(paths) > 0 {
		cmd := exec.Command(paths[0], args...)
		cmd.Env = append(os.Environ(), "BOT_SESSIONS_RELAY="+strings.Join(paths[1:], string(os.PathListSeparator)))
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	dir, err := os.Getwd()
	if err == nil {
		e := newEnvIn(dir, strings.NewReader(""))
		e.runArgs = args
		var cmd *cobra.Command
		var rest []string
		if cmd, rest, err = newRootCmd(e, io.Discard, io.Discard).Find(args); err == nil {
			if err = cmd.ParseFlags(rest); err == nil {
				err = e.checkApproval(cmd)
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// runWithFixtures runs the tests with the fixtures built once in a temporary folder.
func runWithFixtures(m *testing.M) int {
	dir, err := os.MkdirTemp("", "bot-sessions-fixtures-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(dir)
	if err := buildFixtures(dir); err != nil {
		fmt.Fprintln(os.Stderr, "build fixtures:", err)
		return 1
	}
	return m.Run()
}

// runMain runs bot-sessions in a helper process, as main does.
func runMain() int {
	e, err := newEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	// The test that runs this process keeps its multiplexer sessions in the
	// same file.
	fake := newFakeRunner(e)
	e.newRunner = func(*env) runner.Runner { return fake }
	return e.run(os.Args[1:], os.Stdout, os.Stderr)
}

// paneProgram names the copy of the test binary that a real multiplexer
// session runs. The session's environment comes from the multiplexer's
// server, so the program's name chooses its helper instead of
// BOT_SESSIONS_HELPER.
const paneProgram = "bot-sessions-pane"

// paneEnvFile holds the environment of a paneProgram copy, in the copy's
// folder.
const paneEnvFile = "pane-env.json"

// runPane runs bot-sessions with the real runner and the test's stubs, in
// the environment that paneEnvFile holds. With --mcp-config first, it
// stands in for a Claude Code that exits at once.
func runPane() int {
	if len(os.Args) > 1 && os.Args[1] == "--mcp-config" {
		return 0
	}
	dir := filepath.Dir(os.Args[0])
	var environ []string
	data, err := os.ReadFile(filepath.Join(dir, paneEnvFile))
	if err == nil {
		err = json.Unmarshal(data, &environ)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	os.Clearenv()
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			os.Setenv(k, v)
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	e := stubbedEnv(wd, filepath.Join(dir, "copy"))
	return e.run(os.Args[1:], os.Stdout, os.Stderr)
}

// copyTestBinary copies the test binary to name in a new folder and returns
// its path.
func copyTestBinary(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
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
	cmd := helperCommand(mode)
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

// sleeper is a sleeping helper process and a start time taken after it
// started, which a test records as a session's Started.
type sleeper struct {
	pid     int
	started time.Time
}

func startSleeper(t *testing.T) sleeper {
	t.Helper()
	pid, _ := startHelper(t, "sleep")
	return sleeper{pid, time.Now()}
}

// running ignores a later process that Windows gives the same PID.
func (s sleeper) running() bool {
	return runner.Alive(s.pid, s.started)
}

// tempVars is the process's TEMP and TMP, as one line.
func tempVars() string {
	return "TEMP=" + os.Getenv("TEMP") + " TMP=" + os.Getenv("TMP")
}

// fakeCodexSandbox writes its TEMP and TMP to the file that
// BOT_SESSIONS_ARGS names plus .probe-temp. It runs the command after --
// when the permissions profile that -P names makes a folder in the command
// writable, and refuses it otherwise, as Codex's sandbox does.
// :danger-full-access runs every command. With BOT_SESSIONS_HOOK_FAILURE set
// to provisioning, it fails as Codex does when its Windows sandbox runtime
// is unavailable.
func fakeCodexSandbox(args []string) int {
	i := slices.Index(args, "--")
	p := slices.Index(args, "-P")
	if i < 0 || p < 0 || p+1 >= i {
		fmt.Fprintln(os.Stderr, "usage: codex sandbox -P <profile> -- <command>")
		return 2
	}
	profile, command := args[p+1], args[i+1:]
	if file := os.Getenv("BOT_SESSIONS_ARGS"); file != "" {
		if err := os.WriteFile(file+".probe-temp", []byte(tempVars()), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	allowed := profile == ":danger-full-access" && os.Getenv("BOT_SESSIONS_HOOK_FAILURE") != "denied"
	for _, arg := range args[:i] {
		table, ok := strings.CutPrefix(arg, "permissions."+profile+".filesystem=")
		if !ok {
			continue
		}
		var entries map[string]string
		_ = json.Unmarshal([]byte(strings.ReplaceAll(table, `"="`, `":"`)), &entries)
		for folder, access := range entries {
			if access == "write" && strings.Contains(strings.Join(command, " "), folder) && os.Getenv("BOT_SESSIONS_HOOK_FAILURE") != "denied" {
				allowed = true
			}
		}
	}
	if os.Getenv("BOT_SESSIONS_HOOK_FAILURE") == "orphan" {
		// Leave a child in the working folder, as Codex's Windows sandbox
		// setup helper does when the sandbox fails.
		child := helperCommand("sleep")
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if err := os.WriteFile(os.Getenv("BOT_SESSIONS_ORPHAN"), []byte(fmt.Sprint(child.Process.Pid)), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		allowed = false
	}
	if os.Getenv("BOT_SESSIONS_HOOK_FAILURE") == "provisioning" {
		fmt.Fprintln(os.Stderr, "windows sandbox failed: app runtime provisioning service is unavailable; refusing helper fallback")
		return 1
	}
	if !allowed {
		fmt.Fprintln(os.Stderr, "Access is denied.")
		return 1
	}
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// fakeSecondHelper runs, below the stand-in TUI, a process that registers
// two approval helpers with the session's broker, with the token from the
// session's thread settings, which the file that file names plus .rpc
// holds. Then it waits for the wrapper to end the TUI. A failure goes to
// that name plus .helper.
func fakeSecondHelper(file string) int {
	fail := func(err error) int {
		_ = os.WriteFile(file+".helper", []byte(err.Error()), 0o644)
		return 1
	}
	data, err := os.ReadFile(file + ".rpc")
	if err != nil {
		return fail(err)
	}
	token := ""
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var call struct {
			Method string
			Params struct {
				Config struct {
					MCPServers map[string]struct{ Env map[string]string } `json:"mcp_servers"`
				}
			}
		}
		if json.Unmarshal([]byte(line), &call) != nil || call.Method != "thread/start" {
			continue
		}
		for _, server := range call.Params.Config.MCPServers {
			if t := server.Env[runner.SessionTokenEnv]; t != "" {
				token = t
			}
		}
	}
	if token == "" {
		return fail(errors.New("thread/start lacks the session token"))
	}
	helper := exec.Command(os.Getenv("BOT_SESSIONS_TEST_BINARY"))
	helper.Env = append(os.Environ(), "BOT_SESSIONS_HELPER=second-helper", runner.SessionTokenEnv+"="+token)
	if out, err := helper.CombinedOutput(); err != nil {
		return fail(fmt.Errorf("%v: %s", err, out))
	}
	time.Sleep(time.Minute)
	return 0
}

// fakeRemoteControl writes the record of Codex's background server, which
// names the test process, into CODEX_HOME.
func fakeRemoteControl() int {
	folder := filepath.Join(os.Getenv("CODEX_HOME"), "app-server-daemon")
	record := fmt.Sprintf(`{"pid":%d,"processStartTime":"1"}`, os.Getppid())
	if err := os.MkdirAll(folder, 0o755); err != nil || os.WriteFile(filepath.Join(folder, "daemon.pid"), []byte(record), 0o644) != nil {
		fmt.Fprintln(os.Stderr, "can't write the server's record")
		return 1
	}
	fmt.Println("remote control is on")
	return 0
}

// fakeCodexProxy answers the calls that a session sends through codex
// app-server proxy, which relays a WebSocket, and appends each call to the
// file that BOT_SESSIONS_ARGS names plus .rpc. With
// BOT_SESSIONS_HOOK_FAILURE set to thread, thread/start fails.
func fakeCodexProxy() int {
	in := bufio.NewReader(os.Stdin)
	req, err := http.ReadRequest(in)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	sum := sha1.Sum([]byte(req.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	fmt.Printf("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(sum[:]))
	for {
		message, err := readClientFrame(in)
		if err != nil {
			return 0
		}
		if file := os.Getenv("BOT_SESSIONS_ARGS"); file != "" {
			f, err := os.OpenFile(file+".rpc", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			if err == nil {
				_, err = f.Write(append(message, '\n'))
				f.Close()
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
		}
		var call struct {
			ID     *int
			Method string
		}
		if err := json.Unmarshal(message, &call); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if call.ID == nil {
			continue
		}
		reply := map[string]any{"id": *call.ID, "result": map[string]any{}}
		switch call.Method {
		case "thread/start":
			if os.Getenv("BOT_SESSIONS_HOOK_FAILURE") == "thread" {
				reply = map[string]any{"id": *call.ID, "error": map[string]any{"code": -32600, "message": "the thread can't start"}}
			} else {
				reply["result"] = map[string]any{"thread": map[string]string{"id": "thread-1"}}
			}
		case "turn/start":
			reply["result"] = map[string]any{"turn": map[string]string{"id": "turn-1"}}
		case "thread/resume":
			var resume struct{ Params struct{ ThreadID string } }
			_ = json.Unmarshal(message, &resume)
			reply["result"] = map[string]any{"thread": map[string]string{"id": resume.Params.ThreadID}}
		}
		data, _ := json.Marshal(reply)
		// A server sends each message unmasked, with a 16-bit length.
		frame := append([]byte{0x81, 126, byte(len(data) >> 8), byte(len(data))}, data...)
		if _, err := os.Stdout.Write(frame); err != nil {
			return 1
		}
	}
}

// readClientFrame reads one masked frame that a WebSocket client sends.
func readClientFrame(r *bufio.Reader) ([]byte, error) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(r, head); err != nil {
		return nil, err
	}
	n := int(head[1] & 0x7f)
	switch n {
	case 126:
		ext := make([]byte, 2)
		if _, err := io.ReadFull(r, ext); err != nil {
			return nil, err
		}
		n = int(ext[0])<<8 | int(ext[1])
	case 127:
		ext := make([]byte, 8)
		if _, err := io.ReadFull(r, ext); err != nil {
			return nil, err
		}
		n = int(ext[4])<<24 | int(ext[5])<<16 | int(ext[6])<<8 | int(ext[7])
	}
	mask := make([]byte, 4)
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, mask); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return payload, nil
}

// The stand-in exposes the effective definitions through the same two
// read-only requests as Codex. It never runs a model or a hook. Its user
// layer holds BOT_SESSIONS_FAKE_CODEX_USER, as JSON, and by default trusts
// the folder that config/read names and sets windows.sandbox.
func fakeCodexConfig(args []string) {
	// Codex's app server refuses a profile option.
	if slices.Contains(args, "-p") {
		fmt.Fprintln(os.Stderr, "error: unexpected argument '-p' found")
		os.Exit(2)
	}
	var hooks []map[string]any
	var defaultPermissions any
	flagLayer := map[string]any{}
	permissions := map[string]map[string]any{}
	var name string
	servers := map[string]any{}
	trust := "untrusted"
	if strings.Contains(strings.Join(args, " "), "trusted_hash=") {
		trust = "trusted"
	}
	problem := os.Getenv("BOT_SESSIONS_HOOK_FAILURE")
	switch problem {
	case "trust":
		trust = "untrusted"
	case "permissions":
		// Managed settings replace the session's default_permissions.
		defaultPermissions = ":read-only"
	}
	for _, arg := range args {
		key, definition, _ := strings.Cut(arg, "=")
		if key == "sandbox_mode" {
			flagLayer[key] = json.RawMessage(definition)
		}
		if key == "default_permissions" && problem != "permissions" {
			defaultPermissions = json.RawMessage(definition)
		}
		if profile, field, ok := strings.Cut(strings.TrimPrefix(key, "permissions."), "."); ok && strings.HasPrefix(key, "permissions.") {
			if permissions[profile] == nil {
				permissions[profile] = map[string]any{}
			}
			// The fake reads a filesystem table of quoted folders as JSON.
			permissions[profile][field] = json.RawMessage(strings.ReplaceAll(definition, `"="`, `":"`))
		}
		if strings.HasPrefix(key, "mcp_servers.") {
			name = strings.TrimPrefix(key, "mcp_servers.")
			program, rest, _ := strings.Cut(strings.TrimPrefix(definition, "{command="), ",args=")
			raw, _, _ := strings.Cut(rest, ",enabled=")
			server := map[string]any{"command": json.RawMessage(program), "args": json.RawMessage(raw), "enabled": true, "required": problem != "optional"}
			if strings.Contains(definition, `default_tools_approval_mode="approve"`) && problem != "prompting" {
				server["default_tools_approval_mode"] = "approve"
			}
			servers[name] = server
		}
		if !strings.HasPrefix(key, "hooks.") || key == "hooks.state" {
			continue
		}
		hooks = append(hooks, fakeCodexHooks(strings.TrimPrefix(key, "hooks."), definition, trust)...)
	}
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	for {
		var req struct {
			ID     int
			Method string
			Params struct{ Cwd string }
		}
		if in.Decode(&req) != nil {
			return
		}
		result := map[string]any{}
		switch req.Method {
		case "initialized":
			continue
		case "config/read":
			result["config"] = map[string]any{"mcp_servers": servers, "default_permissions": defaultPermissions, "permissions": permissions}
			user := map[string]any{"projects": map[string]any{req.Params.Cwd: map[string]string{"trust_level": "trusted"}}, "windows": map[string]string{"sandbox": "elevated"}}
			if v := os.Getenv("BOT_SESSIONS_FAKE_CODEX_USER"); v != "" {
				user = nil
				if err := json.Unmarshal([]byte(v), &user); err != nil {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
			}
			result["layers"] = []any{
				map[string]any{"name": map[string]string{"type": "sessionFlags"}, "config": flagLayer},
				map[string]any{"name": map[string]string{"type": "user", "file": filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")}, "config": user},
			}
		case "hooks/list":
			result["data"] = []any{map[string]any{"hooks": hooks}}
		}
		if out.Encode(map[string]any{"id": req.ID, "result": result}) != nil {
			return
		}
	}
}

// fakeCodexHooks lists the handlers that the session flag hooks.<event>
// defines, with keys and hashes as long as Codex's own.
func fakeCodexHooks(event, definition, trust string) []map[string]any {
	var parsed struct {
		V []struct {
			Matcher *string
			Hooks   []map[string]any
		}
	}
	if _, err := toml.Decode("v = "+definition, &parsed); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	const source = `C:\<session-flags>\config.toml`
	snake := regexp.MustCompile(`([a-z])([A-Z])`).ReplaceAllString(event, "${1}_${2}")
	var hooks []map[string]any
	for g, group := range parsed.V {
		for i, handler := range group.Hooks {
			h := map[string]any{"eventName": strings.ToLower(event[:1]) + event[1:], "key": fmt.Sprintf("%s:%s:%d:%d", source, strings.ToLower(snake), g, i), "source": "sessionFlags", "sourcePath": source,
				"currentHash": fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(fmt.Sprint(event, g, i, handler)))), "trustStatus": trust, "enabled": true}
			if group.Matcher != nil {
				h["matcher"] = *group.Matcher
			}
			switch handler["type"] {
			case "mcp_tool":
				h["handlerType"], h["server"], h["tool"], h["statusMessage"] = "mcpTool", handler["server"], handler["tool"], handler["statusMessage"]
			case "command":
				h["handlerType"], h["command"] = "command", handler["command"]
			}
			if limit, ok := handler["additionalContextLimit"]; ok {
				h["additionalContextLimit"] = limit
			}
			hooks = append(hooks, h)
		}
	}
	return hooks
}

// logCodexArgs appends args to the file that BOT_SESSIONS_CODEX_LOG names,
// one JSON list per line.
func logCodexArgs(args []string) {
	file := os.Getenv("BOT_SESSIONS_CODEX_LOG")
	if file == "" {
		return
	}
	data, _ := json.Marshal(args)
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		_, err = f.Write(append(data, '\n'))
		f.Close()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
