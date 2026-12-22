package broker

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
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
	b := &Broker{agent: helped, shell: "bash", mode: "build", commands: testCommands, tickets: map[string]*ticket{}}
	call := Call{Session: "s", Turn: "t", Event: "PreToolUse", ID: "one", Cwd: dir, Command: "bot-sessions build 4", Shell: "bash"}
	a := approval.Action{Dir: dir, Args: []string{"build", "4"}}
	issue := func() Request {
		run := b.register(Grant{call, []approval.Action{a}})
		_, key, ok := strings.Cut(run.Run, " approval run ")
		if !ok || key == "" {
			t.Fatal("missing runner reference")
		}
		return Request{Role: "run", Dir: dir, Ref: key}
	}
	parent := runner.Process{PID: 17, Start: 231}
	peer := runner.Process{PID: 21, Start: 232}
	invoke := Request{Role: "invoke", Dir: dir, Args: a.Args}
	r := issue()
	if b.consume(invoke, []runner.Process{peer}, true).OK || b.consume(Request{Role: "run", Dir: t.TempDir(), Ref: r.Ref}, []runner.Process{parent}, true).OK {
		t.Fatal("accepted a skipped hook or a different worktree")
	}
	if got := b.consume(r, []runner.Process{parent}, true); got.Call != call || b.consume(r, []runner.Process{parent}, true).OK {
		t.Fatalf("wrong or reusable call: %+v", got)
	}
	changed := invoke
	changed.Args = []string{"build", "5"}
	lineage := []runner.Process{peer, parent}
	reused := parent
	reused.Start++
	if b.consume(changed, lineage, true).OK || b.consume(invoke, []runner.Process{peer, reused}, true).OK {
		t.Fatal("accepted changed arguments or a reused process ID")
	}
	if got := b.consume(invoke, lineage, true); got.Action == nil || got.Mode != "build" || b.consume(invoke, lineage, true).OK {
		t.Fatalf("missing or reusable approval: %+v", got)
	}
	for _, event := range []string{"Interrupt", "PostToolUse", "Stop", "timeout"} {
		r := issue()
		if event == "timeout" {
			b.tickets[r.Ref].expires = time.Now().Add(-time.Second)
		} else {
			end := call
			end.Event = event
			b.register(Grant{Call: end})
		}
		if b.consume(r, []runner.Process{parent}, true).OK {
			t.Errorf("accepted after %s", event)
		}
	}
}

func TestDryRunWithoutTicket(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	b := &Broker{agent: helped, shell: "bash", mode: "build", tickets: map[string]*ticket{}}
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
	branch := filepath.Join(t.TempDir(), "bot-sessions.exe")
	other := filepath.Join(t.TempDir(), "bot-sessions.exe")
	for _, p := range []string{branch, other} {
		if err := os.WriteFile(p, []byte(p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	b := &Broker{agent: helped, shell: "bash", mode: "build", commands: testCommands, tickets: map[string]*ticket{}}
	call := Call{Session: "s", Turn: "t", Event: "PreToolUse", ID: "one", Cwd: dir, Command: "x", Shell: "bash"}
	parent := runner.Process{PID: 17, Start: 231}
	lineage := []runner.Process{{PID: 21, Start: 232, Name: branch}, parent}
	invoke := Request{Role: "invoke", Dir: dir, Args: []string{"draft", "x"}}
	redeem := func(program string, same bool) Response {
		t.Helper()
		run := b.register(Grant{call, []approval.Action{{Dir: dir, Args: invoke.Args, Program: program}}})
		_, ref, _ := strings.Cut(run.Run, " approval run ")
		if !b.consume(Request{Role: "run", Dir: dir, Ref: ref}, []runner.Process{parent}, true).OK {
			t.Fatal("refused the runner")
		}
		return b.consume(invoke, lineage, same)
	}
	if !b.consume(invoke, lineage, true).OK {
		t.Fatal("the installed bot-sessions needs a ticket for draft in a build session")
	}
	if b.consume(invoke, lineage, false).OK {
		t.Fatal("a branch build ran draft without a ticket")
	}
	if redeem(other, false).OK || redeem(branch, true).OK {
		t.Fatal("redeemed a ticket for another program")
	}
	if got := redeem(branch, false); got.Action == nil || got.Action.Program != branch || got.Mode != "build" {
		t.Fatalf("branch build: %+v", got)
	}
}

// TestBranchBuild runs copies of the test binary as a branch build of
// bot-sessions under a Claude Code session's broker, which approves through
// the hook's prompt. A copy with another name is refused. Neither copy may
// claim a ticket as its runner.
func TestBranchBuild(t *testing.T) {
	if os.Getenv("BOT_SESSIONS_BRANCH_CHILD") != "" {
		dir, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if c, _, err := Dial(agents, Request{Role: "run", Ref: os.Getenv("BOT_SESSIONS_TEST_REF"), Dir: dir}, ""); err != ErrApproval {
			if c != nil {
				c.Close()
			}
			t.Fatalf("run from a copy: error %v, want ErrApproval", err)
		}
		r, live, err := Invoke(agents, t.TempDir(), []string{"draft", "x"}, false)
		if strings.HasPrefix(filepath.Base(os.Args[0]), "bot-sessions") {
			if err != nil || !live || r.Self != os.Getenv("BOT_SESSIONS_TEST_EXE") {
				t.Fatalf("branch build: %+v, live %v, error %v", r, live, err)
			}
		} else if err != ErrApproval {
			t.Fatalf("renamed copy: error %v, want ErrApproval", err)
		}
		return
	}
	b, err := NewBroker(stub{name: "claude"}, "build", os.Args[0], testCommands)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	dir := t.TempDir()
	call := Call{Session: "s", Turn: "t", ID: "one", Event: "PreToolUse", Cwd: dir, Command: "x", Shell: b.shell}
	_, ref, _ := strings.Cut(b.register(Grant{call, []approval.Action{{Dir: dir, Args: []string{"draft", "x"}}}}).Run, " approval run ")
	// PowerShell's run command ends with its exit code.
	ref, _, _ = strings.Cut(ref, ";")
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	data, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	copies := map[string]string{}
	for _, name := range []string{"bot-sessions", "foo"} {
		copies[name] = filepath.Join(t.TempDir(), name+exe)
		if err := os.WriteFile(copies[name], data, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	shell := exec.Command(b.shell, "-c", `"$BOT_SESSIONS_TEST_BRANCH" -test.run '^TestBranchBuild$' && "$BOT_SESSIONS_TEST_FOO" -test.run '^TestBranchBuild$'`)
	if IsPowerShell(b.shell) {
		shell = exec.Command(b.shell, "-NoProfile", "-Command", `& $env:BOT_SESSIONS_TEST_BRANCH -test.run '^TestBranchBuild$'; if ($LASTEXITCODE) { exit 1 }; & $env:BOT_SESSIONS_TEST_FOO -test.run '^TestBranchBuild$'; exit $LASTEXITCODE`)
	}
	shell.Dir = dir
	shell.Env = append(os.Environ(), "BOT_SESSIONS_BRANCH_CHILD=1", "BOT_SESSIONS_TEST_EXE="+os.Args[0], "BOT_SESSIONS_TEST_REF="+ref,
		"BOT_SESSIONS_TEST_BRANCH="+copies["bot-sessions"], "BOT_SESSIONS_TEST_FOO="+copies["foo"], runner.AgentEnv+"="+b.Endpoint())
	var output strings.Builder
	shell.Stdout, shell.Stderr = &output, &output
	if err := shell.Start(); err != nil {
		t.Fatal(err)
	}
	if err := b.Start(shell.Process.Pid); err != nil {
		t.Fatal(err)
	}
	if err := shell.Wait(); err != nil {
		t.Fatalf("child: %v, %s", err, output.String())
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if tk := b.tickets[ref]; tk == nil || tk.runner.PID != 0 {
		t.Fatal("a copy claimed the ticket")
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
	if _, _, err := Invoke(agents, t.TempDir(), []string{"plan", "4"}, false); err != ErrApproval {
		t.Fatalf("lost wrapper: %v", err)
	}
}

func TestStandaloneClaude(t *testing.T) {
	switch stage := os.Getenv("BOT_SESSIONS_STANDALONE"); stage {
	case "child":
		if _, live, err := Invoke(agents, t.TempDir(), []string{"plan", "4"}, false); err != nil || live {
			t.Fatalf("standalone Claude: live %v, error %v", live, err)
		}
		if _, _, err := Invoke(agents, t.TempDir(), []string{"issue"}, false); err == nil {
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

func TestRunnerProcess(t *testing.T) {
	if os.Getenv("BOT_SESSIONS_TEST_CHILD") != "" {
		dir, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if os.Getenv("BOT_SESSIONS_TEST_INNER") != "" {
			args := []string{"plan", "4"}
			if _, _, err := Invoke(agents, dir, []string{"plan", "5"}, false); err == nil {
				t.Fatal("accepted another issue")
			}
			r, live, err := Invoke(agents, dir, args, false)
			if err != nil || r.Action == nil || r.Mode != "build" || !live {
				t.Fatalf("approved command: %+v, %v, %v", r, live, err)
			}
			if err := os.WriteFile("kept.txt", []byte("approved"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := Invoke(agents, dir, args, false); err == nil {
				t.Fatal("replayed an invocation")
			}
			return
		}
		if _, _, err := Invoke(agents, dir, []string{"issue"}, false); err == nil {
			t.Fatal("direct issue filing succeeded")
		}
		ref := os.Getenv("BOT_SESSIONS_TEST_CHILD")
		if code, err := Run(agents, ref, dir); err != nil || code != 7 {
			t.Fatalf("exit %d, error %v", code, err)
		}
		if _, err := Run(agents, ref, dir); err == nil {
			t.Fatal("replayed a reference")
		}
		return
	}
	t.Setenv("BOT_SESSIONS_TEST_CHILD", "")
	t.Setenv("SHELL", "/missing/login-shell")
	dir := t.TempDir()
	b, err := NewBroker(helped, "build", os.Args[0], testCommands)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	script := `BOT_SESSIONS_TEST_INNER=1 "$BOT_SESSIONS_TEST_EXE" -test.run '^TestRunnerProcess$' || exit 1; exit 7; echo skipped > skipped.txt`
	if IsPowerShell(b.shell) {
		script = `$env:BOT_SESSIONS_TEST_INNER = "1"; & $env:BOT_SESSIONS_TEST_EXE -test.run '^TestRunnerProcess$'; if ($LASTEXITCODE) { exit 1 }; exit 7; echo skipped > skipped.txt`
	}
	call := Call{Session: "s", Turn: "t", ID: "one", Event: "PreToolUse", Cwd: dir, Command: script, Shell: b.shell}
	b.register(Grant{call, []approval.Action{{Dir: dir, Args: []string{"plan", "4"}}}})
	var key string
	for ref := range b.tickets {
		key = ref
	}
	// Keep the agent alive as the runner's parent, as Codex does.
	shell := exec.Command(b.shell, "-c", `"$BOT_SESSIONS_TEST_EXE" -test.run '^TestRunnerProcess$'; exit $?`)
	if IsPowerShell(b.shell) {
		shell = exec.Command(b.shell, "-NoProfile", "-Command", `& $env:BOT_SESSIONS_TEST_EXE -test.run '^TestRunnerProcess$'; exit $LASTEXITCODE`)
	}
	shell.Dir = dir
	shell.Env = append(os.Environ(), "BOT_SESSIONS_TEST_CHILD="+key, "BOT_SESSIONS_TEST_EXE="+os.Args[0], "BOT_SESSIONS_MODE=draft")
	var output strings.Builder
	shell.Stdout, shell.Stderr = &output, &output
	if err := shell.Start(); err != nil {
		t.Fatal(err)
	}
	if err := b.Start(shell.Process.Pid); err != nil {
		t.Fatal(err)
	}
	if err := shell.Wait(); err != nil {
		t.Fatalf("child: %v, %s", err, output.String())
	}
	for _, name := range []string{"kept", "skipped"} {
		_, err := os.Stat(dir + string(os.PathSeparator) + name + ".txt")
		if (err == nil) != (name == "kept") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
