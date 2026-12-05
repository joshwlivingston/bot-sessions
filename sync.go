package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func init() {
	commands = append(commands, command{
		name:    "sync",
		summary: "update the shared rules and the GitHub check",
		tools:   []string{"git"},
		run:     runSync,
	})
}

func runSync(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions sync: unexpected argument %q\n", args[0])
		return 2
	}
	if !preflight("sync", stderr) {
		return 1
	}
	root, err := repoRoot()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions sync: %v\n", err)
		return 1
	}
	msg, problems, err := syncRules(root)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions sync: %v\n", err)
		return 1
	}
	if msg != "" {
		fmt.Fprintln(stdout, msg)
	}
	if err := syncClaudeSettings(root, stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions sync: %v\n", err)
		return 1
	}
	for _, p := range problems {
		fmt.Fprintln(stderr, p)
	}
	if len(problems) > 0 {
		return 1
	}
	return 0
}

// syncRules brings the embedded rules into the rules block in root's
// AGENTS.md and returns a line describing the result. It keeps local edits by
// merging, with the rules of the block's version as the base. A block at a
// version without stored rules is replaced, and if its body differed from the
// new rules, a second line says that any local edits were replaced. Versions are
// not compared, so an older binary downgrades the rules and the line names
// both versions.
//
// problems names each conflict the merge left in the block. A block that
// already has conflicts stays as it is, and problems names them.
func syncRules(root string) (msg string, problems []string, err error) {
	path := filepath.Join(root, agentsFile)
	old, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, fmt.Errorf("%s not found; run bot-sessions init first", agentsFile)
	}
	if err != nil {
		return "", nil, err
	}
	text := string(old)
	span, err := findRulesBlock(text)
	if err == errNoRulesBlock {
		return "", nil, fmt.Errorf("%s has no bot-sessions rules block; run bot-sessions init first", agentsFile)
	}
	if err != nil {
		return "", nil, fmt.Errorf("%s: %v", agentsFile, err)
	}
	if p := conflictProblems(text, span); len(p) > 0 {
		return "", p, nil
	}
	cfg, err := loadConfig(root)
	if errors.Is(err, fs.ErrNotExist) {
		cfg = defaultConfig
	} else if err != nil {
		return "", nil, err
	}

	body := rulesBody(cfg.PlanFile)
	conflicts := 0
	replaced := false
	if stored, ok := storedRules(span.Version); !ok {
		replaced = span.Body != body
	} else {
		base := normalizeRules(renderRules(stored, blockPlanFile(stored, span.Body, cfg.PlanFile))) + "\n"
		if span.Body != base {
			body, conflicts, err = mergeRules(span.Body, base, body, span.Version)
			if err != nil {
				return "", nil, err
			}
		}
	}
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	block := beginMarkerPrefix + version + beginMarkerSuffix + "\n" + body + endMarker + "\n"
	if strings.Contains(text, "\r\n") {
		block = strings.ReplaceAll(block, "\n", "\r\n")
	}
	updated := text[:span.Start] + block + text[span.End:]
	if updated == text {
		return fmt.Sprintf("shared rules already at %s; nothing changed", version), nil, nil
	}
	w := fileWrite{name: agentsFile, data: []byte(updated)}
	if err := w.apply(root); err != nil {
		return "", nil, err
	}
	msg = fmt.Sprintf("updated shared rules in %s from %s to %s", agentsFile, span.Version, version)
	if replaced {
		msg += fmt.Sprintf("\nbot-sessions %s stores no rules for %s to merge with; any local edits in the block were replaced", version, span.Version)
	}
	if conflicts == 0 {
		return msg, nil, nil
	}
	newSpan, err := findRulesBlock(updated)
	if err != nil {
		return "", nil, fmt.Errorf("%s: %v", agentsFile, err)
	}
	for _, line := range conflictLines(updated, newSpan) {
		problems = append(problems, fmt.Sprintf(
			"%s:%d: a local edit conflicts with the %s rules; resolve the conflict markers",
			agentsFile, line, version))
	}
	return msg, problems, nil
}

// blockPlanFile is the plan file path the block was rendered with, read from
// the first block line that matches a line of stored around its {planFile}.
// It is fallback when no line matches. Rendering the base with it makes a
// changed planFile a shared change, which the merge applies.
func blockPlanFile(stored, body, fallback string) string {
	blockLines := strings.Split(body, "\n")
	for _, line := range strings.Split(normalizeRules(stored), "\n") {
		before, after, ok := strings.Cut(line, "{planFile}")
		if !ok || before == "" || strings.Contains(before+after, "{plan") {
			continue
		}
		for _, b := range blockLines {
			if len(b) > len(before)+len(after) && strings.HasPrefix(b, before) && strings.HasSuffix(b, after) {
				return b[len(before) : len(b)-len(after)]
			}
		}
	}
	return fallback
}

// mergeRules applies the changes from base to theirs onto ours with
// git merge-file and returns the result and the number of conflicts.
func mergeRules(ours, base, theirs, baseVersion string) (string, int, error) {
	dir, err := os.MkdirTemp("", "bot-sessions-merge-")
	if err != nil {
		return "", 0, err
	}
	defer os.RemoveAll(dir)
	names := []string{"ours", "base", "theirs"}
	for i, text := range []string{ours, base, theirs} {
		names[i] = filepath.Join(dir, names[i])
		if err := os.WriteFile(names[i], []byte(text), 0o644); err != nil {
			return "", 0, err
		}
	}
	// merge-file follows merge.conflictStyle, and the conflicts sync writes
	// stay the same on every machine.
	cmd := exec.Command("git", "-c", "merge.conflictStyle=merge", "merge-file", "-p",
		"-L", agentsFile, "-L", baseVersion, "-L", version,
		names[0], names[1], names[2])
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return string(out), 0, nil
	// git merge-file exits with the number of conflicts, or 255 on an error.
	case errors.As(err, &exit) && exit.ExitCode() > 0 && exit.ExitCode() < 255:
		return string(out), exit.ExitCode(), nil
	default:
		return "", 0, fmt.Errorf("git merge-file: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
}

// syncClaudeSettings brings the GitHub check in .claude/settings.json up to
// date.
func syncClaudeSettings(root string, stdout io.Writer) error {
	w, err := claudeSettingsWrite(root)
	if err != nil || w == nil {
		return err
	}
	if err := w.apply(root); err != nil {
		return err
	}
	if w.create {
		fmt.Fprintf(stdout, "created %s with the GitHub check\n", claudeSettingsFile)
	} else {
		fmt.Fprintf(stdout, "updated the GitHub check in %s\n", claudeSettingsFile)
	}
	return nil
}
