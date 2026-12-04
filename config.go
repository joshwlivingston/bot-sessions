package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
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
	if err := checkPlanFile(cfg.PlanFile); err != nil {
		return Config{}, fmt.Errorf("%s: %v", configFile, err)
	}
	// bot-sessions status reads the issue number back out of the prompt.
	if !strings.Contains(cfg.ExecutePrompt, "{n}") {
		return Config{}, fmt.Errorf("%s: executePrompt %q does not contain {n}", configFile, cfg.ExecutePrompt)
	}
	return cfg, nil
}

// checkPlanFile requires a folder because the shared rules tell agents to
// gitignore the folder that holds the plan files.
func checkPlanFile(planFile string) error {
	switch {
	case !strings.Contains(planFile, "{n}"):
		return fmt.Errorf("planFile %q does not contain {n}", planFile)
	case strings.Contains(planFile, `\`):
		return fmt.Errorf("planFile %q contains a backslash; separate folders with /", planFile)
	case path.Dir(planFile) == ".":
		return fmt.Errorf("planFile %q names no folder; put plan files in a folder such as plans/", planFile)
	}
	return nil
}
