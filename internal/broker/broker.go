// Package broker runs the approval broker. Each session's wrapper runs one,
// and so does the approval server of a session that bot-sessions didn't
// open. It issues one-use tickets for commands that the maintainer approved
// through the run tool of the bot-sessions MCP server, and checks each
// protected bot-sessions command that runs in the session.
package broker

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// ErrApproval is the error of a protected command that lacks the
// maintainer's approval.
var ErrApproval = errors.New("in a session, this bot-sessions command runs only through the run tool of the bot-sessions MCP server, which asks the maintainer first; never run it from a shell in a session")

// ErrChanged is the error of an approved command whose files or targets
// changed after the maintainer approved it.
var ErrChanged = errors.New("this command's files or targets changed after the maintainer approved it, so it didn't run; call the run tool again for a fresh approval")

// Grant holds the bot-sessions commands that the maintainer approved for one
// call of the run tool. A grant without actions drops the grant that Ref
// names, after its command ran.
type Grant struct {
	Ref     string
	Actions []approval.Action
}

type ticket struct {
	Grant
	expires time.Time
	// helper is the approval server that runs the approved command as its
	// child.
	helper runner.Process
}

// ErrBroken is the error of a session whose shared broker closed, because a
// second process asked to register as the session's approval helper.
var ErrBroken = errors.New("the session's approval broker closed, because a second process asked to register as the session's approval helper")

// Broker listens for the session's approval helper, runners and protected
// commands. owner is the process that runs the broker. A direct broker
// lacks a wrapper. A shared broker trusts an agent server that other
// sessions share, and each request carries token.
type Broker struct {
	net.Listener
	owner, wrapper, agentProc   runner.Process
	agent                       agent.Agent
	mode, self, worktree, token string
	issue                       int
	shared                      bool
	commands                    approval.Commands
	mu                          sync.Mutex
	helper                      net.Conn
	issued                      bool
	tickets                     map[string]*ticket
	broken                      chan struct{}
	breakOnce                   sync.Once
}

// NewBroker starts listening for a's session in mode, whose worktree is
// worktree. self is the bot-sessions program that runs an approved command,
// and commands are its approval declarations.
func NewBroker(a agent.Agent, mode string, issue int, worktree, self string, commands approval.Commands) (*Broker, error) {
	p, err := runner.Self()
	if err != nil {
		return nil, err
	}
	l, err := runner.Listen(p.Key())
	if err != nil {
		return nil, err
	}
	return &Broker{Listener: l, owner: p, wrapper: p, agent: a, mode: mode, issue: issue, worktree: worktree, self: self, token: rand.Text(), commands: commands, tickets: map[string]*ticket{}, broken: make(chan struct{})}, nil
}

// Token is the token that a shared broker requires in each request.
func (b *Broker) Token() string { return b.token }

// Broken closes when a shared broker closes because a second process asked
// to register as the session's approval helper.
func (b *Broker) Broken() <-chan struct{} { return b.broken }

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
	b := &Broker{Listener: l, owner: chain[0], agentProc: chain[1], agent: a, self: self, commands: commands, tickets: map[string]*ticket{}}
	go b.serve()
	return b, nil
}

// Authorize issues a ticket for g to the direct broker's own process, the
// approval server, and returns the ticket's reference.
func (b *Broker) Authorize(g Grant) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.register(g, b.owner).Ref, nil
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

// StartShared serves a session that runs in the agent server whose process
// is pid, which other sessions share and the wrapper didn't start. Each
// request must carry the broker's token.
func (b *Broker) StartShared(pid int) error {
	chain, err := runner.Ancestry(pid)
	if len(chain) == 0 {
		return fmt.Errorf("couldn't identify the agent's server: %v", err)
	}
	b.agentProc, b.shared = chain[0], true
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

// Request is a message to the broker. Role names the sender: helper or
// invoke. Token is the session's token, which a shared broker requires.
type Request struct {
	Role, Dir, Token string
	Args             []string
	Skip             bool
}

// Response is the broker's answer to a request. Self is the installed
// bot-sessions that the wrapper runs, and Ref names a grant that the broker
// registered. Worktree is the session's worktree, which a direct broker
// leaves empty because its session lacks a record.
type Response struct {
	Issue                     int `json:",omitempty"`
	OK                        bool
	Mode, Ref, Self, Worktree string
	Action                    *approval.Action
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
	if i < 1 || chain[0] != peer || !direct && !b.shared && (i+1 >= len(chain) || chain[i+1] != b.wrapper) {
		return
	}
	enc, dec := json.NewEncoder(c), json.NewDecoder(c)
	var r Request
	// A direct broker runs in the approval server, which needs no helper.
	if dec.Decode(&r) != nil || !same && r.Role != "invoke" || direct && r.Role == "helper" {
		return
	}
	if b.shared && subtle.ConstantTimeCompare([]byte(r.Token), []byte(b.token)) != 1 {
		return
	}
	if r.Role == "helper" {
		if !helperChain(b.agent, chain, i) {
			return
		}
		b.mu.Lock()
		if b.issued {
			b.mu.Unlock()
			// In a shared server, only an impostor that holds the token sends a
			// second helper request, so no ticket can be trusted after it.
			if b.shared {
				_ = b.Close()
				b.breakOnce.Do(func() { close(b.broken) })
			}
			return
		}
		b.helper = c
		b.issued = true
		b.mu.Unlock()
		defer func() { b.mu.Lock(); b.helper = nil; clear(b.tickets); b.mu.Unlock() }()
		_ = c.SetDeadline(time.Time{})
		if enc.Encode(Response{OK: true, Mode: b.mode, Issue: b.issue, Worktree: b.worktree}) != nil {
			return
		}
		for {
			var g Grant
			if dec.Decode(&g) != nil {
				return
			}
			b.mu.Lock()
			reply := b.register(g, peer)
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
// descendant cannot impersonate the stdio server that the agent starts. The agent itself, such as the node.exe that runs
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

// register issues a ticket for g to helper, the approval server that runs
// the approved command, or drops the ticket that a grant without actions
// names.
func (b *Broker) register(g Grant, helper runner.Process) Response {
	for ref, t := range b.tickets {
		if time.Now().After(t.expires) {
			delete(b.tickets, ref)
		}
	}
	if len(g.Actions) == 0 {
		if t := b.tickets[g.Ref]; t != nil && t.helper == helper {
			delete(b.tickets, g.Ref)
		}
		return Response{OK: true}
	}
	ref := rand.Text()
	b.tickets[ref] = &ticket{Grant: Grant{Ref: ref, Actions: g.Actions}, expires: time.Now().Add(5 * time.Minute), helper: helper}
	return Response{OK: true, Ref: ref}
}

// consume answers a bot-sessions command. chain runs from the peer up to the
// agent. same reports whether the peer runs the wrapper's file. A protected
// command runs only as a descendant of the approval server that holds its
// ticket.
func (b *Broker) consume(r Request, chain []runner.Process, same bool) Response {
	if r.Role != "invoke" || len(r.Args) == 0 || r.Args[0] == "session" {
		return Response{}
	}
	// The run tool runs the installed bot-sessions, so another file only
	// runs the commands that a setup session leaves unprotected.
	mode := b.mode
	if !same {
		mode = session.SetupMode
	}
	name := approval.CommandName(r.Args)
	if len(b.agent.HelperPrograms()) == 0 || !b.commands[name].Protected(name, r.Args, mode, r.Skip) {
		return Response{OK: true, Mode: b.mode, Self: b.self, Worktree: b.worktree}
	}
	for _, t := range b.tickets {
		if time.Now().After(t.expires) || !slices.Contains(chain[1:], t.helper) {
			continue
		}
		for i, a := range t.Actions {
			// The run tool runs the installed bot-sessions.
			if same && slices.Equal(a.Args, r.Args) && sameDir(a.Dir, r.Dir) {
				t.Actions = slices.Delete(t.Actions, i, i+1)
				return Response{OK: true, Mode: b.mode, Self: b.self, Worktree: b.worktree, Action: &a}
			}
		}
	}
	return Response{}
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
// through a helper. When that agent lacks a direct broker because the
// session lacks the bot-sessions MCP server, an invoke request for a
// command that runs without approval in a session without a mode, such as
// draft, gets neither a connection nor an error. A direct broker that
// refuses the request still fails it. unprotected says whether
// r's command is such a command. A bot-sessions process above that agent is
// a wrapper that Dial couldn't reach, such as the wrapper of a session that
// runs a branch build with runner.AgentEnv cleared, so the request still
// fails. A process with the token in runner.SessionTokenEnv runs in a
// shared agent server, outside its wrapper's tree. Dial sends its request
// with the token to the broker at the endpoint in runner.AgentEnv first,
// because another session's wrapper can be an ancestor of that server.
// agents lists every agent.
func Dial(agents []agent.Agent, r Request, key string, unprotected bool) (net.Conn, Response, error) {
	agentEndpoint := os.Getenv(runner.AgentEnv)
	if token := os.Getenv(runner.SessionTokenEnv); token != "" && agentEndpoint != "" && (key == "" || key == agentEndpoint) {
		shared := r
		shared.Token = token
		if c, reply, err := dialShared(agentEndpoint, shared); !errors.Is(err, errNoDirect) {
			return c, reply, err
		}
	}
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
		c, reply, err := dialDirect(agents, chain, r)
		if errors.Is(err, errNoDirect) && r.Role == "invoke" && unprotected && !wrapped(agents, chain) {
			return nil, Response{}, nil
		}
		if err != nil {
			return nil, Response{}, ErrApproval
		}
		return c, reply, nil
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
// later process can't take its key. The error is errNoDirect when nothing
// listens at the key, and ErrApproval when the listener refuses r.
func dialDirect(agents []agent.Agent, chain []runner.Process, r Request) (net.Conn, Response, error) {
	i := nearestHelped(agents, chain)
	if i < 0 {
		return nil, Response{}, errNoDirect
	}
	ag := chain[i]
	c, peer, err := runner.Dial(DirectKey(ag))
	// A busy pipe or an unidentified listener is a broker that can still
	// refuse.
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return nil, Response{}, errNoDirect
	}
	if err != nil {
		return nil, Response{}, ErrApproval
	}
	up, _ := runner.Ancestry(peer.PID)
	var reply Response
	if peer.SameProgram(chain[0]) && len(up) >= 2 && up[0] == peer && up[1] == ag &&
		json.NewEncoder(c).Encode(r) == nil && json.NewDecoder(c).Decode(&reply) == nil && reply.OK {
		return c, reply, nil
	}
	c.Close()
	return nil, Response{}, ErrApproval
}

var errNoDirect = errors.New("no direct broker listens")

// dialShared sends r to the broker at endpoint. Any process can listen at a key, so the listener must run a
// program named bot-sessions whose key is endpoint. The error is
// errNoDirect when nothing listens at endpoint, and ErrApproval when the
// listener refuses r.
func dialShared(endpoint string, r Request) (net.Conn, Response, error) {
	c, peer, err := runner.Dial(endpoint)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return nil, Response{}, errNoDirect
	}
	if err != nil {
		return nil, Response{}, ErrApproval
	}
	var reply Response
	if peer.Key() == endpoint && peer.Program() == "bot-sessions" &&
		json.NewEncoder(c).Encode(r) == nil && json.NewDecoder(c).Decode(&reply) == nil && reply.OK {
		return c, reply, nil
	}
	c.Close()
	return nil, Response{}, ErrApproval
}

// nearestHelped is the index in chain of the nearest agent above chain[0]
// that approves through a helper, or -1.
func nearestHelped(agents []agent.Agent, chain []runner.Process) int {
	for i := 1; i < len(chain); i++ {
		if slices.ContainsFunc(agents, func(a agent.Agent) bool { return chain[i].Program() == a.Name() && len(a.HelperPrograms()) > 0 }) {
			return i
		}
	}
	return -1
}

// wrapped reports whether a process named bot-sessions runs above the
// nearest agent in chain that approves through a helper.
func wrapped(agents []agent.Agent, chain []runner.Process) bool {
	i := nearestHelped(agents, chain)
	return i >= 0 && slices.ContainsFunc(chain[i+1:], func(p runner.Process) bool { return p.Program() == "bot-sessions" })
}

// Invoke asks the session's broker whether the protected bot-sessions
// command args may run in dir. unprotected says whether args run without
// approval in a session without a mode, as Dial describes. It returns the
// broker's answer, with the approved action and the session's mode, and
// whether a live session answered.
func Invoke(agents []agent.Agent, dir string, args []string, skip, unprotected bool) (Response, bool, error) {
	c, r, err := Dial(agents, Request{Role: "invoke", Dir: dir, Args: args, Skip: skip}, "", unprotected)
	if c != nil {
		c.Close()
	}
	return r, c != nil, err
}
