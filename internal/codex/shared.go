package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

// sessionVars are the variables that a session's approval server and shell
// commands need. A thread in Codex's shared server runs them with the
// server's environment, so the session's flags set them.
func sessionVars(l agent.Launch) map[string]string {
	vars := map[string]string{}
	for _, entry := range l.Env {
		if name, value, ok := strings.Cut(entry, "="); ok {
			vars[name] = value
		}
	}
	maps.Copy(vars, map[string]string{
		runner.AgentEnv:        l.Endpoint,
		runner.SessionTokenEnv: l.Token,
		runner.ModeEnv:         l.Mode,
		runner.WorktreeEnv:     l.Worktree,
		runner.ProgramEnv:      filepath.ToSlash(l.Self),
	})
	return vars
}

// approvalsReviewer is the setting that --approve-for-me adds to
// approveForMe. Codex refuses --approve-for-me on a remote resume, so the
// thread's settings carry all three.
var approvalsReviewer = []string{"-c", `approvals_reviewer="auto_review"`}

// sharedStart turns on remote control in Codex's background server, and
// returns the start of a session that runs its thread there.
func sharedStart(l agent.Launch, set flagSet) (agent.Start, error) {
	own := set.own
	options := sessionOptions(l)
	if slices.Contains(options, "--approve-for-me") {
		own = slices.Concat(own, approvalsReviewer)
	}
	// The first turn starts before the TUI, so the thread carries the model.
	if model := modelOption(options); model != "" {
		own = slices.Concat(own, []string{"-c", "model=" + quote(model)})
	}
	config, err := threadConfig(slices.Concat(own, set.added, set.trust))
	if err != nil {
		return agent.Start{}, err
	}
	if set.workspace != nil {
		config["sandbox_mode"] = "workspace-write"
		config["sandbox_workspace_write"] = set.workspace
	}
	pid, err := startRemoteControl()
	if err != nil {
		return agent.Start{}, err
	}
	tui := tuiArgs(l.Argv[0], options)
	var prompt string
	if l.Resume == "" {
		prompt, _ = firstPrompt(l.Argv)
	}
	return agent.Start{ServerPID: pid, Open: func() ([]string, string, func(), error) {
		t, err := openThread(l.Worktree, l.Root, l.Resume, prompt, config)
		if err != nil {
			return nil, "", nil, err
		}
		return slices.Insert(slices.Clone(tui), 2, t.id), t.id, t.leave, nil
	}}, nil
}

// sessionOptions returns the options in l.Argv after the program: every
// word but the first prompt, which a resumed session lacks.
func sessionOptions(l agent.Launch) []string {
	if l.Resume != "" {
		return l.Argv[1:]
	}
	return l.Argv[1 : len(l.Argv)-1]
}

func (b base) threadWorkspace(folders []string) map[string]any {
	if b.parent != ":workspace" {
		return nil
	}
	return map[string]any{
		"writable_roots":         slices.Concat(b.roots, folders),
		"network_access":         b.network,
		"exclude_tmpdir_env_var": b.excludeTmp,
		"exclude_slash_tmp":      b.excludeSlashTmp,
	}
}

// valueOptions are the Codex options that take a value in the next word.
var valueOptions = []string{"-c", "--config", "-p", "--profile", "-m", "--model", "-s", "--sandbox", "-a", "--ask-for-approval", "-C", "--cd", "-i", "--image", "--enable", "--disable", "--local-provider", "--remote", "--add-dir"}

// firstPrompt returns the first prompt, which Args puts last in argv, and
// whether argv holds one.
func firstPrompt(argv []string) (string, bool) {
	if len(argv) < 2 {
		return "", false
	}
	last := argv[len(argv)-1]
	if strings.HasPrefix(last, "-") || len(argv) > 2 && slices.Contains(valueOptions, argv[len(argv)-2]) {
		return "", false
	}
	return last, true
}

// startRemoteControl starts Codex's background server when it isn't
// running, turns remote control on, and returns the server's process.
func startRemoteControl() (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := command(ctx, []string{Program, "remote-control", "start"}).CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("codex remote-control start: %w: %s", err, strings.TrimSpace(string(out)))
	}
	pid, err := serverPID()
	if err != nil {
		return 0, fmt.Errorf("finding Codex's background server after codex remote-control start, which printed %q: %w", strings.TrimSpace(string(out)), err)
	}
	return pid, nil
}

// serverPID reads the process of Codex's background server from the record
// that Codex keeps in its home folder. codex app-server daemon version
// leaves the process out.
func serverPID() (int, error) {
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		dir, err := os.UserHomeDir()
		if err != nil {
			return 0, err
		}
		home = filepath.Join(dir, ".codex")
	}
	path := filepath.Join(home, "app-server-daemon", "daemon.pid")
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	var record struct{ PID int }
	if err := json.Unmarshal(data, &record); err != nil || record.PID <= 0 {
		return 0, fmt.Errorf("%s lacks a process ID: %q", path, strings.TrimSpace(string(data)))
	}
	return record.PID, nil
}

// threadConfig turns flags into thread/start's config object, as Codex
// applies each -c flag: the key split at each dot, and the value read as
// TOML, or kept as a string when it isn't TOML. --enable and --disable set
// a feature. A later table merges into an earlier one.
func threadConfig(flags []string) (map[string]any, error) {
	config := map[string]any{}
	for i := 0; i < len(flags); i++ {
		option, value, inline := strings.Cut(flags[i], "=")
		if !inline {
			if i+1 >= len(flags) {
				return nil, fmt.Errorf("%s needs a value", option)
			}
			i++
			value = flags[i]
		}
		var key string
		var v any
		switch option {
		case "-c", "--config":
			k, raw, ok := strings.Cut(value, "=")
			if !ok {
				return nil, fmt.Errorf("the Codex setting %s lacks a value", value)
			}
			key, v = strings.TrimSpace(k), parseSetting(strings.TrimSpace(raw))
		case "--enable", "--disable":
			key, v = "features."+value, option == "--enable"
		default:
			return nil, fmt.Errorf("the Codex option %s doesn't change a thread's settings", option)
		}
		setPath(config, strings.Split(key, "."), v)
	}
	return config, nil
}

func parseSetting(raw string) any {
	var doc map[string]any
	if _, err := toml.Decode("value = "+raw, &doc); err != nil {
		return raw
	}
	return doc["value"]
}

// setPath puts v at path in table. A table merges into a table that path
// already holds, and any other value replaces it.
func setPath(table map[string]any, path []string, v any) {
	for _, key := range path[:len(path)-1] {
		next, ok := table[key].(map[string]any)
		if !ok {
			next = map[string]any{}
			table[key] = next
		}
		table = next
	}
	last := path[len(path)-1]
	old, isTable := table[last].(map[string]any)
	add, addsTable := v.(map[string]any)
	if !isTable || !addsTable {
		table[last] = v
		return
	}
	for k, value := range add {
		setPath(old, []string{k}, value)
	}
}

// modelOption returns the value of the last -m or --model option in
// options, or "".
func modelOption(options []string) string {
	model := ""
	for i := 0; i < len(options); i++ {
		option, value, inline := strings.Cut(options[i], "=")
		if !inline && slices.Contains(valueOptions, option) {
			i++
			if i < len(options) {
				value = options[i]
			}
		}
		if option == "-m" || option == "--model" {
			model = value
		}
	}
	return model
}

// tuiArgs is the command line of the TUI that program runs to join the
// session's thread in Codex's default control socket, before the thread's
// ID is inserted after resume. The thread already holds the session's
// settings and model, so the TUI keeps only the other options, and the
// title setting of a named session.
func tuiArgs(program string, options []string) []string {
	tui := []string{program, "resume", "--remote", "unix://"}
	titled := false
	for i := 0; i < len(options); i++ {
		option, value, inline := strings.Cut(options[i], "=")
		switch option {
		case "--approve-for-me", "--no-daemon":
		case "-c", "--config", "--enable", "--disable", "-m", "--model":
			if !inline && i+1 < len(options) {
				i++
				value = options[i]
			}
			titled = titled || value == "tui.terminal_title=[]"
		default:
			tui = append(tui, options[i])
		}
	}
	if titled {
		tui = append(tui, "-c", "tui.terminal_title=[]")
	}
	return tui
}

// thread is a session's thread in Codex's shared server. The connection
// stays subscribed until the TUI exits, because a loaded thread without
// subscribers restarts with the settings of the next client that joins it.
type thread struct {
	id      string
	proxy   *exec.Cmd
	in      io.Closer
	enc     *json.Encoder
	mu      sync.Mutex
	next    int
	running string
	replies chan int
	done    chan struct{}
}

// setupWait is how long a session waits for its thread and first turn to
// start.
const setupWait = time.Minute

// errLate is the error of a thread whose first turn started after
// setupWait, when the proxy had already ended.
var errLate = errors.New("codex app-server proxy: the thread started after the one-minute deadline, which ended the proxy")

// openThread starts a thread through codex app-server proxy, as
// startThread describes, or with resume, a thread's ID, resumes that thread
// as resumeThread describes.
func openThread(dir, root, resume, prompt string, config map[string]any) (t *thread, err error) {
	proxy := command(context.Background(), []string{Program, "app-server", "proxy"})
	proxy.Dir = dir
	in, err := proxy.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := proxy.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var diagnostic strings.Builder
	proxy.Stderr = &diagnostic
	if err := proxy.Start(); err != nil {
		return nil, err
	}
	defer func() {
		if err == nil {
			return
		}
		in.Close()
		_ = proxy.Process.Kill()
		_ = proxy.Wait()
		if diagnostic.Len() > 0 {
			err = fmt.Errorf("%w (%s)", err, strings.TrimSpace(diagnostic.String()))
		}
	}()
	// A server that never answers would hold the session before its TUI.
	deadline := time.AfterFunc(setupWait, func() { _ = proxy.Process.Kill() })
	defer func() {
		if !deadline.Stop() && err != nil && !errors.Is(err, errLate) {
			err = fmt.Errorf("codex app-server proxy: no reply within a minute: %w", err)
		}
	}()
	r, w, err := proxyMessages(out, in)
	if err != nil {
		return nil, err
	}
	a, err := newAppServer(r, w)
	if err != nil {
		return nil, err
	}
	var id, turn string
	if resume != "" {
		id, err = resumeThread(a, resume, dir, config)
	} else {
		id, turn, err = startThread(a, dir, root, prompt, config)
	}
	if err != nil {
		return nil, err
	}
	if !deadline.Stop() {
		return nil, errLate
	}
	t = &thread{id: id, proxy: proxy, in: in, enc: a.enc, next: a.next, running: turn, replies: make(chan int, 16), done: make(chan struct{})}
	go t.read(a.dec)
	return t, nil
}

// startThread starts a thread in dir, in the Codex project of root, the
// repository's main worktree, with config. It starts the thread's first
// turn with prompt, because Codex can't resume a thread before its first
// message. It returns the IDs of the thread and the turn.
func startThread(a *appServer, dir, root, prompt string, config map[string]any) (threadID, turnID string, err error) {
	project, err := repositoryProject(a, root)
	if err != nil {
		return "", "", err
	}
	var started struct {
		Thread struct {
			ID        string
			ProjectID string
		}
	}
	if err := a.call("thread/start", map[string]any{"cwd": dir, "config": config, "projectId": project}, &started); err != nil {
		return "", "", err
	}
	if started.Thread.ID == "" {
		return "", "", errors.New("codex thread/start: the reply lacks a thread ID")
	}
	if started.Thread.ProjectID != project {
		return "", "", fmt.Errorf("codex thread/start put the thread in the project %q instead of %q, the Codex project of %s", started.Thread.ProjectID, project, root)
	}
	var turn struct{ Turn struct{ ID string } }
	input := []map[string]string{{"type": "text", "text": prompt}}
	if err := a.call("turn/start", map[string]any{"threadId": started.Thread.ID, "input": input}, &turn); err != nil {
		return "", "", err
	}
	return started.Thread.ID, turn.Turn.ID, nil
}

// resumeThread loads the thread id in dir with config, the session's
// settings, so the thread runs the session's hooks and MCP server. The
// thread keeps its project and its turns, which the reply leaves out.
func resumeThread(a *appServer, id, dir string, config map[string]any) (string, error) {
	var resumed struct{ Thread struct{ ID string } }
	if err := a.call("thread/resume", map[string]any{"threadId": id, "cwd": dir, "config": config, "excludeTurns": true}, &resumed); err != nil {
		return "", err
	}
	if resumed.Thread.ID != id {
		return "", fmt.Errorf("codex thread/resume returned the thread %q instead of %q", resumed.Thread.ID, id)
	}
	return id, nil
}

// read follows the thread's turns, and passes on the ID of each reply,
// until the proxy closes.
func (t *thread) read(dec *json.Decoder) {
	defer close(t.done)
	for {
		var m struct {
			ID     *int
			Method string
			Params struct {
				ThreadID string
				Turn     struct{ ID string }
			}
		}
		if dec.Decode(&m) != nil {
			return
		}
		switch {
		case m.Method == "" && m.ID != nil:
			select {
			case t.replies <- *m.ID:
			default:
			}
		case m.Params.ThreadID != t.id:
		case m.Method == "turn/started":
			t.mu.Lock()
			t.running = m.Params.Turn.ID
			t.mu.Unlock()
		case m.Method == "turn/completed":
			t.mu.Lock()
			if t.running == m.Params.Turn.ID {
				t.running = ""
			}
			t.mu.Unlock()
		}
	}
}

// leave interrupts the thread's running turn, unsubscribes from the
// thread, and closes the proxy.
func (t *thread) leave() {
	t.mu.Lock()
	running := t.running
	t.mu.Unlock()
	if running != "" {
		t.request("turn/interrupt", map[string]string{"threadId": t.id, "turnId": running})
	}
	t.request("thread/unsubscribe", map[string]string{"threadId": t.id})
	t.in.Close()
	select {
	case <-t.done:
	case <-time.After(5 * time.Second):
		_ = t.proxy.Process.Kill()
	}
	_ = t.proxy.Wait()
}

// request sends a call and waits a few seconds for its reply.
func (t *thread) request(method string, params any) {
	t.next++
	id := t.next
	if t.enc.Encode(map[string]any{"method": method, "id": id, "params": params}) != nil {
		return
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case got := <-t.replies:
			if got == id {
				return
			}
		case <-t.done:
			return
		case <-deadline:
			return
		}
	}
}
