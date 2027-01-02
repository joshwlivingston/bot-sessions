package runner

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// OptionPrefix starts the name of each tmux user option that bot-sessions
// sets on a session.
const OptionPrefix = "@bot-sessions-"

// RemainOnExit names the tmux option that keeps a session after its
// process exits. Set sets it under its own name, without OptionPrefix.
const RemainOnExit = "remain-on-exit"

// RootOption names the main worktree that a session belongs to. List keeps
// only the sessions of one main worktree.
const RootOption = "root"

// Spec is one session to start: its multiplexer session's name, its working
// folder, the command line it runs, and its user options by name, without
// OptionPrefix.
type Spec struct {
	Name    string
	Dir     string
	Argv    []string
	Options map[string]string
}

// Info is one running multiplexer session. PanePID is the process that the
// session started. Dead is true when that process has exited and the pane
// stays, as remain-on-exit keeps it. Options holds the user options that the
// runner reads, by name without OptionPrefix.
type Info struct {
	Name    string
	PanePID int
	Dead    bool
	Options map[string]string
}

// Multiplexer runs each session in its own tmux session. On Windows, psmux
// installs a tmux command that accepts the same commands.
type Multiplexer struct {
	// KillWait is how long End waits for a process to end. Zero means
	// DefaultKillWait.
	KillWait time.Duration
	// Fields names the user options that List reads, without OptionPrefix,
	// beside RootOption.
	Fields []string
	// Socket names a tmux server of its own, as tmux -L does. Empty means
	// the default server.
	Socket string
	// run runs tmux with args and returns its combined output. Tests replace
	// it. nil runs tmux.
	run func(args ...string) ([]byte, error)
	// sleep waits between the two Ctrl+C that Interrupt sends. nil means
	// time.Sleep.
	sleep func(time.Duration)
}

// interruptGap is how long Interrupt waits before it sends a second Ctrl+C.
const interruptGap = 300 * time.Millisecond

func (m Multiplexer) tmux(args ...string) ([]byte, error) {
	if m.Socket != "" {
		args = append([]string{"-L", m.Socket}, args...)
	}
	if m.run != nil {
		return m.run(args...)
	}
	cmd := exec.Command("tmux", args...)
	cmd.Env = tmuxEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("tmux %s: %v: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// tmuxEnv is the environment of each tmux call. The server that the first
// call starts passes its environment to every session. psmux otherwise
// starts a spare server that keeps the last session's folder open, which
// blocks the worktree's removal on Windows. tmux ignores the variable.
func tmuxEnv() []string {
	return append(OutsideSession(), "PSMUX_NO_WARM=1")
}

// Start starts spec's command in a new detached session, which leaves focus
// where it was, and sets its user options in the same tmux call.
func (m Multiplexer) Start(spec Spec) error {
	argv := slices.Clone(spec.Argv)
	if len(argv) == 0 {
		return errors.New("starting a session without a command")
	}
	// psmux fails to start a program by its bare name when a .cmd or .exe
	// file holds it.
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	argv[0] = path
	_, err = m.tmux(startArgs(runtime.GOOS, spec.Name, spec.Dir, argv, spec.Options)...)
	return err
}

// startArgs is the tmux command line that starts a session and sets its
// options. tmux ends a command at an argument that ends in ;, unless \
// comes before the ;. psmux ends a command only at a bare ;, and keeps the
// \.
func startArgs(goos, name, dir string, argv []string, options map[string]string) []string {
	args := []string{"new-session", "-d", "-s", name, "-c", dir, "--"}
	for _, a := range argv {
		if goos != "windows" && strings.HasSuffix(a, ";") {
			a = strings.TrimSuffix(a, ";") + `\;`
		}
		args = append(args, a)
	}
	for _, set := range setArgs(name, options) {
		args = append(append(args, ";"), set...)
	}
	return args
}

// setArgs is one set-option command for each option, in name order. An
// empty value unsets the option.
func setArgs(name string, options map[string]string) [][]string {
	var sets [][]string
	keys := make([]string, 0, len(options))
	for k := range options {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if k == RemainOnExit {
			sets = append(sets, []string{"set-option", "-t", "=" + name, RemainOnExit, options[k]})
			continue
		}
		if options[k] == "" {
			sets = append(sets, []string{"set-option", "-t", "=" + name, "-u", OptionPrefix + k})
			continue
		}
		sets = append(sets, []string{"set-option", "-t", "=" + name, OptionPrefix + k, encodeValue(options[k])})
	}
	return sets
}

// encodeValue quotes a value that holds a control character, because List
// reads one session per line, with fields split by tabs. tmux ends a command
// at an argument that ends in ;, so such a value is quoted too. A value that
// starts with " is quoted, so decodeValue can tell it apart.
func encodeValue(v string) string {
	if strings.HasPrefix(v, `"`) || strings.HasSuffix(v, ";") || strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return strconv.Quote(v)
	}
	return v
}

func decodeValue(v string) string {
	if strings.HasPrefix(v, `"`) {
		if u, err := strconv.Unquote(v); err == nil {
			return u
		}
	}
	return v
}

// Set sets options on the session named name, in one tmux call. An empty
// value unsets its option.
func (m Multiplexer) Set(name string, options map[string]string) error {
	var args []string
	for i, set := range setArgs(name, options) {
		if i > 0 {
			args = append(args, ";")
		}
		args = append(args, set...)
	}
	if len(args) == 0 {
		return nil
	}
	_, err := m.tmux(args...)
	return err
}

// List lists the sessions whose RootOption names root, or every session on
// the server when root is "". A missing tmux server has no sessions.
func (m Multiplexer) List(root string) ([]Info, error) {
	fields := append([]string{RootOption}, m.Fields...)
	format := []string{"#{session_name}", "#{pane_pid}", "#{pane_dead}"}
	for _, f := range fields {
		format = append(format, "#{"+OptionPrefix+f+"}")
	}
	out, err := m.tmux("list-sessions", "-F", strings.Join(format, "\t"))
	if err != nil {
		if noServer(string(out)) {
			return nil, nil
		}
		return nil, err
	}
	return parseList(string(out), root, fields), nil
}

// noServer reports whether tmux's output says that its server isn't
// running. tmux prints "no server running" or "error connecting to", and
// psmux prints "no server running".
func noServer(out string) bool {
	return strings.Contains(out, "no server running") || strings.Contains(out, "error connecting to")
}

// parseList reads list-sessions output in List's format, and keeps the
// sessions of root. psmux drops a line's trailing empty fields, so a short
// line's missing fields are empty.
func parseList(out, root string, fields []string) []Info {
	var infos []Info
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) < 3 || len(parts) > 3+len(fields) {
			continue
		}
		parts = append(parts, make([]string, 3+len(fields)-len(parts))...)
		info := Info{Name: parts[0], Dead: parts[2] == "1", Options: map[string]string{}}
		info.PanePID, _ = strconv.Atoi(parts[1])
		for i, f := range fields {
			if v := decodeValue(parts[3+i]); v != "" {
				info.Options[f] = v
			}
		}
		if root != "" && !samePath(info.Options[RootOption], root) {
			continue
		}
		infos = append(infos, info)
	}
	return infos
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func (m Multiplexer) Capture(name string) (string, error) {
	out, err := m.tmux("capture-pane", "-p", "-t", "="+name)
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(string(out), "\r\n", "\n"), nil
}

func (m Multiplexer) Send(name string, input []byte) error {
	// Hex keeps punctuation out of tmux's command parser. Bound each
	// command line even when the terminal delivers a large paste.
	for batch := range slices.Chunk(input, 1024) {
		args := []string{"send-keys", "-t", "=" + name, "-H"}
		for _, b := range batch {
			args = append(args, fmt.Sprintf("%02x", b))
		}
		if _, err := m.tmux(args...); err != nil {
			return err
		}
	}
	return nil
}

// Interrupt sends Ctrl+C to the session named name. Claude Code exits on
// the second Ctrl+C, which goes only while pid still runs: once Claude Code
// exits, its wrapper runs git, which a second Ctrl+C would end.
func (m Multiplexer) Interrupt(name string, pid int, started time.Time) error {
	sleep := m.sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	for i := 0; i < 2; i++ {
		if i > 0 {
			sleep(interruptGap)
			if !Alive(pid, started) {
				return nil
			}
		}
		if err := m.Send(name, []byte{3}); err != nil {
			return err
		}
	}
	return nil
}

// Kill ends the session named name and the process that it started.
func (m Multiplexer) Kill(name string) error {
	_, err := m.tmux("kill-session", "-t", "="+name)
	return err
}

// Attach shows the session named name in this terminal. Inside tmux, the
// current client switches to it.
func (m Multiplexer) Attach(name string) error {
	args := attachArgs(name, os.Getenv("TMUX") != "")
	if m.Socket != "" {
		args = append([]string{"-L", m.Socket}, args...)
	}
	if m.run != nil {
		_, err := m.run(args...)
		return err
	}
	cmd := exec.Command("tmux", args...)
	cmd.Env = tmuxEnv()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("tmux %s: %v", args[0], err)
	}
	return nil
}

func attachArgs(name string, inTmux bool) []string {
	if inTmux {
		return []string{"switch-client", "-t", "=" + name}
	}
	return []string{"attach-session", "-t", "=" + name}
}

// SessionName is the name of a new session for label, such as 105 or
// draft-1, under root, the main worktree: the main worktree's folder name, #
// and label. tmux turns . and : in a session's name into _, so the name
// holds _ in their place. When a session in taken holds the name, as one
// that the new session replaces or another repository's session with the
// same folder name does, the name gets -2, -3 and so on.
func SessionName(root, label string, taken []Info) string {
	base := strings.NewReplacer(".", "_", ":", "_").Replace(filepath.Base(root)) + "#" + label
	name := base
	for n := 2; slices.ContainsFunc(taken, func(i Info) bool { return i.Name == name }); n++ {
		name = base + "-" + strconv.Itoa(n)
	}
	return name
}
