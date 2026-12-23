package broker

import (
	"bufio"
	"crypto/rand"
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

// sharedOp is a request to the stand-in shared server in TestSharedBroker.
// run runs a stage to its end, start starts one and reads its first line,
// send writes Line to a started stage and reads its next line, and stop
// ends a started stage.
type sharedOp struct {
	Op, Name, Stage, Line string
	Env                   []string
}

// sharedReply is the stand-in server's answer: a line or a stage's output,
// and the error of a stage that failed.
type sharedReply struct{ Out, Err string }

// invokeLine asks a helper stage in TestSharedBroker to run args below
// itself with env, and to expect want: ok or refused.
type invokeLine struct {
	Want string
	Args []string
	Env  []string
}

// TestSharedBroker runs copies of the test binary as Codex's shared server,
// as two session wrappers whose brokers trust that server, as approval
// helpers that the server starts, and as commands below them. B's wrapper
// starts the server, so a wrapper of another session is an ancestor of A's
// helper and commands.
func TestSharedBroker(t *testing.T) {
	dir := os.Getenv("BOT_SESSIONS_SHARED_DIR")
	stage := func(name string, env ...string) *exec.Cmd {
		return stageCmd(os.Getenv("BOT_SESSIONS_TEST_EXE"), dir, name, env)
	}
	switch os.Getenv("BOT_SESSIONS_SHARED") {
	case "":
		sharedBrokerTest(t)
	case "server":
		started := map[string]*sharedStage{}
		in := bufio.NewScanner(os.Stdin)
		enc := json.NewEncoder(os.Stdout)
		for in.Scan() {
			var op sharedOp
			if err := json.Unmarshal(in.Bytes(), &op); err != nil {
				t.Fatal(err)
			}
			var reply sharedReply
			switch op.Op {
			case "run":
				out, err := stage(op.Stage, op.Env...).CombinedOutput()
				reply.Out = string(out)
				if err != nil {
					reply.Err = err.Error()
				}
			case "start":
				s, err := startStage(stage(op.Stage, op.Env...))
				if err != nil {
					t.Fatal(err)
				}
				started[op.Name] = s
				reply.Out = s.line()
			case "send":
				s := started[op.Name]
				fmt.Fprintln(s.in, op.Line)
				reply.Out = s.line()
			case "stop":
				reply.Out, reply.Err = started[op.Name].stop()
			}
			if err := enc.Encode(reply); err != nil {
				t.Fatal(err)
			}
		}
	case "wrapper":
		// With BOT_SESSIONS_SHARED_SPAWN, the wrapper starts the server, which
		// answers on the wrapper's standard input and output.
		var server int
		var spawned *exec.Cmd
		if path := os.Getenv("BOT_SESSIONS_SHARED_SPAWN"); path != "" {
			spawned = stageCmd(path, dir, "server", nil)
			spawned.Stdin, spawned.Stdout, spawned.Stderr = os.Stdin, os.Stdout, os.Stderr
			if err := spawned.Start(); err != nil {
				t.Fatal(err)
			}
			server = spawned.Process.Pid
		} else if _, err := fmt.Sscan(os.Getenv("BOT_SESSIONS_SHARED_SERVER"), &server); err != nil {
			t.Fatal(err)
		}
		b, err := NewBroker(helped, "build", "", os.Args[0], testCommands)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = b.Close() }()
		if err := b.StartShared(server); err != nil {
			t.Fatal(err)
		}
		fmt.Println(b.Endpoint(), b.Token(), server)
		if spawned != nil {
			if err := spawned.Wait(); err != nil {
				t.Fatal(err)
			}
			return
		}
		// The broker closes before it refuses the second helper, so the
		// answer needs no wait.
		in := bufio.NewScanner(os.Stdin)
		for in.Scan() {
			select {
			case <-b.Broken():
				fmt.Println("broken")
			default:
				fmt.Println("open")
			}
		}
	case "impostor":
		key := "impostor-" + strings.ToLower(rand.Text()[:10])
		l, err := runner.Listen(key)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				var r Request
				if json.NewDecoder(c).Decode(&r) == nil {
					_ = json.NewEncoder(c).Encode(Response{OK: true, Mode: "build", Action: &approval.Action{Dir: r.Dir, Args: r.Args}})
				}
				c.Close()
			}
		}()
		fmt.Println(key)
		_, _ = io.Copy(io.Discard, os.Stdin)
	case "helper":
		c, _, err := Dial(agents, Request{Role: "helper"}, os.Getenv(runner.AgentEnv), false)
		if os.Getenv("BOT_SESSIONS_SHARED_WANT") == "refused" {
			if err != ErrApproval {
				t.Fatalf("helper: %v, want ErrApproval", err)
			}
			return
		}
		if err != nil {
			t.Fatalf("helper: %v", err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Time{})
		var reply Response
		grant := Grant{Actions: []approval.Action{{Dir: dir, Args: []string{"plan", "4"}}, {Dir: dir, Args: []string{"plan", "6"}}}}
		if json.NewEncoder(c).Encode(grant) != nil || json.NewDecoder(c).Decode(&reply) != nil || reply.Ref == "" {
			t.Fatalf("grant: %+v", reply)
		}
		fmt.Println("registered")
		in := bufio.NewScanner(os.Stdin)
		for in.Scan() {
			var l invokeLine
			if err := json.Unmarshal(in.Bytes(), &l); err != nil {
				t.Fatal(err)
			}
			if out, err := stage("invoke", slices.Concat([]string{"BOT_SESSIONS_SHARED_WANT=" + l.Want, "BOT_SESSIONS_SHARED_ARGS=" + strings.Join(l.Args, " ")}, l.Env)...).CombinedOutput(); err != nil {
				fmt.Printf("failed: %q\n", out)
			} else {
				fmt.Println("ok")
			}
		}
	case "invoke":
		args := strings.Fields(os.Getenv("BOT_SESSIONS_SHARED_ARGS"))
		r, live, err := Invoke(agents, dir, args, false, false)
		if os.Getenv("BOT_SESSIONS_SHARED_WANT") == "refused" {
			if err != ErrApproval {
				t.Fatalf("%v: %+v, %v, want ErrApproval", args, r, err)
			}
		} else if err != nil || r.Action == nil || !slices.Equal(r.Action.Args, args) || r.Mode != "build" || !live {
			t.Fatalf("%v: %+v, live %v, %v, want the approved command", args, r, live, err)
		}
	}
}

// sharedStage is a stage that the stand-in server started.
type sharedStage struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

func startStage(cmd *exec.Cmd) (*sharedStage, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &sharedStage{cmd: cmd, in: in, out: bufio.NewReader(out)}, nil
}

func (s *sharedStage) line() string {
	l, _ := s.out.ReadString('\n')
	return strings.TrimSpace(l)
}

func (s *sharedStage) stop() (string, string) {
	s.in.Close()
	rest, _ := io.ReadAll(s.out)
	if err := s.cmd.Wait(); err != nil {
		return string(rest), err.Error()
	}
	return string(rest), ""
}

func sharedBrokerTest(t *testing.T) {
	t.Setenv(runner.AgentEnv, "")
	t.Setenv(runner.SessionTokenEnv, "")
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	data, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	copies := map[string]string{}
	for _, name := range []string{"codex", "bot-sessions"} {
		copies[name] = filepath.Join(t.TempDir(), name+exe)
		if err := os.WriteFile(copies[name], data, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	t.Setenv("BOT_SESSIONS_TEST_EXE", copies["bot-sessions"])
	t.Setenv("BOT_SESSIONS_SHARED_DIR", dir)
	run := func(path, stage string, env ...string) *sharedStage {
		t.Helper()
		s, err := startStage(stageCmd(path, dir, stage, env))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = s.stop() })
		return s
	}
	type session struct {
		wrapper  *sharedStage
		endpoint string
		env      []string
	}
	open := func(env ...string) (session, string) {
		w := run(copies["bot-sessions"], "wrapper", env...)
		fields := strings.Fields(w.line())
		if len(fields) != 3 {
			t.Fatalf("the wrapper didn't start its broker: %q", fields)
		}
		return session{w, fields[0], []string{runner.AgentEnv + "=" + fields[0], runner.SessionTokenEnv + "=" + fields[1]}}, fields[2]
	}
	b, pid := open("BOT_SESSIONS_SHARED_SPAWN=" + copies["codex"])
	a, _ := open("BOT_SESSIONS_SHARED_SERVER=" + pid)
	server := b.wrapper
	enc := json.NewEncoder(server.in)
	ask := func(op sharedOp) sharedReply {
		t.Helper()
		var reply sharedReply
		if err := enc.Encode(op); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(server.line()), &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	invoke := func(want string, args []string, env []string) string {
		line, _ := json.Marshal(invokeLine{Want: want, Args: args, Env: env})
		return string(line)
	}
	plan4, plan6 := []string{"plan", "4"}, []string{"plan", "6"}
	if r := ask(sharedOp{Op: "start", Name: "a", Stage: "helper", Env: a.env}); r.Out != "registered" {
		t.Fatalf("A's helper: %+v", r)
	}
	if r := ask(sharedOp{Op: "start", Name: "b", Stage: "helper", Env: b.env}); r.Out != "registered" {
		t.Fatalf("B's helper: %+v", r)
	}
	if r := ask(sharedOp{Op: "send", Name: "b", Line: invoke("refused", plan4, a.env)}); r.Out != "ok" {
		t.Errorf("A's command below B's helper: %+v", r)
	}
	refused := slices.Concat([]string{"BOT_SESSIONS_SHARED_WANT=refused", "BOT_SESSIONS_SHARED_ARGS=plan 4"}, a.env)
	if r := ask(sharedOp{Op: "run", Stage: "invoke", Env: refused}); r.Err != "" {
		t.Errorf("A's command below the server outside both helpers: %+v", r)
	}
	impostor := run(copies["bot-sessions"], "impostor")
	key := impostor.line()
	if r := ask(sharedOp{Op: "run", Stage: "invoke", Env: slices.Concat(refused, []string{runner.AgentEnv + "=" + key})}); r.Err != "" {
		t.Errorf("a listener at a key other than its own: %+v", r)
	}
	if r := ask(sharedOp{Op: "send", Name: "a", Line: invoke("ok", plan4, nil)}); r.Out != "ok" {
		t.Errorf("A's command below A's helper: %+v", r)
	}
	wrong := []string{"BOT_SESSIONS_SHARED_WANT=refused", runner.AgentEnv + "=" + a.endpoint, runner.SessionTokenEnv + "=wrong"}
	if r := ask(sharedOp{Op: "run", Stage: "helper", Env: wrong}); r.Err != "" {
		t.Errorf("a helper with a wrong token: %+v", r)
	}
	outside := stageCmd(copies["bot-sessions"], dir, "helper", slices.Concat([]string{"BOT_SESSIONS_SHARED_WANT=refused"}, a.env))
	if out, err := outside.CombinedOutput(); err != nil {
		t.Errorf("a helper outside the server: %v, %s", err, out)
	}
	fmt.Fprintln(a.wrapper.in, "broken?")
	if got := a.wrapper.line(); got != "open" {
		t.Fatalf("A's broker %s before a second helper, want open", got)
	}
	second := slices.Concat([]string{"BOT_SESSIONS_SHARED_WANT=refused"}, a.env)
	if r := ask(sharedOp{Op: "run", Stage: "helper", Env: second}); r.Err != "" {
		t.Errorf("a second helper: %+v", r)
	}
	fmt.Fprintln(a.wrapper.in, "broken?")
	if got := a.wrapper.line(); got != "broken" {
		t.Errorf("A's broker %s after a second helper, want broken", got)
	}
	if r := ask(sharedOp{Op: "send", Name: "a", Line: invoke("refused", plan6, nil)}); r.Out != "ok" {
		t.Errorf("A's approved command after a second helper: %+v", r)
	}
}

// stageCmd runs the test binary at path as stage of TestSharedBroker.
func stageCmd(path, dir, stage string, env []string) *exec.Cmd {
	cmd := exec.Command(path, "-test.run", "^TestSharedBroker$")
	cmd.Dir = dir
	cmd.Env = slices.Concat(os.Environ(), []string{"BOT_SESSIONS_SHARED=" + stage}, env)
	return cmd
}
