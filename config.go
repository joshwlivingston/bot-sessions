package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const configFile = ".bot-sessions.json"

// Config is the convention file that tells bot-sessions how to start sessions.
// {n} stands for the issue number.
type Config struct {
	PlanPrompt    string `json:"planPrompt"`
	ExecutePrompt string `json:"executePrompt"`
	PlanFile      string `json:"planFile"`
}

var defaultConfig = Config{
	PlanPrompt:    "plan {n}",
	ExecutePrompt: "execute {n}",
	PlanFile:      "plans/{n}.md",
}

func (c Config) marshal() []byte {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		panic(err)
	}
	return append(b, '\n')
}

// loadConfig reads the convention file at the repository root. A field the
// file leaves out keeps its default. A missing file gives an error that
// matches fs.ErrNotExist.
func loadConfig(root string) (Config, error) {
	data, err := os.ReadFile(filepath.Join(root, configFile))
	if err != nil {
		return Config{}, err
	}
	cfg := defaultConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("%s: %v", configFile, err)
	}
	if !strings.Contains(cfg.PlanFile, "{n}") {
		return Config{}, fmt.Errorf("%s: planFile %q does not contain {n}", configFile, cfg.PlanFile)
	}
	return cfg, nil
}
