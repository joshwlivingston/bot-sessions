package claude

import (
	"bufio"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Prompt is a session's first prompt and the folder the session worked in.
type Prompt struct {
	Text string
	Cwd  string
}

// FirstPrompts reads each transcript in the folders of projects that Claude
// Code names after dirs, and returns each one's first user message, skipping
// the ones that Claude Code adds. A transcript that fails to read is skipped.
// A missing projects folder yields an empty list.
func FirstPrompts(projects string, dirs []string) ([]Prompt, error) {
	if projects == "" {
		return nil, nil
	}
	folders, err := os.ReadDir(projects)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Claude Code names a transcript folder after the session's working
	// directory. Drive letters can differ in case.
	slugs := map[string]bool{}
	for _, d := range dirs {
		slugs[strings.ToLower(ProjectSlug(d))] = true
	}
	var prompts []Prompt
	for _, d := range folders {
		if !d.IsDir() || !slugs[strings.ToLower(d.Name())] {
			continue
		}
		folder := filepath.Join(projects, d.Name())
		files, err := os.ReadDir(folder)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			p, ok, err := firstPrompt(filepath.Join(folder, f.Name()))
			if err != nil || !ok {
				continue
			}
			prompts = append(prompts, p)
		}
	}
	return prompts, nil
}

// firstPrompt reads a transcript up to its first user message, skipping the
// ones that Claude Code adds itself. ok is false when the transcript lacks
// one.
func firstPrompt(path string) (p Prompt, ok bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return Prompt{}, false, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 64<<20)
	for sc.Scan() {
		var line struct {
			Type    string `json:"type"`
			IsMeta  bool   `json:"isMeta"`
			Cwd     string `json:"cwd"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil || line.Type != "user" || line.IsMeta {
			continue
		}
		return Prompt{Text: strings.TrimSpace(contentText(line.Message.Content)), Cwd: line.Cwd}, true, nil
	}
	return Prompt{}, false, sc.Err()
}

// contentText reads message content written as a string or as a list of
// parts.
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parts)
	var texts []string
	for _, p := range parts {
		if p.Type == "text" {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// Turn is what a transcript records after the last prompt.
type Turn struct {
	// Texts holds the text of each of Claude Code's messages. Chat renders
	// each message on its own, so a code block can't span two of them.
	// Thinking parts and tool inputs are left out.
	Texts []string
	// Results holds the command of each tool use whose input has one, such
	// as Bash or PowerShell, and its result, in order. A tool use that lacks
	// a result yet stays out.
	Results []ToolResult
}

// ToolResult is the command in a tool use's input, and the text of its
// result.
type ToolResult struct {
	Command, Text string
}

// ReadTurn reads a transcript and returns what it records after the last
// prompt. A subagent's messages stay out.
func ReadTurn(path string) (Turn, error) {
	f, err := os.Open(path)
	if err != nil {
		return Turn{}, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 64<<20)
	var turn Turn
	commands := map[string]string{}
	for sc.Scan() {
		var line struct {
			Type   string `json:"type"`
			IsMeta bool   `json:"isMeta"`
			// A subagent's messages stay out of the main chat.
			IsSidechain bool `json:"isSidechain"`
			Message     struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil || line.IsSidechain {
			continue
		}
		var parts []struct {
			Type      string                   `json:"type"`
			ID        string                   `json:"id"`
			ToolUseID string                   `json:"tool_use_id"`
			Input     struct{ Command string } `json:"input"`
			Content   json.RawMessage          `json:"content"`
		}
		_ = json.Unmarshal(line.Message.Content, &parts)
		switch {
		case line.Type == "user" && !line.IsMeta && isPrompt(line.Message.Content):
			turn = Turn{}
			commands = map[string]string{}
		case line.Type == "user":
			for _, p := range parts {
				if c, ok := commands[p.ToolUseID]; ok && p.Type == "tool_result" {
					turn.Results = append(turn.Results, ToolResult{Command: c, Text: contentText(p.Content)})
				}
			}
		case line.Type == "assistant":
			if t := contentText(line.Message.Content); t != "" {
				turn.Texts = append(turn.Texts, t)
			}
			for _, p := range parts {
				if p.Type == "tool_use" && p.ID != "" && p.Input.Command != "" {
					commands[p.ID] = p.Input.Command
				}
			}
		}
	}
	return turn, sc.Err()
}

// isPrompt reports whether a user message holds more than tool results.
// Claude Code writes each tool's result as a user message.
func isPrompt(raw json.RawMessage) bool {
	var parts []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return true
	}
	for _, p := range parts {
		if p.Type != "tool_result" {
			return true
		}
	}
	return false
}
