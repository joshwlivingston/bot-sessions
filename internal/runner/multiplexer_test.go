package runner

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// recorder is a Multiplexer whose tmux calls are recorded instead of run.
func recorder(out string) (Multiplexer, *[][]string) {
	var calls [][]string
	m := Multiplexer{run: func(args ...string) ([]byte, error) {
		calls = append(calls, args)
		return []byte(out), nil
	}, sleep: func(time.Duration) {}}
	return m, &calls
}

func TestStartArgs(t *testing.T) {
	t.Parallel()
	options := map[string]string{"root": `C:\app`, "mode": "plan", "error": ""}
	got := startArgs("windows", "app#12", `C:\w\12`, []string{`C:\bin\bot-sessions.exe`, "session", "a;"}, options)
	want := []string{"new-session", "-d", "-s", "app#12", "-c", `C:\w\12`, "--", `C:\bin\bot-sessions.exe`, "session", "a;",
		";", "set-option", "-t", "=app#12", "-u", "@bot-sessions-error",
		";", "set-option", "-t", "=app#12", "@bot-sessions-mode", "plan",
		";", "set-option", "-t", "=app#12", "@bot-sessions-root", `C:\app`}
	if !slices.Equal(got, want) {
		t.Errorf("startArgs on Windows = %q, want %q", got, want)
	}
	got = startArgs("linux", "app#12", "/w/12", []string{"/bin/bot-sessions", "a;", "b; c"}, nil)
	want = []string{"new-session", "-d", "-s", "app#12", "-c", "/w/12", "--", "/bin/bot-sessions", `a\;`, "b; c"}
	if !slices.Equal(got, want) {
		t.Errorf("startArgs on Linux = %q, want %q", got, want)
	}
}

func TestStartResolvesTheProgram(t *testing.T) {
	t.Parallel()
	m, calls := recorder("")
	program := "go"
	if err := m.Start(Spec{Name: "app#12", Dir: ".", Argv: []string{program, "version"}}); err != nil {
		t.Fatal(err)
	}
	path, err := exec.LookPath(program)
	if err != nil {
		t.Fatal(err)
	}
	args := (*calls)[0]
	if i := slices.Index(args, "--"); i < 0 || !strings.EqualFold(args[i+1], path) || args[i+2] != "version" {
		t.Errorf("Start ran tmux %q, want %s by its full path", args, program)
	}
	if !slices.Contains(args, "-d") {
		t.Errorf("Start ran tmux %q, want a detached session", args)
	}
	if err := m.Start(Spec{Name: "app#12", Argv: []string{"bot-sessions-missing-program"}}); err == nil {
		t.Error("Start with a missing program succeeded")
	}
}

func TestSetKillAttach(t *testing.T) {
	m, calls := recorder("")
	if err := m.Set("app#12", map[string]string{"ready": "", "next": `["build"]`}); err != nil {
		t.Fatal(err)
	}
	if err := m.Kill("app#12"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX", "")
	if err := m.Attach("app#12"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX", "/tmp/tmux-1/default,1,0")
	if err := m.Attach("app#12"); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"set-option", "-t", "=app#12", "@bot-sessions-next", `["build"]`, ";", "set-option", "-t", "=app#12", "-u", "@bot-sessions-ready"},
		{"kill-session", "-t", "=app#12"},
		{"attach-session", "-t", "=app#12"},
		{"switch-client", "-t", "=app#12"},
	}
	if !slices.EqualFunc(*calls, want, slices.Equal[[]string]) {
		t.Errorf("tmux calls = %q, want %q", *calls, want)
	}
}

func TestCaptureAndSend(t *testing.T) {
	m, calls := recorder("  first\r\n\r\n second\r\n")
	if got, err := m.Capture("app#1"); err != nil || got != "  first\n\n second\n" {
		t.Fatalf("Capture = %q, %v", got, err)
	}
	if err := m.Send("app#1", []byte("é;\r\x1b[A")); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"capture-pane", "-p", "-t", "=app#1"},
		{"send-keys", "-t", "=app#1", "-H", "c3", "a9", "3b", "0d", "1b", "5b", "41"},
	}
	if !slices.EqualFunc(*calls, want, slices.Equal[[]string]) {
		t.Errorf("tmux calls = %q, want %q", *calls, want)
	}
}

func TestSendPaste(t *testing.T) {
	input := []byte(strings.Repeat("ab;\r", 3000) + "end")
	m, calls := recorder("")
	if err := m.Send("pane", input); err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	for _, args := range *calls {
		got.WriteString(strings.Join(args[4:], ""))
	}
	if got.String() != fmt.Sprintf("%x", input) {
		t.Error("the paste changed in transit")
	}
	fail := errors.New("pane closed")
	count := 0
	m.run = func(...string) ([]byte, error) {
		count++
		if count == 2 {
			return nil, fail
		}
		return nil, nil
	}
	if err := m.Send("pane", input); !errors.Is(err, fail) || count != 2 {
		t.Errorf("Send made %d calls and returned %v, want two calls and %v", count, err, fail)
	}
}

func TestInterrupt(t *testing.T) {
	t.Parallel()
	ctrlC := []string{"send-keys", "-t", "=app#12", "-H", "03"}
	m, calls := recorder("")
	pid, _ := startHelper(t, "sleep")
	if err := m.Interrupt("app#12", pid, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(*calls, [][]string{ctrlC, ctrlC}, slices.Equal[[]string]) {
		t.Errorf("Interrupt of a running process ran %q, want two Ctrl+C", *calls)
	}
	m, calls = recorder("")
	// Alive rejects PID 0.
	if err := m.Interrupt("app#12", 0, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(*calls, [][]string{ctrlC}, slices.Equal[[]string]) {
		t.Errorf("Interrupt of an exited process ran %q, want one Ctrl+C", *calls)
	}
}

func TestParseList(t *testing.T) {
	t.Parallel()
	root := "/r/app"
	if runtime.GOOS == "windows" {
		root = `C:\r\app`
	}
	out := strings.Join([]string{
		"app#12\t41\t0\t" + root + "\tbuild\t" + `"line one\nline two"`,
		"app#draft-1\t42\t1\t" + root + "\tdraft\t",
		"other#3\t43\t0\t/r/other\tplan\t",
		"mine\t44\t0\t\t\t",
		// psmux drops the trailing empty fields.
		"app#14\t45\t0\t" + root + "\tplan",
		"",
	}, "\n")
	got := parseList(out, root, []string{RootOption, "mode", "error"})
	want := []Info{
		{Name: "app#12", PanePID: 41, Options: map[string]string{"root": root, "mode": "build", "error": "line one\nline two"}},
		{Name: "app#draft-1", PanePID: 42, Dead: true, Options: map[string]string{"root": root, "mode": "draft"}},
		{Name: "app#14", PanePID: 45, Options: map[string]string{"root": root, "mode": "plan"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseList = %+v, want %+v", got, want)
	}
	if all := parseList(out, "", []string{RootOption, "mode", "error"}); len(all) != 5 {
		t.Errorf("parseList of every root = %+v, want 5 sessions", all)
	}
}

func TestListWithoutServer(t *testing.T) {
	t.Parallel()
	m := Multiplexer{run: func(args ...string) ([]byte, error) {
		return []byte("no server running on /tmp/tmux-1/default"), &exec.ExitError{}
	}}
	if got, err := m.List("/r"); err != nil || len(got) != 0 {
		t.Errorf("List without a server = %v, %v, want none", got, err)
	}
	m.run = func(args ...string) ([]byte, error) { return []byte("unknown flag"), &exec.ExitError{} }
	if _, err := m.List("/r"); err == nil {
		t.Error("List with a failing tmux succeeded")
	}
}

func TestEncodeValue(t *testing.T) {
	t.Parallel()
	for _, v := range []string{`C:\app`, "a\tb", "line\nline", `"quoted"`, `["a","b"]`, "", "ends in;"} {
		if got := decodeValue(encodeValue(v)); got != v {
			t.Errorf("decodeValue(encodeValue(%q)) = %q", v, got)
		}
		if strings.ContainsAny(encodeValue(v), "\t\n") || strings.HasSuffix(encodeValue(v), ";") {
			t.Errorf("encodeValue(%q) = %q, which holds a tab or newline or ends in ;", v, encodeValue(v))
		}
	}
	if got := encodeValue(`C:\app`); got != `C:\app` {
		t.Errorf("encodeValue of a path = %q, want it unchanged", got)
	}
}

func TestSessionName(t *testing.T) {
	t.Parallel()
	taken := []Info{{Name: "app#12"}, {Name: "app#12-2"}}
	for _, tt := range []struct{ root, label, want string }{
		{"/r/app", "12", "app#12-3"},
		{"/r/app", "14", "app#14"},
		{"/r/app", "draft-1", "app#draft-1"},
		{"/r/example.com", "12", "example_com#12"},
	} {
		if got := SessionName(tt.root, tt.label, taken); got != tt.want {
			t.Errorf("SessionName(%q, %q) = %q, want %q", tt.root, tt.label, got, tt.want)
		}
	}
}

// TestMultiplexer starts, lists, sets an option on, interrupts and kills a
// real session on a tmux server of its own.
func TestMultiplexer(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is missing")
	}
	m := Multiplexer{Fields: []string{"mode"}, Socket: "bot-sessions-test-" + strconv.Itoa(os.Getpid())}
	t.Cleanup(func() { _, _ = m.tmux("kill-server") })
	root := t.TempDir()
	argv := []string{"sleep", "60"}
	if runtime.GOOS == "windows" {
		argv = []string{"ping", "-n", "60", "127.0.0.1"}
	}
	name := SessionName(root, "12", nil)
	if err := m.Start(Spec{Name: name, Dir: root, Argv: argv, Options: map[string]string{RootOption: root, "mode": "plan"}}); err != nil {
		t.Fatal(err)
	}
	list := func() []Info {
		t.Helper()
		infos, err := m.List(root)
		if err != nil {
			t.Fatal(err)
		}
		return infos
	}
	infos := list()
	if len(infos) != 1 || infos[0].Name != name || infos[0].Options["mode"] != "plan" || !Alive(infos[0].PanePID, time.Time{}) {
		t.Fatalf("List after Start = %+v, want %s in mode plan with a running pane", infos, name)
	}
	if others, err := m.List(t.TempDir()); err != nil || len(others) != 0 {
		t.Errorf("List of another root = %+v, %v, want none", others, err)
	}
	if err := m.Set(name, map[string]string{"mode": "build"}); err != nil {
		t.Fatal(err)
	}
	if got := list(); len(got) != 1 || got[0].Options["mode"] != "build" {
		t.Errorf("List after Set = %+v, want mode build", got)
	}
	pid := infos[0].PanePID
	if err := m.Interrupt(name, pid, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := WaitDead(pid, time.Time{}, 5*time.Second); err != nil {
		t.Errorf("Interrupt: %v", err)
	}
	// Ctrl+C may end the session with its process, so a second session
	// covers Kill.
	name = SessionName(root, "14", list())
	if err := m.Start(Spec{Name: name, Dir: root, Argv: argv, Options: map[string]string{RootOption: root}}); err != nil {
		t.Fatal(err)
	}
	if err := m.Kill(name); err != nil {
		t.Fatal(err)
	}
	if got := list(); slices.ContainsFunc(got, func(i Info) bool { return i.Name == name }) {
		t.Errorf("List after Kill = %+v, want %s gone", got, name)
	}

	target := SessionName(root, "1", nil)
	other := SessionName(root, "10", nil)
	waitFor := func(name, text string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			screen, err := m.Capture(name)
			if err == nil && strings.Contains(screen, text) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("Capture(%s) = %q, %v, want %q", name, screen, err, text)
			}
		}
	}
	for _, pane := range []string{target, other} {
		if err := m.Start(Spec{Name: pane, Dir: root, Argv: []string{os.Args[0], "pane-input"}}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = m.Kill(pane) })
		waitFor(pane, "ready")
	}
	input := "é;\r\x1b[A"
	if err := m.Send(target, []byte(input)); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		input = strings.ReplaceAll(input, "\r", "\n")
	}
	waitFor(target, fmt.Sprintf("  bytes %x", input))
	if screen, err := m.Capture(other); err != nil || !strings.Contains(screen, "ready") || strings.Contains(screen, "bytes") {
		t.Errorf("other pane = %q, %v, want only ready", screen, err)
	}
}

func TestTmuxEnvStopsPsmuxsSpareServer(t *testing.T) {
	t.Setenv(ModeEnv, "build")
	env := tmuxEnv()
	if !slices.Contains(env, "PSMUX_NO_WARM=1") || slices.Contains(env, ModeEnv+"=build") {
		t.Errorf("tmuxEnv = %q, want PSMUX_NO_WARM=1 and no session variables", env)
	}
}
