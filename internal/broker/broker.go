// Package broker runs the approval broker. Each session's wrapper runs one,
// and so does the approval server of a Codex session that bot-sessions
// didn't open. It issues one-use tickets for commands that the maintainer
// approved, and checks each protected bot-sessions command that runs in the
// session.
package broker

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// ErrApproval is the error of a protected command that lacks the
// maintainer's approval.
var ErrApproval = errors.New("this command needs fresh maintainer approval in a live session")

// Call is the hook call that asked for a command's approval.
type Call struct {
	Session, Turn, ID, Event string
	Command, Cwd, Shell      string
	// Transcript is the path of the session's Codex rollout.
	Transcript string
}

// Grant is a call and the bot-sessions commands that the maintainer
// approved for it.
type Grant struct {
	Call    Call
	Actions []approval.Action
}

type ticket struct {
	Grant
	expires time.Time
	runner  runner.Process
}

// Broker listens for the session's approval helper, runners and protected
// commands. owner is the process that runs the broker. A direct broker
// lacks a wrapper.
type Broker struct {
	net.Listener
	owner, wrapper, agentProc runner.Process
	agent                     agent.Agent
	mode, shell, self         string
	commands                  approval.Commands
	mu                        sync.Mutex
	helper                    net.Conn
	issued                    bool
	tickets                   map[string]*ticket
}

// NewBroker starts listening for a's session in mode. self is the
// bot-sessions program that runs an approved command, and commands are its
// approval declarations.
func NewBroker(a agent.Agent, mode, self string, commands approval.Commands) (*Broker, error) {
	p, err := runner.Self()
	if err != nil {
		return nil, err
	}
	l, err := runner.Listen(p.Key())
	if err != nil {
		return nil, err
	}
	return &Broker{Listener: l, owner: p, wrapper: p, agent: a, mode: mode, self: self, commands: commands, shell: Shell(), tickets: map[string]*ticket{}}, nil
}

// DirectKey is the endpoint of the direct broker that serves the agent
// process p.
func DirectKey(p runner.Process) string { return "direct-" + p.Key() }

// NewDirect starts the broker of a session that bot-sessions didn't open.
// a's process, which started this one, takes the wrapper's place, and the
// session lacks a mode. self is the bot-sessions program that runs an
// approved command, and commands are its approval declarations.
func NewDirect(a agent.Agent, self string, commands approval.Commands) (*Broker, error) {
	chain, err := runner.Ancestry(os.Getpid())
	if len(chain) < 2 || chain[1].Program() != a.Name() || len(a.HelperPrograms()) == 0 {
		return nil, fmt.Errorf("couldn't verify that %s started the approval server: %v", a.Name(), err)
	}
	l, err := runner.Listen(DirectKey(chain[1]))
	if err != nil {
		return nil, err
	}
	b := &Broker{Listener: l, owner: chain[0], agentProc: chain[1], agent: a, self: self, commands: commands, shell: Shell(), tickets: map[string]*ticket{}}
	go b.serve()
	return b, nil
}

// Authorize issues a ticket for g, and returns the command that redeems it.
// A grant without actions ends its call.
func (b *Broker) Authorize(g Grant) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.register(g)
	if !r.OK {
		return "", ErrApproval
	}
	return r.Run, nil
}

// Shell is the shell that runs an approved command: PowerShell on Windows,
// and bash, or sh without it, elsewhere.
func Shell() string {
	if runtime.GOOS == "windows" {
		if pwsh, err := exec.LookPath("pwsh"); err == nil {
			return pwsh
		}
		return "powershell.exe"
	}
	if _, err := os.Stat("/bin/bash"); err != nil {
		return "/bin/sh"
	}
	return "/bin/bash"
}

// Endpoint locates the broker.
func (b *Broker) Endpoint() string { return b.wrapper.Key() }

// Start serves the agent whose process is pid.
func (b *Broker) Start(pid int) error {
	chain, err := runner.Ancestry(pid)
	if len(chain) < 2 || chain[1] != b.wrapper {
		return fmt.Errorf("couldn't verify the agent's parent: %v", err)
	}
	b.agentProc = chain[0]
	go b.serve()
	return nil
}

func (b *Broker) serve() {
	for {
		c, err := b.Accept()
		if err != nil {
			return
		}
		go b.handle(c)
	}
}

// Close stops the broker and drops every ticket.
func (b *Broker) Close() error {
	err := b.Listener.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.helper != nil {
		b.helper.Close()
	}
	clear(b.tickets)
	return err
}

// Request is a message to the broker. Role names the sender: helper, run,
// done or invoke.
type Request struct {
	Role, Ref, Dir string
	Args           []string
	Skip           bool
}

// Response is the broker's answer to a request. Self is the installed
// bot-sessions that the wrapper runs.
type Response struct {
	OK                     bool
	Mode, Shell, Run, Self string
	Call                   Call
	Action                 *approval.Action
}

func (b *Broker) handle(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	peer, err := runner.Peer(c, true)
	if err != nil {
		return
	}
	// A peer that runs another file named bot-sessions, such as a branch
	// build, may only ask whether a command may run.
	same := peer.SameProgram(b.owner)
	if !same && peer.Program() != "bot-sessions" {
		return
	}
	chain, _ := runner.Ancestry(peer.PID)
	i := slices.Index(chain, b.agentProc)
	direct := b.wrapper == runner.Process{}
	if i < 1 || chain[0] != peer || !direct && (i+1 >= len(chain) || chain[i+1] != b.wrapper) {
		return
	}
	enc, dec := json.NewEncoder(c), json.NewDecoder(c)
	var r Request
	// A direct broker runs in the approval server, which needs no helper.
	if dec.Decode(&r) != nil || !same && r.Role != "invoke" || direct && r.Role == "helper" {
		return
	}
	if r.Role == "helper" {
		if !helperChain(b.agent, chain, i) {
			return
		}
		b.mu.Lock()
		if b.issued {
			b.mu.Unlock()
			return
		}
		b.helper = c
		b.issued = true
		b.mu.Unlock()
		defer func() { b.mu.Lock(); b.helper = nil; clear(b.tickets); b.mu.Unlock() }()
		_ = c.SetDeadline(time.Time{})
		if enc.Encode(Response{OK: true, Mode: b.mode, Shell: b.shell}) != nil {
			return
		}
		for {
			var g Grant
			if dec.Decode(&g) != nil {
				return
			}
			b.mu.Lock()
			reply := b.register(g)
			b.mu.Unlock()
			if enc.Encode(reply) != nil {
				return
			}
		}
	}
	b.mu.Lock()
	out := b.consume(r, chain[:i], same)
	b.mu.Unlock()
	_ = enc.Encode(out)
}

// helperChain reports whether chain, from the helper up to the agent at
// index agentAt, is the agent starting its approval helper. A shell
// descendant may redeem a ticket but cannot impersonate the stdio server
// that the agent starts. The agent itself, such as the node.exe that runs
// Codex CLI's npm package, is trusted because Start checked that the wrapper started it.
func helperChain(a agent.Agent, chain []runner.Process, agentAt int) bool {
	helpers := a.HelperPrograms()
	if len(helpers) == 0 || agentAt < 1 || agentAt >= len(chain) || chain[1].Program() != a.Name() {
		return false
	}
	for _, p := range chain[1:agentAt] {
		if !slices.Contains(helpers, p.Program()) {
			return false
		}
	}
	return true
}

func (b *Broker) register(g Grant) Response {
	c := g.Call
	for ref, t := range b.tickets {
		old := t.Call
		if time.Now().After(t.expires) || old.Session == c.Session && old.Turn == c.Turn && (c.ID == "" || c.ID == old.ID) {
			delete(b.tickets, ref)
		}
	}
	// A grant without actions ends its call, such as after the command ran
	// or the turn stopped, and only drops the call's tickets.
	if len(g.Actions) == 0 {
		return Response{OK: true}
	}
	if c.Shell != b.shell {
		return Response{}
	}
	ref := rand.Text()
	b.tickets[ref] = &ticket{Grant: g, expires: time.Now().Add(5 * time.Minute)}
	program := "'" + strings.ReplaceAll(b.self, "'", "'\\''") + "'"
	if IsPowerShell(b.shell) {
		program = "& '" + strings.ReplaceAll(b.self, "'", "''") + "'"
	}
	run := program + " approval run " + ref
	if IsPowerShell(b.shell) {
		run += "; exit $LASTEXITCODE"
	}
	return Response{OK: true, Run: run}
}

// consume answers a runner or a bot-sessions command. chain runs from the
// peer up to the agent. same reports whether the peer runs the wrapper's
// file.
func (b *Broker) consume(r Request, chain []runner.Process, same bool) Response {
	switch r.Role {
	case "run":
		t := b.tickets[r.Ref]
		if t == nil || t.runner.PID != 0 || time.Now().After(t.expires) || !sameDir(t.Call.Cwd, r.Dir) {
			return Response{}
		}
		t.runner = chain[0]
		return Response{OK: true, Call: t.Call}
	case "done":
		if t := b.tickets[r.Ref]; t != nil && t.runner == chain[0] {
			delete(b.tickets, r.Ref)
		}
		return Response{OK: true}
	case "invoke":
		if len(r.Args) == 0 {
			return Response{}
		}
		if r.Args[0] == "session" {
			return Response{}
		}
		// The hook asks before another bot-sessions file runs any command
		// that a setup session protects.
		mode := b.mode
		if !same {
			mode = session.SetupMode
		}
		name := r.Args[0]
		if strings.HasPrefix(name, "-") || issuerange.IsArg(name) {
			// A flag or an issue before any command word names the root
			// command.
			name = ""
		}
		if len(b.agent.HelperPrograms()) == 0 || !b.commands[name].Protected(name, r.Args, mode, r.Skip) {
			return Response{OK: true, Mode: b.mode, Self: b.self}
		}
		for _, t := range b.tickets {
			if time.Now().After(t.expires) || !slices.Contains(chain[1:], t.runner) {
				continue
			}
			for i, a := range t.Actions {
				if slices.Equal(a.Args, r.Args) && sameDir(a.Dir, r.Dir) && b.runs(a, chain[0], same) {
					t.Actions = slices.Delete(t.Actions, i, i+1)
					return Response{OK: true, Mode: b.mode, Self: b.self, Action: &a}
				}
			}
		}
	}
	return Response{}
}

// runs reports whether peer is the program that the approved action a
// names. same reports whether peer runs the wrapper's file.
func (b *Broker) runs(a approval.Action, peer runner.Process, same bool) bool {
	if same {
		return a.Program == "" || sameFile(a.Program, b.self)
	}
	return a.Program != "" && sameFile(a.Program, peer.Name)
}

func sameFile(a, b string) bool {
	x, err := os.Stat(a)
	y, e := os.Stat(b)
	return err == nil && e == nil && os.SameFile(x, y)
}

func sameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	x, err := os.Stat(a)
	y, e := os.Stat(b)
	return err == nil && e == nil && os.SameFile(x, y)
}

// Dial sends r to the wrapper of the session that runs this process, and
// returns the connection with the broker's response. It locates the wrapper
// by process ancestry even after cd, -C or a clean environment, and a
// branch build of bot-sessions by the endpoint in runner.AgentEnv. key
// and that endpoint are locators, never authorization: the broker checks
// each peer. Without a wrapper, key or endpoint, Dial sends r to the
// direct broker of the nearest agent above this process that approves
// through a helper. agents lists every agent.
func Dial(agents []agent.Agent, r Request, key string) (net.Conn, Response, error) {
	agentEndpoint := os.Getenv(runner.AgentEnv)
	chain, err := runner.Ancestry(os.Getpid())
	if len(chain) == 0 {
		return nil, Response{}, err
	}
	isAgent := func(p runner.Process) bool {
		return slices.ContainsFunc(agents, func(a agent.Agent) bool { return p.Program() == a.Name() })
	}
	// helped is true once an agent that approves through the helper runs
	// above this process, and hooked once an agent that asks through its own
	// hook does.
	helped, hooked := false, false
	for i, p := range chain[1:] {
		for _, a := range agents {
			if p.Program() == a.Name() {
				helped = helped || len(a.HelperPrograms()) > 0
				hooked = hooked || len(a.HelperPrograms()) == 0
			}
		}
		if !p.SameProgram(chain[0]) && p.Key() != agentEndpoint || key != "" && p.Key() != key {
			continue
		}
		c, err := runner.Connect(p)
		if err != nil {
			continue
		}
		// A runner below the agent cannot stand in for its wrapper.
		if !helped && !hooked && slices.ContainsFunc(chain[i+2:], isAgent) {
			c.Close()
			return nil, Response{}, ErrApproval
		}
		var reply Response
		if json.NewEncoder(c).Encode(r) == nil && json.NewDecoder(c).Decode(&reply) == nil && reply.OK {
			return c, reply, nil
		}
		c.Close()
		return nil, Response{}, ErrApproval
	}
	if helped && key == "" && agentEndpoint == "" {
		if c, reply, ok := dialDirect(agents, chain, r); ok {
			return c, reply, nil
		}
		return nil, Response{}, ErrApproval
	}
	// A standalone agent that asks through its own hook still uses it. Only
	// a live wrapper can attest that the agent is in draft mode.
	if r.Role != "invoke" || helped || agentEndpoint != "" || hooked && len(r.Args) > 0 && r.Args[0] == "issue" {
		return nil, Response{}, ErrApproval
	}
	return nil, Response{}, nil
}

// dialDirect sends r to the direct broker of the nearest agent in chain
// that approves through a helper. Any process can listen at the agent's
// key, so the listener must run this process's own file and the agent must
// have started it. The real server listens from the agent's start, so a
// later process can't take its key.
func dialDirect(agents []agent.Agent, chain []runner.Process, r Request) (net.Conn, Response, bool) {
	i := slices.IndexFunc(chain[1:], func(p runner.Process) bool {
		return slices.ContainsFunc(agents, func(a agent.Agent) bool { return p.Program() == a.Name() && len(a.HelperPrograms()) > 0 })
	})
	if i < 0 {
		return nil, Response{}, false
	}
	ag := chain[i+1]
	c, peer, err := runner.Dial(DirectKey(ag))
	if err != nil {
		return nil, Response{}, false
	}
	up, _ := runner.Ancestry(peer.PID)
	var reply Response
	if peer.SameProgram(chain[0]) && len(up) >= 2 && up[0] == peer && up[1] == ag &&
		json.NewEncoder(c).Encode(r) == nil && json.NewDecoder(c).Decode(&reply) == nil && reply.OK {
		return c, reply, true
	}
	c.Close()
	return nil, Response{}, false
}

// Invoke asks the session's broker whether the protected bot-sessions
// command args may run in dir. It returns the broker's answer, with the
// approved action and the session's mode, and whether a live session
// answered.
func Invoke(agents []agent.Agent, dir string, args []string, skip bool) (Response, bool, error) {
	c, r, err := Dial(agents, Request{Role: "invoke", Dir: dir, Args: args, Skip: skip}, "")
	if c != nil {
		c.Close()
	}
	return r, c != nil, err
}

// Run runs the approved command that the ticket ref names, once, and
// returns its exit code.
func Run(agents []agent.Agent, ref, dir string) (int, error) {
	c, r, err := Dial(agents, Request{Role: "run", Ref: ref, Dir: dir}, "")
	if err != nil {
		return 1, err
	}
	c.Close()
	defer func() {
		if done, _, _ := Dial(agents, Request{Role: "done", Ref: ref}, ""); done != nil {
			done.Close()
		}
	}()
	call := r.Call
	args := []string{"-c", call.Command}
	if IsPowerShell(call.Shell) {
		args = []string{"-NoProfile", "-NonInteractive", "-Command", call.Command}
	}
	cmd := exec.Command(call.Shell, args...)
	cmd.Dir = call.Cwd
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}

// IsPowerShell reports whether shell runs PowerShell.
func IsPowerShell(shell string) bool {
	switch strings.TrimSuffix(strings.ToLower(filepath.Base(shell)), ".exe") {
	case "pwsh", "powershell":
		return true
	}
	return false
}
