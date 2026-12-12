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

	"github.com/spf13/cobra"
)

func newSyncCmd() *cobra.Command {
	return &cobra.Command{
		Use:         "sync",
		Short:       "update the hooks in .claude/settings.json and remove the rules block and checks that older versions wrote",
		Annotations: toolsAnnotation("git"),
		RunE:        runE(runSync),
	}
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
	var changes []string
	change, err := removeRulesBlock(root)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions sync: %v\n", err)
		return 1
	}
	if change != "" {
		changes = append(changes, change)
	}
	change, err = syncClaudeSettings(root)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions sync: %v\n", err)
		return 1
	}
	if change != "" {
		changes = append(changes, change)
	}
	removed, err := removeOldChecks(root)
	changes = append(changes, removed...)
	for _, c := range changes {
		fmt.Fprintln(stdout, c)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions sync: %v\n", err)
		return 1
	}
	if len(changes) == 0 {
		fmt.Fprintln(stdout, "already in sync; nothing changed")
	}
	return 0
}

const agentsFile = "AGENTS.md"

// localSections are the sections of the old rules block that the shared
// rules dropped. removeRulesBlock keeps them in AGENTS.md as the
// repository's own rules.
var localSections = []string{"Least weight", "Verify independently", "Comments", "Spending", "Proofreading"}

// removeRulesBlock replaces the rules block in root's AGENTS.md with the
// block's local sections, local edits included. The rest of the file stays
// as it is. A missing file, or one without a block, stays as it is too. It
// returns a line describing the change, or "" when nothing changed.
func removeRulesBlock(root string) (string, error) {
	old, err := os.ReadFile(filepath.Join(root, agentsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	text := string(old)
	span, err := findRulesBlock(text)
	if err == errNoRulesBlock {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("%s: %v; fix the rules block by hand", agentsFile, err)
	}
	if lines := conflictLines(text, span); len(lines) > 0 {
		var at []string
		for _, line := range lines {
			at = append(at, fmt.Sprintf("%s:%d", agentsFile, line))
		}
		return "", fmt.Errorf("the rules block has an unresolved conflict at %s; resolve it and remove the conflict markers", strings.Join(at, ", "))
	}
	names, kept := keptSections(span.Body)
	if strings.Contains(text, "\r\n") {
		kept = strings.ReplaceAll(kept, "\n", "\r\n")
	}
	after := text[span.End:]
	before := strings.TrimPrefix(text[:span.Start], "\xEF\xBB\xBF")
	if kept == "" && (before == "" || strings.HasSuffix(before, "\n\n") || strings.HasSuffix(before, "\r\n\r\n")) {
		// The blank line that followed the block would start the file or
		// double the blank line before it.
		after = strings.TrimPrefix(strings.TrimPrefix(after, "\n"), "\r\n")
	}
	w := fileWrite{name: agentsFile, data: []byte(text[:span.Start] + kept + after)}
	if err := w.apply(root); err != nil {
		return "", err
	}
	msg := "removed the shared rules from " + agentsFile
	if len(names) > 0 {
		msg += "; kept " + strings.Join(names, ", ") + " as the repository's own rules"
	}
	return msg, nil
}

// keptSections returns the names of the local sections in body and their
// text. A section runs from its heading to the next heading of level 1 or 2.
func keptSections(body string) (names []string, text string) {
	var sections, current []string
	flush := func() {
		if current != nil {
			sections = append(sections, strings.TrimRight(strings.Join(current, "\n"), "\n"))
			current = nil
		}
	}
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "## ") {
			flush()
			name := strings.TrimSpace(strings.TrimPrefix(line, "## "))
			if strings.HasPrefix(line, "## ") && slices.Contains(localSections, name) {
				names = append(names, name)
				current = []string{line}
			}
			continue
		}
		if current != nil {
			current = append(current, line)
		}
	}
	flush()
	if len(sections) == 0 {
		return nil, ""
	}
	return names, strings.Join(sections, "\n\n") + "\n"
}

// The markers delimit the rules block that older versions wrote into
// AGENTS.md. Only removeRulesBlock looks for them.
const (
	beginMarkerPrefix = "<!-- bot-sessions:begin version="
	beginMarkerSuffix = " -->"
	endMarker         = "<!-- bot-sessions:end -->"
)

// rulesSpan is a rules block found in a file. Start and End are byte offsets
// in the searched text; End is past the end marker's line ending.
type rulesSpan struct {
	Version string
	Body    string
	Start   int
	End     int
}

var errNoRulesBlock = errors.New("no bot-sessions rules block")

// conflictLines returns the line number in text of each line in the block
// that starts a merge conflict.
func conflictLines(text string, span rulesSpan) []int {
	var lines []int
	// The body starts on the line after the begin marker.
	first := strings.Count(text[:span.Start], "\n") + 2
	for i, line := range strings.Split(span.Body, "\n") {
		if strings.HasPrefix(line, "<<<<<<<") {
			lines = append(lines, first+i)
		}
	}
	return lines
}

func findRulesBlock(text string) (rulesSpan, error) {
	start := strings.Index(text, beginMarkerPrefix)
	if start < 0 {
		return rulesSpan{}, errNoRulesBlock
	}
	lineEnd := strings.IndexByte(text[start:], '\n')
	if lineEnd < 0 {
		return rulesSpan{}, errors.New("bot-sessions begin marker has no end marker")
	}
	beginLine := strings.TrimRight(text[start:start+lineEnd], "\r")
	if !strings.HasSuffix(beginLine, beginMarkerSuffix) {
		return rulesSpan{}, fmt.Errorf("malformed bot-sessions begin marker %q", beginLine)
	}
	version := strings.TrimSuffix(strings.TrimPrefix(beginLine, beginMarkerPrefix), beginMarkerSuffix)
	bodyStart := start + lineEnd + 1
	endRel := strings.Index(text[bodyStart:], endMarker)
	if endRel < 0 {
		return rulesSpan{}, errors.New("bot-sessions begin marker has no end marker")
	}
	end := bodyStart + endRel + len(endMarker)
	if strings.HasPrefix(text[end:], "\r\n") {
		end += 2
	} else if strings.HasPrefix(text[end:], "\n") {
		end++
	}
	body := strings.ReplaceAll(text[bodyStart:bodyStart+endRel], "\r\n", "\n")
	return rulesSpan{Version: version, Body: body, Start: start, End: end}, nil
}

// syncClaudeSettings brings the hooks in .claude/settings.json up to date.
// It returns a line describing the change, or "" when nothing changed.
func syncClaudeSettings(root string) (string, error) {
	w, err := claudeSettingsWrite(root)
	if err != nil || w == nil {
		return "", err
	}
	if err := w.apply(root); err != nil {
		return "", err
	}
	if w.create {
		return fmt.Sprintf("created %s with the bot-sessions hooks", claudeSettingsFile), nil
	}
	return fmt.Sprintf("updated the bot-sessions hooks in %s", claudeSettingsFile), nil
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
