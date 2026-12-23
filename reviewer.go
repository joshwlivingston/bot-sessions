package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/roborev"
)

// reviewer is a program that reviews the commits and the branches of a
// session. roborev is the only one. Each later review program gets its own
// adapter.
type reviewer interface {
	// Name is the program's name.
	Name() string
	// RunArgs returns the flags that make a review that bot-sessions
	// queues run with c.
	RunArgs(c choice) []string
	// CommitDefault returns the agent, model and effort of the review that
	// the reviewer runs on each commit in the repository at dir.
	CommitDefault(dir string) (choice, error)
	// CommitDefaultChange lists the commands that SetCommitDefault runs,
	// and the file that they change.
	CommitDefaultChange(dir string, account bool, c choice) (commands []string, file string)
	// SetCommitDefault makes each commit review in the repository at dir,
	// or with account in every repository, run with c.
	SetCommitDefault(dir string, account bool, c choice) error
}

// roborevReviewer runs reviews through roborev.
type roborevReviewer struct{ r roborev.Roborev }

func (e *env) reviewer() reviewer { return roborevReviewer{e.roborev} }

func (roborevReviewer) Name() string { return "roborev" }

func (roborevReviewer) RunArgs(c choice) []string {
	return roborev.RunArgs(roborevAgent(c.Agent), c.Model, c.Effort)
}

// commitKeys are roborev's settings for the commit review's agent, model
// and reasoning.
var commitKeys = [3]string{"review_agent", "review_model", "review_reasoning"}

// CommitDefault reads roborev's settings. An empty review_agent or
// review_model falls back to roborev's default_agent or default_model.
func (rr roborevReviewer) CommitDefault(dir string) (choice, error) {
	var values [3]string
	for i, key := range commitKeys {
		v, err := rr.r.ConfigGet(dir, key)
		if err != nil {
			return choice{}, err
		}
		if v == "" && i < 2 {
			if v, err = rr.r.ConfigGet(dir, []string{"default_agent", "default_model"}[i]); err != nil {
				return choice{}, err
			}
		}
		values[i] = v
	}
	return choice{Agent: agentFromRoborev(values[0]), Model: values[1], Effort: values[2]}, nil
}

func (roborevReviewer) CommitDefaultChange(dir string, account bool, c choice) ([]string, string) {
	var commands []string
	for i, value := range [3]string{roborevAgent(c.Agent), c.Model, c.Effort} {
		commands = append(commands, "roborev "+quoteWords(roborev.ConfigSetArgs(account, commitKeys[i], value)))
	}
	file := filepath.Join(dir, ".roborev.toml")
	if account {
		home, _ := os.UserHomeDir()
		file = filepath.Join(home, ".roborev", "config.toml")
	}
	return commands, file
}

func (rr roborevReviewer) SetCommitDefault(dir string, account bool, c choice) error {
	for i, value := range [3]string{roborevAgent(c.Agent), c.Model, c.Effort} {
		if err := rr.r.ConfigSet(dir, account, commitKeys[i], value); err != nil {
			return err
		}
	}
	return nil
}

// agentFromRoborev is the --agent value for roborev's agent name, which is
// roborev's own name for an agent that bot-sessions lacks.
func agentFromRoborev(name string) string {
	if name == roborevAgent(defaultAgent) {
		return defaultAgent
	}
	return strings.TrimSpace(name)
}
