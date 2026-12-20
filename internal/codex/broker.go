package codex

import (
	"context"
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

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

var ErrApproval = errors.New("This command needs fresh maintainer approval in a live session.")

type ticket struct {
	Grant
	expires time.Time
	runner  runner.Process
}

type Broker struct {
	net.Listener
	wrapper, provider          runner.Process
	program, mode, shell, self string
	mu                         sync.Mutex
	helper                     net.Conn
	issued                     bool
	tickets                    map[string]*ticket
}

func NewBroker(program, mode, self string) (*Broker, error) {
	p, err := runner.Self()
	if err != nil {
		return nil, err
	}
	l, err := runner.Listen(p.Key())
	if err != nil {
		return nil, err
	}
	b := &Broker{Listener: l, wrapper: p, program: program, mode: mode, self: self, tickets: map[string]*ticket{}}
	b.shell = "/bin/bash"
	if runtime.GOOS == "windows" {
		b.shell, err = exec.LookPath("pwsh")
		if err != nil {
			b.shell = "powershell.exe"
		}
	} else if _, err := os.Stat(b.shell); err != nil {
		b.shell = "/bin/sh"
	}
	return b, nil
}

func (b *Broker) Endpoint() string { return b.wrapper.Key() }

func (b *Broker) Start(pid int) error {
	chain, err := runner.Ancestry(pid)
	if len(chain) < 2 || chain[1] != b.wrapper {
		return fmt.Errorf("couldn't verify the provider's parent: %v", err)
	}
	b.provider = chain[0]
	go func() {
		for {
			c, err := b.Accept()
			if err != nil {
				return
			}
			go b.handle(c)
		}
	}()
	return nil
}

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

type request struct {
	Role, Ref, Dir string
	Args           []string
	Skip           bool
}

type response struct {
	OK               bool
	Mode, Shell, Run string
	Call             Call
	Action           *approval.Action
}

func (b *Broker) handle(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	peer, err := runner.Peer(c, true)
	if err != nil || !peer.SameProgram(b.wrapper) {
		return
	}
	chain, _ := runner.Ancestry(peer.PID)
	i := slices.Index(chain, b.provider)
	if i < 1 || i+1 >= len(chain) || chain[0] != peer || chain[i+1] != b.wrapper {
		return
	}
	enc, dec := json.NewEncoder(c), json.NewDecoder(c)
	var r request
	if dec.Decode(&r) != nil {
		return
	}
	if r.Role == "helper" {
		// A shell descendant may redeem a ticket but cannot impersonate
		// the stdio server launched directly by the Codex process.
		if b.program != Program || chain[1].Program() != Program {
			return
		}
		for _, p := range chain[1 : i+1] {
			if p.Program() != Program && p.Program() != "node" {
				return
			}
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
		if enc.Encode(response{OK: true, Mode: b.mode, Shell: b.shell}) != nil {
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
	out := b.consume(r, chain[:i])
	b.mu.Unlock()
	_ = enc.Encode(out)
}

func (b *Broker) register(g Grant) response {
	c := g.Call
	for ref, t := range b.tickets {
		old := t.Call
		if time.Now().After(t.expires) || old.Session == c.Session && old.Turn == c.Turn && (c.ID == "" || c.ID == old.ID) {
			delete(b.tickets, ref)
		}
	}
	if c.Event != "PreToolUse" {
		return response{OK: true}
	}
	if len(g.Actions) == 0 || c.Shell != b.shell {
		return response{}
	}
	ref := rand.Text()
	b.tickets[ref] = &ticket{Grant: g, expires: time.Now().Add(5 * time.Minute)}
	program := "'" + strings.ReplaceAll(b.self, "'", "'\\''") + "'"
	if isPowerShell(b.shell) {
		program = "& '" + strings.ReplaceAll(b.self, "'", "''") + "'"
	}
	run := program + " approval run " + ref
	if isPowerShell(b.shell) {
		run += "; exit $LASTEXITCODE"
	}
	return response{OK: true, Run: run}
}

func (b *Broker) consume(r request, chain []runner.Process) response {
	switch r.Role {
	case "run":
		t := b.tickets[r.Ref]
		if t == nil || t.runner.PID != 0 || time.Now().After(t.expires) || !sameDir(t.Call.Cwd, r.Dir) {
			return response{}
		}
		t.runner = chain[0]
		return response{OK: true, Call: t.Call}
	case "done":
		if t := b.tickets[r.Ref]; t != nil && t.runner == chain[0] {
			delete(b.tickets, r.Ref)
		}
		return response{OK: true}
	case "invoke":
		if len(r.Args) == 0 {
			return response{}
		}
		if r.Args[0] == "session" {
			return response{}
		}
		if b.program != Program || !approval.Protected(r.Args[0], b.mode, r.Skip) {
			return response{OK: true, Mode: b.mode}
		}
		for _, t := range b.tickets {
			if time.Now().After(t.expires) || !slices.Contains(chain[1:], t.runner) {
				continue
			}
			for i, a := range t.Actions {
				if slices.Equal(a.Args, r.Args) && sameDir(a.Dir, r.Dir) {
					t.Actions = slices.Delete(t.Actions, i, i+1)
					return response{OK: true, Mode: b.mode, Action: &a}
				}
			}
		}
	}
	return response{}
}

func sameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	x, err := os.Stat(a)
	y, e := os.Stat(b)
	return err == nil && e == nil && os.SameFile(x, y)
}

// Locate the wrapper by process ancestry even after cd, -C or a clean
// environment. An endpoint argument is a locator, never authorization.
func connect(r request, key string) (net.Conn, response, error) {
	chain, err := runner.Ancestry(os.Getpid())
	if len(chain) == 0 {
		return nil, response{}, err
	}
	codex, claude := false, false
	for i, p := range chain[1:] {
		codex = codex || p.Program() == Program
		claude = claude || p.Program() == "claude"
		if !p.SameProgram(chain[0]) || key != "" && p.Key() != key {
			continue
		}
		c, err := runner.Connect(p)
		if err != nil {
			continue
		}
		// A runner below the provider cannot stand in for its wrapper.
		if !codex && !claude && slices.ContainsFunc(chain[i+2:], func(a runner.Process) bool {
			return a.Program() == Program || a.Program() == "claude"
		}) {
			c.Close()
			return nil, response{}, ErrApproval
		}
		var reply response
		if json.NewEncoder(c).Encode(r) == nil && json.NewDecoder(c).Decode(&reply) == nil && reply.OK {
			return c, reply, nil
		}
		c.Close()
		return nil, response{}, ErrApproval
	}
	// Standalone Claude Code still uses its native approval hook. Only a
	// live wrapper can attest that the provider is in draft mode.
	if r.Role != "invoke" || codex || os.Getenv(runner.ProviderEnv) != "" || claude && len(r.Args) > 0 && r.Args[0] == "issue" {
		return nil, response{}, ErrApproval
	}
	return nil, response{}, nil
}

func Invoke(dir string, args []string, skip bool) (*approval.Action, string, bool, error) {
	c, r, err := connect(request{Role: "invoke", Dir: dir, Args: args, Skip: skip}, "")
	if c != nil {
		c.Close()
	}
	return r.Action, r.Mode, c != nil, err
}

func Helper(ctx context.Context, key string, resolve approval.Resolver) error {
	c, r, err := connect(request{Role: "helper"}, key)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Time{})
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	enc, dec := json.NewEncoder(c), json.NewDecoder(c)
	return Serve(ctx, r.Mode, r.Shell, resolve, func(g Grant) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		defer func() { _ = c.SetDeadline(time.Time{}) }()
		var out response
		if enc.Encode(g) != nil || dec.Decode(&out) != nil || !out.OK {
			cancel()
			c.Close()
			return "", ErrApproval
		}
		return out.Run, nil
	})
}

func Run(ref, dir string) (int, error) {
	c, r, err := connect(request{Role: "run", Ref: ref, Dir: dir}, "")
	if err != nil {
		return 1, err
	}
	c.Close()
	defer func() {
		if done, _, _ := connect(request{Role: "done", Ref: ref}, ""); done != nil {
			done.Close()
		}
	}()
	call := r.Call
	args := []string{"-c", call.Command}
	if isPowerShell(call.Shell) {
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
