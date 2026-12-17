package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestStartDetachedRunsOnHiddenConsole(t *testing.T) {
	t.Parallel()
	for mode, want := range map[string]string{
		"console":       "processes 1, window visible false\n",
		"console-child": "processes 2, window visible false\n",
	} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "queue.log")
			log, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			cmd, err := startDetached(func() *exec.Cmd {
				cmd := helperCommand(mode)
				cmd.Stdout, cmd.Stderr = log, log
				return cmd
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != want {
				t.Errorf("output = %q, want %q", got, want)
			}
		})
	}
}
