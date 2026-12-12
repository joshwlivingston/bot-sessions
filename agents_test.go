package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const existingAgents = "# Agent notes\n\nUse tabs.\n"

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInitCreatesNoAgents(t *testing.T) {
	dir := newRepo(t)
	out := runInitOK(t)
	if _, err := os.Stat(filepath.Join(dir, agentsFile)); !os.IsNotExist(err) {
		t.Errorf("stat AGENTS.md: err = %v, want it missing", err)
	}
	if strings.Contains(out, agentsFile) {
		t.Errorf("output = %q, want AGENTS.md left out", out)
	}
}

func TestInitLeavesAgentsAlone(t *testing.T) {
	for name, text := range map[string]string{
		"lf":           existingAgents,
		"crlf and bom": "\xEF\xBB\xBF" + strings.ReplaceAll(existingAgents, "\n", "\r\n"),
		"old block":    "notes\n" + oldBlock("old rules\n", "v0.0.1") + "more notes\n",
		"broken block": beginMarkerPrefix + "v1" + beginMarkerSuffix + "\nrules\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := newRepo(t)
			writeFile(t, filepath.Join(dir, agentsFile), text)
			out := runInitOK(t)
			if got := readFile(t, filepath.Join(dir, agentsFile)); got != text {
				t.Errorf("AGENTS.md = %q, want %q", got, text)
			}
			if strings.Contains(out, agentsFile) {
				t.Errorf("output = %q, want AGENTS.md left out", out)
			}
		})
	}
}
