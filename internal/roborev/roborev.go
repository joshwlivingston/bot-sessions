// Package roborev runs roborev, the tool that reviews each commit. Every
// roborev command starts through Command.
package roborev

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Command builds a roborev command that runs in dir, or in the current
// folder when dir is empty. Tests replace it to stub roborev.
var Command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "roborev", args...)
	cmd.Dir = dir
	return cmd
}

// ErrNotInstalled replaces exec.ErrNotFound, whose text names only the
// program's file.
var ErrNotInstalled = errors.New("roborev is not installed or not on PATH")

// Job is one roborev job as roborev list --json prints it.
type Job struct {
	ID           int    `json:"id"`
	Status       string `json:"status"`
	Closed       bool   `json:"closed"`
	WorktreePath string `json:"worktree_path"`
	GitRef       string `json:"git_ref"`
}

// List runs roborev list --json in dir, with args as extra flags, and
// returns the jobs. The error quotes roborev's stderr, or is the JSON
// decoder's error when the output fails to decode.
func List(dir string, args ...string) ([]Job, error) {
	cmd := Command(context.Background(), dir, append([]string{"list", "--json", "--limit", "1000"}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, ErrNotInstalled
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var jobs []Job
	if err := json.Unmarshal(out, &jobs); err != nil {
		return nil, err
	}
	return jobs, nil
}

// Wait runs roborev wait in dir until each job in ids finishes or ctx ends.
// roborev wait also exits 1 on a FAIL verdict, so its status says nothing
// about whether the jobs finished, and Wait ignores it.
func Wait(ctx context.Context, dir string, ids []int) {
	args := []string{"wait", "--job"}
	for _, id := range ids {
		args = append(args, fmt.Sprint(id))
	}
	Command(ctx, dir, args...).Run()
}

// Enqueue queues prompt as a roborev task labeled label, from dir, and
// returns the job's id.
func Enqueue(dir, prompt, label string) (int, error) {
	cmd := Command(context.Background(), dir, "run", "--json", "--label", label)
	cmd.Stdin = strings.NewReader(prompt)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return 0, ErrNotInstalled
	}
	if err != nil {
		return 0, fmt.Errorf("roborev run: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parseRunReceipt(out)
}

// parseRunReceipt reads the job id from roborev run --json.
func parseRunReceipt(out []byte) (int, error) {
	var receipt struct {
		JobID   int    `json:"job_id"`
		Skipped bool   `json:"skipped"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal(out, &receipt); err != nil {
		return 0, fmt.Errorf("reading the roborev run output: %v", err)
	}
	if receipt.Skipped {
		return 0, fmt.Errorf("roborev skipped the review: %s", receipt.Reason)
	}
	if receipt.JobID == 0 {
		return 0, errors.New("the roborev run output names no job")
	}
	return receipt.JobID, nil
}
