package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func tuiInfo(root, name string, n int, mode string) runner.Info {
	s := session.Session{Issue: n, Mode: mode, Worktree: filepath.Join(root, name), WrapperPID: os.Getpid(), Started: time.Now()}
	options := s.Options()
	options[runner.RootOption] = root
	return runner.Info{Name: name, Options: options}
}

func testTUI(t *testing.T) (*tui, *fakeRunner) {
	t.Helper()
	e := testEnv(t, t.TempDir())
	path := filepath.Join(t.TempDir(), "sessions.json")
	f := fakeRunnerOf(t, e)
	f.file = func() (string, error) { return path, nil }
	e.termWidth = func(io.Writer) int { return 80 }
	e.termHeight = func(io.Writer) int { return 24 }
	v, err := e.newTUI()
	if err != nil {
		t.Fatal(err)
	}
	return v, f
}

func TestTUIList(t *testing.T) {
	v, f := testTUI(t)
	root := newRepo(t)
	other := filepath.Join(t.TempDir(), filepath.Base(root))
	failed := tuiInfo(root, "failed", 4, "build")
	failed.Options["error"] = "failed to start"
	ended := tuiInfo(root, "ended", 5, "review")
	ended.Options["wrapper-pid"] = "-1"
	dead := tuiInfo(root, "dead", 6, "build")
	dead.Dead = true
	f.add(t, tuiInfo(other, "other", 7, "review"), tuiInfo(root, "app", 7, "plan"), tuiInfo(root, "draft-2", 0, "draft"),
		tuiInfo("", "unrelated", 9, "build"), failed, ended, dead)
	rows, err := v.list()
	if err != nil || len(rows) != 3 {
		t.Fatalf("listed %+v, %v", rows, err)
	}
	v.refresh(rows)
	frame := v.frame(512, 24)
	for _, want := range []string{root, other, "#7 plan", "#7 review", "draft-2 draft"} {
		if !strings.Contains(frame, want) {
			t.Errorf("%q lacks %q", frame, want)
		}
	}
	mustGit(t, root, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--allow-empty", "-qm", "init")
	wt := filepath.Join(t.TempDir(), "linked")
	mustGit(t, root, "worktree", "add", "--detach", wt, "HEAD")
	v.e.dir, v.e.callerDirs = wt, []string{wt}
	local, err := v.e.newTUI()
	if err != nil {
		t.Fatal(err)
	}
	rows, err = local.list()
	if err != nil || len(rows) != 2 || rows[0].name != "app" || rows[1].name != "draft-2" {
		t.Fatalf("listed from linked worktree: %+v, %v", rows, err)
	}
}

func TestTUISelection(t *testing.T) {
	v, f := testTUI(t)
	f.add(t, tuiInfo("app", "a", 1, "plan"), tuiInfo("app", "b", 2, "build"), tuiInfo("app", "c", 3, "review"))
	rows, err := v.list()
	if err != nil {
		t.Fatal(err)
	}
	v.refresh(rows)
	v.move(1)
	v.screen = "  first\nsecond\n\n"
	v.refresh(rows[1:])
	if got := v.frame(80, 12); !strings.Contains(got, "> #2 build") || !strings.HasSuffix(got, "  first\r\nsecond") {
		t.Errorf("selection after refresh: %q", got)
	}
	v.move(1)
	v.screen = "old\nnew line"
	if got := v.frame(7, 3); got != "> #3 re\r\nList | \r\ne" {
		t.Errorf("small frame: %q", got)
	}
	v.refresh(nil)
	if got := v.frame(80, 12); !strings.Contains(got, "No running sessions.") || strings.Contains(got, "new line") {
		t.Errorf("empty frame: %q", got)
	}
}

type tuiOutput struct {
	data    bytes.Buffer
	onFrame func(string)
}

func (out *tuiOutput) Write(p []byte) (int, error) {
	if frame, ok := strings.CutPrefix(string(p), clearScreen); ok {
		out.onFrame(frame)
	}
	return out.data.Write(p)
}

func TestTUIWideText(t *testing.T) {
	v, _ := testTUI(t)
	v.rows = []tuiRow{{heading: "日本語", label: "a界b"}}
	v.screen = "é日本"
	if got := v.frame(5, 9); got != "日本\r\n> a界\r\nList \r\né日本" {
		t.Errorf("wide frame: %q", got)
	}
	v.screen = "a界"
	if got := v.frame(1, 3); !strings.HasSuffix(got, "\r\na") {
		t.Errorf("one cell: %q", got)
	}
}

func TestTUIWatch(t *testing.T) {
	v, f := testTUI(t)
	f.add(t, tuiInfo("app", "a", 1, "plan"), tuiInfo("app", "b", 2, "build"))
	unblock := make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	defer release()
	selected := make(chan struct{})
	show := sync.OnceFunc(func() { close(selected) })
	defer show()
	count := 0
	f.capture = func(name string) (string, error) {
		if name == "a" {
			<-unblock
			return "late", nil
		}
		<-selected
		count++
		if count == 1 {
			return "first", nil
		}
		return "second", nil
	}
	input := make(chan string, 2)
	moved := false
	out := &tuiOutput{onFrame: func(frame string) {
		if !moved && strings.Contains(frame, "> #1 plan") {
			moved = true
			input <- strings.Repeat("\x1b[B\x1b[A", 20) + "\x1b[B"
		}
		if strings.Contains(frame, "> #2 build") {
			show()
		}
		if strings.Contains(frame, "first") {
			release()
		}
		if strings.Contains(frame, "second") {
			input <- "q"
		}
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := v.watch(ctx, out, input); err != nil {
		t.Fatal(err)
	}
	got := out.data.String()
	if strings.Contains(got, "late") || !strings.Contains(got, "first") || !strings.Contains(got, "second") || !strings.HasSuffix(got, leaveAltScreen) || !strings.HasPrefix(got, enterAltScreen) || ctx.Err() != nil {
		t.Errorf("watch output: %q", got)
	}
	if len(f.calls) != 0 || len(f.all(t)) != 2 {
		t.Errorf("quit changed sessions: %v", f.calls)
	}
}

func TestTUICaptureLimit(t *testing.T) {
	v, f := testTUI(t)
	f.add(t, tuiInfo("app", "a", 1, "plan"), tuiInfo("app", "b", 2, "plan"), tuiInfo("app", "c", 3, "plan"), tuiInfo("app", "d", 4, "plan"))
	hold := make(chan struct{})
	defer close(hold)
	block := make(chan struct{})
	release := sync.OnceFunc(func() { close(block) })
	defer release()
	started := make(chan string, 10)
	f.capture = func(name string) (string, error) {
		started <- name
		if name == "a" {
			<-hold
		} else {
			<-block
		}
		return "output " + name, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	input := make(chan string, 1)
	stage := 0
	out := &tuiOutput{onFrame: func(frame string) {
		switch {
		case stage < 2 && strings.Contains(frame, []string{"> #1 plan", "> #2 plan"}[stage]):
			select {
			case <-started:
			case <-ctx.Done():
				return
			}
			stage++
			input <- "\x1b[B"
		case stage == 2 && strings.Contains(frame, "> #3 plan"):
			stage++
			input <- "\x1b[B"
		case stage == 3 && strings.Contains(frame, "> #4 plan"):
			select {
			case name := <-started:
				t.Errorf("third capture %s started while two were blocked", name)
			case <-time.After(50 * time.Millisecond):
			}
			stage++
			release()
		case stage == 4 && strings.Contains(frame, "output d"):
			select {
			case name := <-started:
				if name != "d" {
					t.Errorf("next capture = %s, want d", name)
				}
			default:
				t.Error("capture d returned without a start event")
			}
			stage++
			input <- "q"
		}
	}}
	if err := v.watch(ctx, out, input); err != nil || stage != 5 {
		t.Errorf("stage %d: %v, %q", stage, err, out.data.String())
	}
}

func TestTUITyping(t *testing.T) {
	v, f := testTUI(t)
	f.add(t, tuiInfo("app", "a", 1, "plan"), tuiInfo("app", "b", 2, "build"))
	rows, err := v.list()
	if err != nil {
		t.Fatal(err)
	}
	v.refresh(rows)
	for _, data := range []string{"\x1b", "[", "Bi", "é\r\n\x03\x1a1q", "\x1b", "[A\x1b"} {
		if quit, err := v.handle(data); quit || err != nil {
			t.Fatalf("%q: quit %v, %v", data, quit, err)
		}
	}
	if got := v.frame(80, 12); !strings.Contains(got, "Typing | Ctrl+] list") || !strings.Contains(got, "> #2 build") {
		t.Error(got)
	}
	if quit, err := v.handle("\x1dq"); !quit || err != nil || v.typing {
		t.Errorf("Ctrl+] q: quit %v, typing %v, %v", quit, v.typing, err)
	}
	var sent string
	for _, call := range f.calls {
		data, ok := strings.CutPrefix(call, "send b ")
		if !ok {
			t.Fatalf("unexpected call %q", call)
		}
		sent += data
	}
	if sent != "é\r\n\x03\x1a1q\x1b[A\x1b" {
		t.Errorf("sent %q", sent)
	}
}

func TestTUITypingReplacement(t *testing.T) {
	v, f := testTUI(t)
	info := tuiInfo("app", "a", 1, "plan")
	f.add(t, info)
	rows, err := v.list()
	if err != nil {
		t.Fatal(err)
	}
	v.refresh(rows)
	if _, err := v.handle("i"); err != nil {
		t.Fatal(err)
	}
	if err := f.Set("a", map[string]string{"started": time.Now().Add(time.Second).Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	if quit, err := v.handle("input"); quit || err != nil || v.typing || len(f.calls) != 0 {
		t.Errorf("replacement: quit %v, typing %v, calls %q, %v", quit, v.typing, f.calls, err)
	}
	if quit, err := v.handle("input again\x1dq"); !quit || err != nil || v.typing || len(f.calls) != 0 {
		t.Errorf("remaining paste: quit %v, typing %v, calls %q, %v", quit, v.typing, f.calls, err)
	}
}

type duringSend struct {
	runner.Runner
	launch func()
}

func (r duringSend) Send(name string, data []byte) error {
	r.launch()
	return r.Runner.Send(name, data)
}

func TestTUILaunchDuringSend(t *testing.T) {
	e := testEnv(t, newStartRepo(t))
	started := fakeStart(t, e, "linux")
	v, f := testTUI(t)
	v.e.copyDir = e.copyDir
	e.lockTimeout = 0
	f.add(t, tuiInfo("app", "a", 1, "plan"))
	rows, err := v.list()
	if err != nil {
		t.Fatal(err)
	}
	v.refresh(rows)
	v.r = duringSend{f, func() {
		code, _, stderr := runPlanCode(e, "12")
		if code == 0 || !strings.Contains(stderr, "is still locked") || len(*started) != 0 {
			t.Errorf("launch during input: exit %d, %q, starts %v", code, stderr, *started)
		}
	}}
	if _, err := v.handle("ix"); err != nil || len(f.calls) != 1 {
		t.Fatalf("send: %v, %v", f.calls, err)
	}
	if code, _, stderr := runPlanCode(e, "12"); code != 0 || len(*started) != 1 {
		t.Errorf("launch after input: exit %d, %q", code, stderr)
	}
}

func TestTUISendFailure(t *testing.T) {
	v, f := testTUI(t)
	f.add(t, tuiInfo("app", "a", 1, "plan"))
	f.sendErr = errors.New("pane closed")
	input := make(chan string, 1)
	queued := false
	out := &tuiOutput{onFrame: func(frame string) {
		if !queued && strings.Contains(frame, "> #1 plan") {
			queued = true
			input <- "ix"
		}
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := v.watch(ctx, out, input); !errors.Is(err, f.sendErr) || !strings.HasSuffix(out.data.String(), leaveAltScreen) {
		t.Errorf("send error: %v, output: %q", err, out.data.String())
	}
}

const claudeMenu = "Do you want to proceed?\n❯ 1. Yes\n  2. No\nEsc to cancel"
const codexForm = "Type approve SAMPLE to run this command once.\nType approve SAMPLE\n› Type your answer\nenter to submit · esc to cancel"

func TestTUIPermissions(t *testing.T) {
	v, f := testTUI(t)
	b := tuiInfo("beta", "b", 2, "build")
	b.Options["agent"] = "codex"
	f.add(t, tuiInfo("alpha", "a", 1, "plan"), b, tuiInfo("beta", "c", 3, "plan"))
	rows, err := v.list()
	if err != nil {
		t.Fatal(err)
	}
	v.refresh(rows)
	key := func(data string) {
		t.Helper()
		if quit, err := v.handle(data); err != nil || quit {
			t.Fatalf("%q: quit %t, %v", data, quit, err)
		}
	}
	key("n")
	if v.selected().name != "a" {
		t.Error("n moved without a prompt")
	}
	v.observe(rows[0].paneID, claudeMenu)
	v.observe(rows[1].paneID, codexForm)
	if got := v.frame(80, 24); strings.Count(got, "[waiting]") != 2 {
		t.Error(got)
	}
	key("n")
	if v.selected().name != "b" {
		t.Fatalf("n selected %s", v.selected().name)
	}
	v.observe(v.selected(), codexForm)
	key("1")
	key("n")
	if v.selected().name != "a" {
		t.Fatal("n failed to wrap")
	}
	v.observe(v.selected(), claudeMenu)
	if quit, err := v.handle("9q"); err != nil || !quit {
		t.Errorf("unmatched digit followed by q: quit %t, %v", quit, err)
	}
	f.capture = func(string) (string, error) { return "New command\n" + claudeMenu, nil }
	key("12")
	if len(f.calls) != 0 {
		t.Fatalf("form, unmatched digit or stale prompt sent %q", f.calls)
	}
	key("2")
	if len(f.calls) != 1 || f.calls[0] != "send a 2" {
		t.Fatalf("answers %q", f.calls)
	}
	v.observe(v.selected(), claudeMenu)
	f.capture = func(string) (string, error) { return "", errors.New("gone") }
	key("1")
	if len(f.calls) != 1 || strings.Contains(v.frame(80, 24), "#1 plan [waiting]") {
		t.Errorf("failed capture: calls %q, frame %q", f.calls, v.frame(80, 24))
	}
}

func TestTUISelectedRefreshDuringScan(t *testing.T) {
	v, f := testTUI(t)
	f.add(t, tuiInfo("app", "a", 1, "plan"), tuiInfo("app", "b", 2, "plan"), tuiInfo("app", "c", 3, "plan"), tuiInfo("app", "d", 4, "plan"))
	hold := make(chan struct{})
	defer close(hold)
	allowOne := make(chan struct{})
	release := sync.OnceFunc(func() { close(allowOne) })
	defer release()
	first := true
	f.capture = func(name string) (string, error) {
		switch name {
		case "a":
			if first {
				first = false
				return "first", nil
			}
			return "updated", nil
		case "b":
			<-allowOne
		default:
			<-hold
		}
		return "", nil
	}
	input := make(chan string, 1)
	out := &tuiOutput{onFrame: func(frame string) {
		switch {
		case strings.Contains(frame, "updated"):
			input <- "q"
		case strings.Contains(frame, "#2 build"):
			release()
		case strings.Contains(frame, "first"):
			if err := f.Set("b", map[string]string{"mode": "build"}); err != nil {
				t.Fatal(err)
			}
		}
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := v.watch(ctx, out, input); err != nil || ctx.Err() != nil || !strings.Contains(out.data.String(), "updated") {
		t.Errorf("refresh during scan: %v, %q", err, out.data.String())
	}
}

func TestTUIPromptDuringAnswer(t *testing.T) {
	v, f := testTUI(t)
	f.add(t, tuiInfo("app", "a", 1, "plan"), tuiInfo("app", "b", 2, "plan"))
	unblock := make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	defer release()
	first := true
	f.capture = func(name string) (string, error) {
		if name == "b" {
			<-unblock
			if !first {
				return "", nil
			}
			first = false
		}
		return claudeMenu, nil
	}
	stage := 0
	input := make(chan string, 1)
	out := &tuiOutput{onFrame: func(frame string) {
		switch {
		case stage == 0 && strings.Contains(frame, "#1 plan [waiting]"):
			input <- "1"
			stage++
		case stage == 1 && !strings.Contains(frame, "#1 plan [waiting]"):
			release()
			stage++
		case stage == 2 && strings.Contains(frame, "#2 plan [waiting]"):
			stage++
			input <- "q"
		}
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := v.watch(ctx, out, input); err != nil || stage != 3 || len(f.calls) != 1 || f.calls[0] != "send a 1" {
		t.Errorf("stage %d, %v, %v: %q", stage, f.calls, err, out.data.String())
	}
}

func TestTUIEsc(t *testing.T) {
	v, f := testTUI(t)
	b := tuiInfo("beta", "b", 2, "plan")
	b.Options["agent"] = "codex"
	f.add(t, tuiInfo("alpha", "a", 1, "plan"), b)
	f.capture = func(name string) (string, error) {
		if name == "b" {
			return codexForm, nil
		}
		return claudeMenu, nil
	}
	input := make(chan string, 3)
	stage := 0
	out := &tuiOutput{onFrame: func(frame string) {
		switch {
		case stage == 0 && strings.Count(frame, "[waiting]") == 2:
			stage++
			input <- "\x1b"
			input <- "["
			input <- "B"
		case stage == 1 && strings.Contains(frame, "> #2 plan") && strings.Contains(frame, "Type approve SAMPLE"):
			stage++
			input <- "\x1b"
		case stage == 2 && !strings.Contains(frame, "#2 plan [waiting]"):
			stage++
			input <- "q"
		}
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := v.watch(ctx, out, input); err != nil || stage != 3 || len(f.calls) != 1 || f.calls[0] != "send b \x1b" {
		t.Errorf("stage %d, calls %q, %v: %q", stage, f.calls, err, out.data.String())
	}
}

func TestTUIRequiresTerminal(t *testing.T) {
	e := testEnv(t, t.TempDir())
	var stderr bytes.Buffer
	if code := e.run([]string{"tui"}, io.Discard, &stderr); code != 1 || !strings.Contains(stderr.String(), "run this command in a terminal") {
		t.Errorf("exit %d: %s", code, stderr.String())
	}
}
