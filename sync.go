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
	"regexp"
	"slices"
	"strings"
)

func init() {
	commands = append(commands, command{
		name:    "sync",
		summary: "update the shared rules and the GitHub check",
		tools:   []string{"git"},
		usage:   "bot-sessions sync",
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
	removed, err := removeOldChecks(root)
	for _, line := range removed {
		fmt.Fprintln(stdout, line)
	}
	if err != nil {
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

	stored, ok := storedRules(span.Version)
	// Without <remote>/HEAD, the block keeps the base branch it names.
	// Without stored rules, the current rules may still match its lines.
	known := stored
	if !ok {
		known = embeddedRules
	}
	params := rulesParamsFor(root, cfg, blockParams(known, span.Body, rulesParams{BaseBranch: "main"}).BaseBranch)
	body := rulesBody(params)
	conflicts := 0
	replaced := false
	if !ok {
		replaced = span.Body != body
	} else {
		base := normalizeRules(renderRules(stored, blockParams(stored, span.Body, params))) + "\n"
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

// blockParams is the placeholder values the block was rendered with. Each
// value comes from the first block line that matches a line of stored that
// holds the placeholder. A placeholder that no line matches keeps its value
// from fallback. Rendering the base with these values makes a changed
// setting a shared change, which the merge applies.
func blockParams(stored, body string, fallback rulesParams) rulesParams {
	values := map[string]string{}
	blockLines := strings.Split(body, "\n")
	for _, line := range strings.Split(normalizeRules(stored), "\n") {
		re, names := placeholderPattern(line)
		if re == nil || !slices.ContainsFunc(names, func(n string) bool { _, ok := values[n]; return !ok }) {
			continue
		}
		for _, b := range blockLines {
			m := re.FindStringSubmatch(b)
			if m == nil {
				continue
			}
			for i, name := range names {
				if _, ok := values[name]; !ok {
					values[name] = m[i+1]
				}
			}
			break
		}
	}
	p := fallback
	for name, field := range map[string]*string{
		"planFile":       &p.PlanFile,
		"pushRemote":     &p.PushRemote,
		"upstreamRemote": &p.UpstreamRemote,
		"baseBranch":     &p.BaseBranch,
		"upstreamRepo":   &p.UpstreamRepo,
	} {
		if v, ok := values[name]; ok {
			*field = v
		}
	}
	return p
}

// placeholderPattern matches a rendered line of the stored rules and
// captures each placeholder's value, in the order of names. A line without a
// placeholder, or one that starts with a placeholder, gives nil: it could
// match an unrelated line.
func placeholderPattern(line string) (*regexp.Regexp, []string) {
	var pattern strings.Builder
	var names []string
	rest := line
	for {
		start := -1
		name := ""
		for _, n := range placeholders {
			if i := strings.Index(rest, "{"+n+"}"); i >= 0 && (start < 0 || i < start) {
				start, name = i, n
			}
		}
		if start < 0 {
			break
		}
		if start == 0 && len(names) == 0 {
			return nil, nil
		}
		pattern.WriteString(regexp.QuoteMeta(rest[:start]) + "(.+?)")
		names = append(names, name)
		rest = rest[start+len(name)+2:]
	}
	if len(names) == 0 {
		return nil, nil
	}
	return regexp.MustCompile("^" + pattern.String() + regexp.QuoteMeta(rest) + "$"), names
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

func conflictProblems(text string, span rulesSpan) []string {
	var problems []string
	for _, line := range conflictLines(text, span) {
		problems = append(problems, fmt.Sprintf(
			"%s:%d: the rules block has an unresolved conflict; resolve it and remove the conflict markers",
			agentsFile, line))
	}
	return problems
}

// oldWorkflowFile is where bot-sessions add-ci wrote its CI workflow.
const oldWorkflowFile = ".github/workflows/bot-sessions.yml"

// oldHookBlock matches the block that bot-sessions add-hook put into the
// pre-commit hook.
var oldHookBlock = regexp.MustCompile(`(?m)^# bot-sessions:begin\r?\n(?s:.*?)^# bot-sessions:end(\r?\n|$)`)

// removeOldChecks removes the bot-sessions check block from the pre-commit
// hook and deletes the CI workflow that ran bot-sessions check. Both read
// the rules block in AGENTS.md. A workflow that doesn't run bot-sessions
// check stays, because someone else wrote it. It returns one line per
// change.
func removeOldChecks(root string) ([]string, error) {
	var changes []string
	dir, err := hooksDir(root)
	if err != nil {
		return nil, err
	}
	hook := filepath.Join(dir, "pre-commit")
	data, err := os.ReadFile(hook)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if loc := oldHookBlock.FindIndex(data); loc != nil {
		if err := replaceFile(hook, append(data[:loc[0]:loc[0]], data[loc[1]:]...)); err != nil {
			return nil, err
		}
		changes = append(changes, "removed bot-sessions check from "+displayPath(root, hook))
	}
	workflow := filepath.Join(root, filepath.FromSlash(oldWorkflowFile))
	data, err = os.ReadFile(workflow)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return changes, err
	}
	if bytes.Contains(data, []byte("bot-sessions check")) {
		if err := os.Remove(workflow); err != nil {
			return changes, err
		}
		changes = append(changes, "deleted "+oldWorkflowFile+", which ran bot-sessions check")
	}
	return changes, nil
}

// hooksDir asks Git where it runs hooks from: core.hooksPath when that is
// set, and the shared folder in a linked worktree.
func hooksDir(root string) (string, error) {
	out, err := exec.Command("git", "-C", root, "rev-parse", "--git-path", "hooks").Output()
	if err != nil {
		return "", fmt.Errorf("finding the hooks folder: %v", err)
	}
	dir := filepath.FromSlash(strings.TrimSpace(string(out)))
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(root, dir)
	}
	return dir, nil
}
