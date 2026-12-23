// Package roborev runs roborev, the tool that reviews each commit. Every
// roborev command starts through a Roborev value.
package roborev

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/version"
)

// Roborev runs roborev. Its zero value runs the roborev on PATH.
type Roborev struct {
	// Command builds a roborev command that runs in dir, or in the current
	// folder when dir is empty. A test sets it to stub roborev. When it is
	// nil, the command runs the roborev on PATH.
	Command func(ctx context.Context, dir string, args ...string) *exec.Cmd
}

// command builds a roborev command through r.Command, or else through
// roborev on PATH.
func (r Roborev) command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	if r.Command != nil {
		return r.Command(ctx, dir, args...)
	}
	cmd := exec.CommandContext(ctx, "roborev", args...)
	cmd.Dir = dir
	return cmd
}

// ErrNotInstalled replaces exec.ErrNotFound, whose text names only the
// program's file.
var ErrNotInstalled = errors.New("roborev is not installed or not on PATH")

// Version runs roborev version and reads its output. The error is exec's.
func (r Roborev) Version() (version.Info, error) {
	out, err := r.command(context.Background(), "", "version").Output()
	return version.Parse(string(out)), err
}

// Job is one roborev job as roborev list --json prints it.
type Job struct {
	ID           int    `json:"id"`
	Status       string `json:"status"`
	Closed       bool   `json:"closed"`
	WorktreePath string `json:"worktree_path"`
	GitRef       string `json:"git_ref"`
	Error        string `json:"error"`
	// EnqueuedAt is when roborev queued the job.
	EnqueuedAt time.Time `json:"enqueued_at"`
	// StartedAt is when the job last started running.
	StartedAt time.Time `json:"started_at"`
}

// List runs roborev list --json in dir, with args as extra flags, and
// returns the jobs. The error quotes roborev's stderr, or is the JSON
// decoder's error when the output fails to decode.
func (r Roborev) List(dir string, args ...string) ([]Job, error) {
	cmd := r.command(context.Background(), dir, append([]string{"list", "--json", "--limit", "1000"}, args...)...)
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

// ErrJobMissing means that roborev list lacks the job.
var ErrJobMissing = errors.New("roborev list lacks the job")

// FindJob returns the job with id from roborev list in dir, or an error
// that wraps ErrJobMissing when the list lacks it.
func (r Roborev) FindJob(dir string, id int) (Job, error) {
	jobs, err := r.List(dir)
	if err != nil {
		return Job{}, fmt.Errorf("roborev list: %w", err)
	}
	for _, j := range jobs {
		if j.ID == id {
			return j, nil
		}
	}
	return Job{}, fmt.Errorf("%w: job %d", ErrJobMissing, id)
}

// ErrorLine joins the lines of a job's error with spaces. roborev's error
// for a usage limit spans two lines, and a gate message or a permission
// prompt shows it on one.
func ErrorLine(s string) string {
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, " ")
}

// Wait runs roborev wait in dir until each job in ids finishes or ctx ends.
// roborev wait also exits 1 on a FAIL verdict, so its status says nothing
// about whether the jobs finished, and Wait ignores it.
func (r Roborev) Wait(ctx context.Context, dir string, ids []int) {
	args := []string{"wait", "--job"}
	for _, id := range ids {
		args = append(args, fmt.Sprint(id))
	}
	_ = r.command(ctx, dir, args...).Run()
}

// Enqueue queues prompt as a roborev task labeled label, from dir, and
// returns the job's id. extra holds more flags for roborev run.
func (r Roborev) Enqueue(dir, prompt, label string, extra ...string) (int, error) {
	args := append(append([]string{"run"}, extra...), "--json", "--label", label)
	cmd := r.command(context.Background(), dir, args...)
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

// RunArgs returns the roborev run flags that choose agent, model and
// reasoning, one flag for each value that is set. agent is roborev's name
// for the agent, such as claude-code.
func RunArgs(agent, model, reasoning string) []string {
	var args []string
	for _, f := range []struct{ flag, value string }{{"--agent", agent}, {"--model", model}, {"--reasoning", reasoning}} {
		if f.value != "" {
			args = append(args, f.flag, f.value)
		}
	}
	return args
}

// ConfigGet returns the value of roborev's setting key that applies in dir,
// where the repository's .roborev.toml wins over the account's config.
func (r Roborev) ConfigGet(dir, key string) (string, error) {
	cmd := r.command(context.Background(), dir, "config", "get", key)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return "", ErrNotInstalled
	}
	if err != nil {
		return "", fmt.Errorf("roborev config get %s: %v: %s", key, err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// ConfigSetArgs is the roborev command line that sets key to value in the
// repository's .roborev.toml, or with global in the account's config.
func ConfigSetArgs(global bool, key, value string) []string {
	scope := "--local"
	if global {
		scope = "--global"
	}
	return []string{"config", "set", key, value, scope}
}

// ConfigSet sets key to value as ConfigSetArgs describes, in dir.
func (r Roborev) ConfigSet(dir string, global bool, key, value string) error {
	args := ConfigSetArgs(global, key, value)
	out, err := r.command(context.Background(), dir, args...).CombinedOutput()
	if errors.Is(err, exec.ErrNotFound) {
		return ErrNotInstalled
	}
	if err != nil {
		return fmt.Errorf("roborev %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
