package main

import (
	"errors"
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

func TestLoadConfigMissing(t *testing.T) {
	if _, err := loadConfig(t.TempDir()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, want fs.ErrNotExist", err)
	}
}
