package broker

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// stub is an agent with a name and helper programs.
type stub struct {
	agent.Agent
	name    string
	helpers []string
}

func (s stub) Name() string             { return s.name }
func (s stub) HelperPrograms() []string { return s.helpers }

var (
	helped = stub{name: "codex", helpers: []string{"codex", "node"}}
	agents = []agent.Agent{stub{name: "claude"}, helped}
	// testCommands lets draft run without a prompt, and asks before the rest.
	testCommands = approval.Commands{"draft": {NoApproval: true}}
)

func TestOneUse(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	b := &Broker{agent: helped, mode: "build", worktree: dir, commands: testCommands, tickets: map[string]*ticket{}}
	a := approval.Action{Dir: dir, Args: []string{"build", "4"}}
	helper := runner.Process{PID: 17, Start: 231}
	peer := runner.Process{PID: 21, Start: 232}
	lineage := []runner.Process{peer, helper}
	invoke := Request{Role: "invoke", Dir: dir, Args: a.Args}
	grant := func() string {
		t.Helper()
		ref := b.register(Grant{Actions: []approval.Action{a}}, helper).Ref
		if ref == "" {
			t.Fatal("missing grant reference")
		}
		return ref
	}
	grant()
	changed, moved := invoke, invoke
	changed.Args = []string{"build", "5"}
	moved.Dir = t.TempDir()
	reused := helper
	reused.Start++
	if b.consume(invoke, []runner.Process{peer}, true).OK || b.consume(invoke, []runner.Process{peer, reused}, true).OK {
		t.Fatal("accepted a command outside the helper's descendants")
	}
	if b.consume(changed, lineage, true).OK || b.consume(moved, lineage, true).OK {
		t.Fatal("accepted changed arguments or another folder")
	}
	if got := b.consume(invoke, lineage, true); got.Action == nil || got.Mode != "build" || got.Worktree != dir || b.consume(invoke, lineage, true).OK {
		t.Fatalf("missing or reusable approval: %+v", got)
	}
	ref := grant()
	b.register(Grant{Ref: ref}, peer)
	if b.tickets[ref] == nil {
		t.Fatal("another process dropped the grant")
	}
	b.register(Grant{Ref: ref}, helper)
	if b.consume(invoke, lineage, true).OK {
		t.Error("accepted a dropped grant")
	}
	b.tickets[grant()].expires = time.Now().Add(-time.Second)
	if b.consume(invoke, lineage, true).OK {
		t.Error("accepted an expired grant")
	}
	if !strings.Contains(ErrApproval.Error(), "run tool of the bot-sessions MCP server") {
		t.Errorf("ErrApproval = %q, want it to name the run tool", ErrApproval)
	}
}

func TestDryRunWithoutTicket(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	b := &Broker{agent: helped, mode: "build", tickets: map[string]*ticket{}}
	peer := []runner.Process{{PID: 21, Start: 232}}
	if got := b.consume(Request{Role: "invoke", Dir: dir, Args: []string{"--dry-run", "42"}}, peer, true); !got.OK || got.Action != nil {
		t.Errorf("dry run = %+v, want OK without an action", got)
	}
	if b.consume(Request{Role: "invoke", Dir: dir, Args: []string{"42"}}, peer, true).OK {
		t.Error("accepted bot-sessions 42 without a ticket")
	}
}

func TestBranchBuildTicket(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	b := &Broker{agent: helped, mode: "build", worktree: dir, commands: testCommands, tickets: map[string]*ticket{}}
	helper := runner.Process{PID: 17, Start: 231}
	lineage := []runner.Process{{PID: 21, Start: 232}, helper}
	draft := Request{Role: "invoke", Dir: dir, Args: []string{"draft", "x"}}
	if got := b.consume(draft, lineage, true); !got.OK || got.Worktree != dir {
		t.Fatalf("the installed bot-sessions running draft in a build session = %+v, want OK with worktree %s", got, dir)
	}
	if b.consume(draft, lineage, false).OK {
		t.Fatal("a branch build ran draft without a ticket")
	}
	plan := Request{Role: "invoke", Dir: dir, Args: []string{"plan", "4"}}
	b.register(Grant{Actions: []approval.Action{{Dir: dir, Args: plan.Args}}}, helper)
	if b.consume(plan, lineage, false).OK {
		t.Fatal("a branch build redeemed a ticket for the installed bot-sessions")
	}
	if got := b.consume(plan, lineage, true); got.Action == nil || got.Mode != "build" {
		t.Fatalf("installed bot-sessions: %+v", got)
	}
}

// copyTest copies the test binary to name in a new folder and returns its
// path.
func copyTest(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestBranchBuild runs copies of the test binary as a branch build of
// bot-sessions under a Claude Code session's broker, which lets each
// command pass. A copy with another name is refused.
func TestBranchBuild(t *testing.T) {
	t.Parallel()
	switch os.Getenv("BOT_SESSIONS_BRANCH_CHILD") {
	case "agent":
		for _, program := range []string{os.Getenv("BOT_SESSIONS_TEST_BRANCH"), os.Getenv("BOT_SESSIONS_TEST_FOO")} {
			cmd := exec.Command(program, "-test.run", "^TestBranchBuild$")
			cmd.Env = append(os.Environ(), "BOT_SESSIONS_BRANCH_CHILD=copy")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v, %s", program, err, out)
			}
		}
		return
	case "copy":
		r, live, err := Invoke(agents, t.TempDir(), []string{"draft", "x"}, false, true)
		if strings.HasPrefix(filepath.Base(os.Args[0]), "bot-sessions") {
			if err != nil || !live || r.Self != os.Getenv("BOT_SESSIONS_TEST_EXE") {
				t.Fatalf("branch build: %+v, live %v, error %v", r, live, err)
			}
		} else if err != ErrApproval {
			t.Fatalf("renamed copy: error %v, want ErrApproval", err)
		}
		return
	}
	b, err := NewBroker(stub{name: "claude"}, "build", "", os.Args[0], testCommands)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	agent := exec.Command(os.Args[0], "-test.run", "^TestBranchBuild$")
	agent.Env = append(os.Environ(), "BOT_SESSIONS_BRANCH_CHILD=agent", "BOT_SESSIONS_TEST_EXE="+os.Args[0],
		"BOT_SESSIONS_TEST_BRANCH="+copyTest(t, "bot-sessions"), "BOT_SESSIONS_TEST_FOO="+copyTest(t, "foo"), runner.AgentEnv+"="+b.Endpoint())
	var output strings.Builder
	agent.Stdout, agent.Stderr = &output, &output
	if err := agent.Start(); err != nil {
		t.Fatal(err)
	}
	if err := b.Start(agent.Process.Pid); err != nil {
		t.Fatal(err)
	}
	if err := agent.Wait(); err != nil {
		t.Fatalf("agent: %v, %s", err, output.String())
	}
}

func TestHelperChain(t *testing.T) {
	t.Parallel()
	chain := func(names ...string) []runner.Process {
		var c []runner.Process
		for i, n := range names {
			c = append(c, runner.Process{PID: i + 1, Name: n})
		}
		return c
	}
	shim := chain("bot-sessions.exe", "codex.exe", "node.exe", "cmd.exe", "bot-sessions.exe")
	direct := chain("bot-sessions.exe", "codex.exe", "bot-sessions.exe")
	shell := chain("bot-sessions.exe", "pwsh.exe", "codex.exe", "bot-sessions.exe")
	nested := chain("bot-sessions.exe", "codex.exe", "pwsh.exe", "codex.exe", "cmd.exe", "bot-sessions.exe")
	if !helperChain(helped, shim, 3) || !helperChain(helped, direct, 1) {
		t.Fatal("refused Codex's approval helper")
	}
	if helperChain(helped, shell, 2) || helperChain(helped, nested, 4) || helperChain(stub{name: "claude"}, chain("bot-sessions.exe", "claude.exe", "bot-sessions.exe"), 1) {
		t.Fatal("accepted a shell descendant or an agent without helper programs")
	}
}

func TestLostWrapper(t *testing.T) {
	t.Setenv(runner.AgentEnv, "missing")
	if _, _, err := Invoke(agents, t.TempDir(), []string{"plan", "4"}, false, false); err != ErrApproval {
		t.Fatalf("lost wrapper: %v", err)
	}
}

func TestStandaloneClaude(t *testing.T) {
	switch stage := os.Getenv("BOT_SESSIONS_STANDALONE"); stage {
	case "child":
		if _, live, err := Invoke(agents, t.TempDir(), []string{"plan", "4"}, false, false); err != nil || live {
			t.Fatalf("standalone Claude: live %v, error %v", live, err)
		}
		if _, _, err := Invoke(agents, t.TempDir(), []string{"issue"}, false, false); err == nil {
			t.Fatal("filed from an unverified draft session")
		}
	case "":
		t.Setenv(runner.AgentEnv, "")
		t.Setenv("BOT_SESSIONS_STANDALONE", os.Args[0])
		program := filepath.Join(t.TempDir(), "claude.exe")
		data, err := os.ReadFile(os.Args[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(program, data, 0700); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(program, "-test.run", "^TestStandaloneClaude$").CombinedOutput(); err != nil {
			t.Fatalf("standalone Claude: %v %s", err, out)
		}
	default:
		t.Setenv("BOT_SESSIONS_STANDALONE", "child")
		if out, err := exec.Command(stage, "-test.run", "^TestStandaloneClaude$").CombinedOutput(); err != nil {
			t.Fatalf("child: %v %s", err, out)
		}
	}
}

// TestStandaloneClaudeCode runs copies of the test binary as Claude Code,
// which approves through the bot-sessions MCP server, in a session that
// lacks the server. Each copy runs the next path in
// BOT_SESSIONS_CODE_CHAIN, and the last one asks the broker.
func TestStandaloneClaudeCode(t *testing.T) {
	code := []agent.Agent{stub{name: "claude", helpers: []string{"claude"}}, helped}
	relay := func(t *testing.T, paths []string) {
		t.Helper()
		cmd := exec.Command(paths[0], "-test.run", "^TestStandaloneClaudeCode$")
		cmd.Env = append(os.Environ(), "BOT_SESSIONS_CODE_CHAIN="+strings.Join(paths[1:], string(os.PathListSeparator)))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", paths[0], err, out)
		}
	}
	if paths := filepath.SplitList(os.Getenv("BOT_SESSIONS_CODE_CHAIN")); len(paths) > 0 {
		relay(t, paths)
		return
	}
	dir := t.TempDir()
	switch os.Getenv("BOT_SESSIONS_CODE") {
	case "free":
		if r, live, err := Invoke(code, dir, []string{"draft", "x"}, false, true); err != nil || live || r.OK {
			t.Fatalf("draft: %+v, live %v, error %v", r, live, err)
		}
		for _, args := range [][]string{{"plan", "4"}, {"issue"}} {
			if _, _, err := Invoke(code, dir, args, false, false); err != ErrApproval {
				t.Fatalf("%v: error %v, want ErrApproval", args, err)
			}
		}
		return
	case "wrapped":
		if _, _, err := Invoke(code, dir, []string{"draft", "x"}, false, true); err != ErrApproval {
			t.Fatalf("draft under a wrapper: error %v, want ErrApproval", err)
		}
		return
	}
	// A bot-sessions process above the test would count as a wrapper.
	if chain, _ := runner.Ancestry(os.Getpid()); slices.ContainsFunc(chain, func(p runner.Process) bool { return p.Program() == "bot-sessions" }) {
		t.Skip("a bot-sessions process runs above the test")
	}
	t.Setenv(runner.AgentEnv, "")
	claude, wrapper := copyTest(t, "claude"), copyTest(t, "bot-sessions")
	for _, c := range []struct {
		name, want string
		paths      []string
	}{
		{"shell", "free", []string{claude, os.Args[0]}},
		{"test --draft", "free", []string{claude, wrapper, os.Args[0]}},
		{"wrapper", "wrapped", []string{wrapper, claude, os.Args[0]}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("BOT_SESSIONS_CODE", c.want)
			relay(t, c.paths)
		})
	}
}

// TestHelperProcess runs copies of the test binary as a session's agent,
// as the approval server that the agent starts, and as the approved
// command that the server runs.
func TestHelperProcess(t *testing.T) {
	stage := func(name string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run", "^TestHelperProcess$")
		cmd.Env = append(os.Environ(), "BOT_SESSIONS_TEST_CHILD="+name)
		return cmd
	}
	switch os.Getenv("BOT_SESSIONS_TEST_CHILD") {
	case "agent":
		helper := stage("helper")
		in, err := helper.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		var output strings.Builder
		helper.Stdout, helper.Stderr = &output, &output
		if err := helper.Start(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile("helper.pid", []byte(fmt.Sprint(helper.Process.Pid)), 0o600); err != nil {
			t.Fatal(err)
		}
		// The test registers the grant, then closes stdin.
		_, _ = io.Copy(io.Discard, os.Stdin)
		in.Close()
		if err := helper.Wait(); err != nil {
			t.Fatalf("helper: %v, %s", err, output.String())
		}
		return
	case "helper":
		_, _ = io.Copy(io.Discard, os.Stdin)
		if out, err := stage("command").CombinedOutput(); err != nil {
			t.Fatalf("command: %v, %s", err, out)
		}
		return
	case "command":
		dir, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"plan", "4"}
		if _, _, err := Invoke(agents, dir, []string{"plan", "5"}, false, false); err != ErrApproval {
			t.Fatalf("another issue: %v, want ErrApproval", err)
		}
		r, live, err := Invoke(agents, dir, args, false, false)
		if err != nil || r.Action == nil || r.Mode != "build" || !live {
			t.Fatalf("approved command: %+v, %v, %v", r, live, err)
		}
		if _, _, err := Invoke(agents, dir, args, false, false); err != ErrApproval {
			t.Fatalf("replayed an invocation: %v", err)
		}
		return
	}
	dir := t.TempDir()
	b, err := NewBroker(helped, "build", "", os.Args[0], testCommands)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	agent := stage("agent")
	agent.Dir = dir
	var output strings.Builder
	agent.Stdout, agent.Stderr = &output, &output
	in, err := agent.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Start(); err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if err := b.Start(agent.Process.Pid); err != nil {
		t.Fatal(err)
	}
	var pid int
	for deadline := time.Now().Add(30 * time.Second); pid == 0; time.Sleep(50 * time.Millisecond) {
		data, _ := os.ReadFile(filepath.Join(dir, "helper.pid"))
		if _, err := fmt.Sscan(string(data), &pid); err != nil && time.Now().After(deadline) {
			t.Fatalf("the agent didn't start its helper: %s", output.String())
		}
	}
	chain, err := runner.Ancestry(pid)
	// On Windows the chain ends with an error at a parent that has exited.
	if len(chain) == 0 {
		t.Fatalf("helper ancestry: %v, %v", chain, err)
	}
	b.mu.Lock()
	b.register(Grant{Actions: []approval.Action{{Dir: dir, Args: []string{"plan", "4"}}}}, chain[0])
	b.mu.Unlock()
	in.Close()
	if err := agent.Wait(); err != nil {
		t.Fatalf("agent: %v, %s", err, output.String())
	}
}

// TestDirectBroker runs copies of the test binary as Codex and as
// bot-sessions in a Codex session that bot-sessions didn't open. The Codex
// copy starts the bot-sessions copy as its approval server, which runs the
// direct broker.
func TestDirectBroker(t *testing.T) {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	run := func(stage string, args ...string) *exec.Cmd {
		cmd := exec.Command(os.Getenv("BOT_SESSIONS_TEST_EXE"), append([]string{"-test.run", "^TestDirectBroker$"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "BOT_SESSIONS_DIRECT="+stage)
		return cmd
	}
	switch os.Getenv("BOT_SESSIONS_DIRECT") {
	case "":
		t.Setenv(runner.AgentEnv, "")
		exe := ""
		if runtime.GOOS == "windows" {
			exe = ".exe"
		}
		data, err := os.ReadFile(os.Args[0])
		if err != nil {
			t.Fatal(err)
		}
		copies := map[string]string{}
		for _, name := range []string{"codex", "bot-sessions", "impostor"} {
			copies[name] = filepath.Join(t.TempDir(), name+exe)
			if name == "impostor" {
				copies[name] = filepath.Join(t.TempDir(), "bot-sessions"+exe)
			}
			if err := os.WriteFile(copies[name], data, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		codex := exec.Command(copies["codex"], "-test.run", "^TestDirectBroker$")
		codex.Dir = t.TempDir()
		codex.Env = append(os.Environ(), "BOT_SESSIONS_DIRECT=codex", "BOT_SESSIONS_TEST_EXE="+copies["bot-sessions"], "BOT_SESSIONS_TEST_IMPOSTOR="+copies["impostor"])
		if out, err := codex.CombinedOutput(); err != nil {
			t.Fatalf("codex: %v, %s", err, out)
		}
	case "codex":
		probe := func(name string) {
			t.Helper()
			if out, err := run("probe").CombinedOutput(); err != nil {
				t.Fatalf("%s: %v, %s", name, err, out)
			}
		}
		probe("without a broker")
		// One impostor runs the command's file under another parent. The
		// other runs another file named bot-sessions that Codex started.
		launch := run("launch")
		other := run("impostor")
		other.Path = os.Getenv("BOT_SESSIONS_TEST_IMPOSTOR")
		for name, impostor := range map[string]*exec.Cmd{"another parent": launch, "another file": other} {
			_ = os.Remove("ready")
			var output strings.Builder
			impostor.Stdout, impostor.Stderr = &output, &output
			if err := impostor.Start(); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
				if _, err := os.Stat("ready"); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s: the impostor didn't listen: %s", name, output.String())
				}
			}
			probe(name)
			if err := impostor.Wait(); err != nil {
				t.Fatalf("%s: %v, %s", name, err, output.String())
			}
		}
		server := run("server")
		in, err := server.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := server.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := server.Start(); err != nil {
			t.Fatal(err)
		}
		r := bufio.NewReader(out)
		line, _ := r.ReadString('\n')
		// A process outside the server's descendants can't use its grant.
		probe("outside the server")
		in.Close()
		rest, _ := io.ReadAll(r)
		if err := server.Wait(); strings.TrimSpace(line) != "granted" || err != nil {
			t.Fatalf("server: %q, %v, %s", line, err, rest)
		}
	case "launch":
		if out, err := run("impostor").CombinedOutput(); err != nil {
			t.Fatalf("impostor: %v, %s", err, out)
		}
	case "impostor":
		chain, err := runner.Ancestry(os.Getpid())
		i := slices.IndexFunc(chain, func(p runner.Process) bool { return p.Program() == "codex" })
		// On Windows the chain ends with an error at a parent that has exited.
		if i < 0 {
			t.Fatalf("ancestry: %v, %v", chain, err)
		}
		l, err := runner.Listen(DirectKey(chain[i]))
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		time.AfterFunc(time.Minute, func() { l.Close() })
		if err := os.WriteFile("ready", nil, 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		var r Request
		if json.NewDecoder(c).Decode(&r) == nil {
			_ = json.NewEncoder(c).Encode(Response{OK: true, Action: &approval.Action{Args: r.Args}})
		}
	case "probe":
		if _, _, err := Invoke(agents, dir, []string{"plan", "4"}, false, false); err != ErrApproval {
			t.Fatalf("plan 4: %v, want ErrApproval", err)
		}
	case "server":
		b, err := NewDirect(helped, os.Getenv("BOT_SESSIONS_TEST_EXE"), testCommands)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = b.Close() }()
		if _, err := b.Authorize(Grant{Actions: []approval.Action{{Dir: dir, Args: []string{"plan", "4"}}, {Dir: dir, Args: []string{"issue"}}}}); err != nil {
			t.Fatal(err)
		}
		fmt.Println("granted")
		_, _ = io.Copy(io.Discard, os.Stdin)
		if out, err := run("inner").CombinedOutput(); err != nil {
			t.Fatalf("inner: %v, %s", err, out)
		}
	case "inner":
		for _, c := range []struct {
			dir  string
			args []string
		}{{dir, []string{"plan", "5"}}, {t.TempDir(), []string{"plan", "4"}}, {dir, []string{"build", "9"}}} {
			if _, _, err := Invoke(agents, c.dir, c.args, false, false); err != ErrApproval {
				t.Errorf("%v in %s: %v, want ErrApproval", c.args, c.dir, err)
			}
		}
		// The broker refuses session, so it stays refused when the caller
		// counts it as unprotected.
		if _, _, err := Invoke(agents, dir, []string{"session", "x"}, false, true); err != ErrApproval {
			t.Errorf("session: %v, want ErrApproval", err)
		}
		r, live, err := Invoke(agents, dir, []string{"plan", "4"}, false, false)
		if err != nil || r.Action == nil || r.Mode != "" || !live {
			t.Fatalf("approved command: %+v, live %v, error %v", r, live, err)
		}
		if _, _, err := Invoke(agents, dir, []string{"plan", "4"}, false, false); err != ErrApproval {
			t.Fatalf("second invoke: %v, want ErrApproval", err)
		}
		r, live, err = Invoke(agents, dir, []string{"issue"}, false, false)
		if err != nil || !live || r.Mode != "" || session.DenyIssueCreate(r.Mode) == "" {
			t.Fatalf("issue: %+v, live %v, error %v", r, live, err)
		}
	}
}
