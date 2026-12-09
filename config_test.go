package main

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
)

func TestLoadConfigFillsMissingFields(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, configFile), `{"planPrompt": "/plan {n}"}`)
	cfg, err := loadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := defaultConfig
	want.PlanPrompt = "/plan {n}"
	if cfg != want {
		t.Errorf("config = %+v, want %+v", cfg, want)
	}
}

func TestLoadConfigRejectsPlanFileWithoutNumber(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, configFile), `{"planFile": "plans/plan.md"}`)
	_, err := loadConfig(dir)
	if err == nil || err.Error() != `.bot-sessions.json: planFile "plans/plan.md" does not contain {n}` {
		t.Errorf("err = %v", err)
	}
}

func TestLoadConfigRejectsExecutePromptWithoutNumber(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, configFile), `{"executePrompt": "go"}`)
	_, err := loadConfig(dir)
	if err == nil || err.Error() != `.bot-sessions.json: executePrompt "go" does not contain {n}` {
		t.Errorf("err = %v", err)
	}
}

func TestCheckPlanFile(t *testing.T) {
	tests := []struct {
		planFile string
		want     string
	}{
		{"docs/plans/{n}.md", ""},
		{"{n}.md", `planFile "{n}.md" names no folder; put plan files in a folder such as plans/`},
		{"./{n}.md", `planFile "./{n}.md" names no folder; put plan files in a folder such as plans/`},
		{`docs\plans\{n}.md`, `planFile "docs\\plans\\{n}.md" contains a backslash; separate folders with /`},
	}
	for _, tt := range tests {
		err := checkPlanFile(tt.planFile)
		if got := fmt.Sprint(err); (err == nil && tt.want != "") || (err != nil && got != tt.want) {
			t.Errorf("checkPlanFile(%q) = %v, want %q", tt.planFile, err, tt.want)
		}
	}
}

func TestLoadConfigMissing(t *testing.T) {
	if _, err := loadConfig(t.TempDir()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, want fs.ErrNotExist", err)
	}
}

func TestLoadConfigRemotes(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, configFile), `{}`)
	cfg, err := loadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PushRemote != "origin" || cfg.UpstreamRemote != "origin" {
		t.Errorf("remotes = %q, %q, want origin, origin", cfg.PushRemote, cfg.UpstreamRemote)
	}
	writeFile(t, filepath.Join(dir, configFile), `{"pushRemote": "fork", "upstreamRemote": "upstream"}`)
	if cfg, err = loadConfig(dir); err != nil {
		t.Fatal(err)
	}
	if cfg.PushRemote != "fork" || cfg.UpstreamRemote != "upstream" {
		t.Errorf("remotes = %q, %q, want fork, upstream", cfg.PushRemote, cfg.UpstreamRemote)
	}
}

func TestLoadConfigRejectsBadRemote(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"pushRemote": ""}`, `.bot-sessions.json: pushRemote "" is not a remote name`},
		{`{"upstreamRemote": "--upload-pack=x"}`, `.bot-sessions.json: upstreamRemote "--upload-pack=x" is not a remote name`},
		{`{"upstreamRemote": "up stream"}`, `.bot-sessions.json: upstreamRemote "up stream" is not a remote name`},
	} {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, configFile), tc.body)
		if _, err := loadConfig(dir); err == nil || err.Error() != tc.want {
			t.Errorf("%s: err = %v, want %q", tc.body, err, tc.want)
		}
	}
}
