package runner

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func copyTestBinary(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name := "bot-sessions"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(t.TempDir(), name)
	src, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestIdentifyPath(t *testing.T) {
	t.Parallel()
	first, second := copyTestBinary(t), copyTestBinary(t)
	paths := []string{first, first, second}
	var procs []Process
	for _, path := range paths {
		pid, _ := startProgram(t, path, "sleep")
		p, err := identify(pid)
		if err != nil {
			t.Fatal(err)
		}
		procs = append(procs, p)
	}
	for i, p := range procs {
		if !filepath.IsAbs(p.Name) {
			t.Fatalf("Name = %q, want an absolute path", p.Name)
		}
		got, err := os.Stat(p.Name)
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.Stat(paths[i])
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(got, want) {
			t.Errorf("Name = %q, want the file at %q", p.Name, paths[i])
		}
		if p.Program() != "bot-sessions" {
			t.Errorf("Program() = %q, want bot-sessions", p.Program())
		}
	}
	if !procs[0].SameProgram(procs[1]) {
		t.Errorf("SameProgram = false for two runs of %q", first)
	}
	if procs[0].SameProgram(procs[2]) {
		t.Errorf("SameProgram = true for %q and %q", procs[0].Name, procs[2].Name)
	}
}

func TestProcesses(t *testing.T) {
	t.Parallel()
	pid, _ := startHelper(t, "sleep")
	procs, err := Processes()
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Stat(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]int{pid: os.Getpid(), os.Getpid(): os.Getppid()}
	for _, p := range procs {
		parent, ok := want[p.PID]
		if !ok {
			continue
		}
		delete(want, p.PID)
		if p.Parent != parent {
			t.Errorf("process %d: Parent = %d, want %d", p.PID, p.Parent, parent)
		}
		if got, err := os.Stat(p.Name); err != nil || !os.SameFile(got, self) {
			t.Errorf("process %d: Name = %q, want the file at %q", p.PID, p.Name, os.Args[0])
		}
	}
	if len(want) > 0 {
		t.Errorf("Processes lacks %v", want)
	}
}
