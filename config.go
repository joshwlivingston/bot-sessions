package main

import "encoding/json"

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
