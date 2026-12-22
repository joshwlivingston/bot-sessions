package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// appServer makes numbered calls to Codex's app server over JSON lines.
type appServer struct {
	enc  *json.Encoder
	dec  *json.Decoder
	next int
}

// newAppServer sends initialize and initialized, which the server needs
// before any other call.
func newAppServer(r io.Reader, w io.Writer) (*appServer, error) {
	a := &appServer{enc: json.NewEncoder(w), dec: json.NewDecoder(r)}
	if err := a.call("initialize", map[string]any{"clientInfo": map[string]string{"name": "bot-sessions", "version": "1"}, "capabilities": map[string]bool{"experimentalApi": true}}, nil); err != nil {
		return nil, err
	}
	if err := a.enc.Encode(map[string]string{"method": "initialized"}); err != nil {
		return nil, err
	}
	return a, nil
}

// call skips notifications and replies to other calls until the reply to
// this one arrives.
func (a *appServer) call(method string, params, dest any) error {
	a.next++
	id := a.next
	if err := a.enc.Encode(map[string]any{"method": method, "id": id, "params": params}); err != nil {
		return err
	}
	for {
		var r struct {
			ID     int
			Result json.RawMessage
			Error  *struct{ Message string }
		}
		if err := a.dec.Decode(&r); err != nil {
			return fmt.Errorf("codex %s: %w", method, err)
		}
		if r.ID != id {
			continue
		}
		if r.Error != nil {
			return fmt.Errorf("codex %s: %s", method, r.Error.Message)
		}
		if dest == nil {
			return nil
		}
		return json.Unmarshal(r.Result, dest)
	}
}

// withAppServer runs use against a Codex app server started in dir with
// flags. The error carries the server's stderr when use fails.
func withAppServer(dir string, flags []string, use func(*appServer) error) (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, Program, append(slices.Clone(flags), "app-server", "--listen", "stdio://")...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var diagnostic strings.Builder
	cmd.Stderr = &diagnostic
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		in.Close()
		cancel()
		_ = cmd.Wait()
		if err != nil && diagnostic.Len() > 0 {
			err = fmt.Errorf("%w (%s)", err, strings.TrimSpace(diagnostic.String()))
		}
	}()
	a, err := newAppServer(out, in)
	if err != nil {
		return err
	}
	return use(a)
}

// Rename sets the name of the Codex thread threadID, which the session
// list and the resume picker show. Codex refuses a thread before its first
// turn ends, because the thread lacks a rollout file until then.
func Rename(dir, threadID, name string) error {
	return withAppServer(dir, nil, func(a *appServer) error {
		return rename(a, threadID, name)
	})
}

func rename(a *appServer, threadID, name string) error {
	return a.call("thread/name/set", map[string]string{"threadId": threadID, "name": name}, nil)
}
