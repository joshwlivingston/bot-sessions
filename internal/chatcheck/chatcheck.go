// Package chatcheck checks that bot-sessions show showed the title and body
// that a bot-sessions command sends, and the plan that it approves, before the
// command runs.
package chatcheck

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
)

// DenyUnshown starts the denial of a command whose current title, body or
// plan bot-sessions show hasn't shown. Only bot-sessions show's record counts,
// because Claude Code can write the agent's text to the transcript after the
// next tool's hook has read it.
const DenyUnshown = "The run tool blocked this command, because bot-sessions show hasn't shown its current title, body or plan. Run the command that the Next line names with the run tool, copy its draft into your chat message, then call the run tool again with the same arguments."

// DenyUnknown starts the denial of a command whose title, body or file
// bot-sessions can't read, because the permission prompt must show the full
// text.
const DenyUnknown = "The run tool blocked this command, because bot-sessions can't read its title, body or file, and the permission prompt must show the full text."

// DenyUnread follows DenyUnknown when the shell, standard input or a missing
// file is the cause.
const DenyUnread = "bot-sessions can't read a title or body that the shell expands, that comes from standard input, or that comes from a file it can't read. Pass each one as quoted text, or write the body to a file first: in Bash with a quoted here-document, or in PowerShell with an @'...'@ here-string piped to Set-Content."

// Unshown returns "" when shown reports each of drafts that holds a title,
// body or plan. Otherwise it returns the denial: DenyUnshown, then the
// action and repository of each draft that shown lacks, with a Next line that
// names next, the command that shows the drafts.
func Unshown(drafts []Draft, shown func(Draft) bool, next string) string {
	var parts []string
	for _, d := range drafts {
		if len(d.Titles)+len(d.Bodies)+len(d.Plans) == 0 || shown(d) {
			continue
		}
		parts = append(parts, "Action: "+d.Action+"\nRepository: "+d.Repo+"\nNext: "+next)
	}
	if len(parts) == 0 {
		return ""
	}
	return DenyUnshown + "\n\n" + strings.Join(parts, "\n\n")
}

// Draft is the text that one bot-sessions command sends to GitHub, or the
// plans that it approves, which the chat must show before the command runs.
type Draft struct {
	Action, Repo string
	// Details are the lines that the draft shows besides its title and
	// body, such as "Labels: feat" or "Base: main".
	Details []string
	Titles  []Text
	Bodies  []Text
	Plans   []Plan
}

// Markdown shows d for the maintainer: the action, the repository, each
// detail and each title, one per line, then each body in a fenced code block,
// then each plan as render-plan printed it. Each fence is one backtick longer
// than the longest run of backticks in its body, so a code block inside the
// body stays inside it.
func Markdown(d Draft) string {
	lines := []string{"Action: " + d.Action, "Repository: " + d.Repo}
	lines = append(lines, d.Details...)
	for _, t := range d.Titles {
		lines = append(lines, "Title: "+t.Text)
	}
	for _, b := range d.Bodies {
		body := strings.TrimRight(strings.ReplaceAll(b.Text, "\r\n", "\n"), "\n")
		fence := strings.Repeat("`", max(3, longestBacktickRun(body)+1))
		lines = append(lines, "", fence, body, fence)
	}
	for _, p := range d.Plans {
		lines = append(lines, "", strings.TrimRight(strings.ReplaceAll(p.Text, "\r\n", "\n"), "\n"))
	}
	return strings.Join(lines, "\n") + "\n"
}

// longestBacktickRun is the length of the longest run of backticks in s.
func longestBacktickRun(s string) int {
	longest, run := 0, 0
	for _, c := range s {
		if c == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return longest
}

// DraftHash identifies d's action, repository, details, titles, bodies and
// plans. A draft whose text changes gets another hash. A draft without plans
// keeps the hash that it had before plans counted.
func DraftHash(d Draft) string {
	fields := []any{d.Action, d.Repo, d.Details, d.Titles, d.Bodies}
	if len(d.Plans) > 0 {
		fields = append(fields, d.Plans)
	}
	data, _ := json.Marshal(fields)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// Plan is a rendered plan that a command approves.
type Plan struct {
	// Path is the plan file's full path.
	Path, Text string
}

// Text is one title or body of a Draft.
type Text struct {
	Text string
	// Known is false when the hook can't read the text, such as a variable,
	// unknown standard input or a missing file.
	Known bool
	// Source names where an unknown text comes from when the shell isn't the
	// cause, such as a draft that the hook can't find.
	Source string
}

// CodeBlocks returns the content of each fenced code block in markdown, by
// the CommonMark fence rules. A fence may sit indented under a list item, so
// any indent of spaces opens one, and each content line loses up to as many
// leading spaces as its opening fence had. A fence left open runs to the end
// of markdown. An HTML comment that starts a line runs through the line that
// holds -->, and chat hides it, so a fence inside it counts as none.
func CodeBlocks(markdown string) []string {
	var blocks []string
	var content []string
	var fence string // the opening fence's characters, or "" outside a block
	indent := 0
	comment := false
	for _, line := range strings.Split(markdown, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		if comment {
			comment = !strings.Contains(line, "-->")
			continue
		}
		if fence == "" {
			if strings.HasPrefix(trimmed, "<!--") {
				comment = !strings.Contains(trimmed[len("<!--"):], "-->")
				continue
			}
			if f := openingFence(trimmed); f != "" {
				fence, indent, content = f, len(line)-len(trimmed), nil
			}
			continue
		}
		if strings.HasPrefix(trimmed, fence) && strings.Trim(strings.TrimLeft(trimmed, fence[:1]), " \t") == "" {
			blocks = append(blocks, strings.Join(content, "\n"))
			fence = ""
			continue
		}
		lead := len(line) - len(trimmed)
		content = append(content, line[min(lead, indent):])
	}
	if fence != "" {
		blocks = append(blocks, strings.Join(content, "\n"))
	}
	return blocks
}

// openingFence returns the run of three or more backticks or tildes that
// opens a code block at the start of line, or "" when line opens none. A
// backtick fence's info string can't hold a backtick.
func openingFence(line string) string {
	if line == "" || (line[0] != '`' && line[0] != '~') {
		return ""
	}
	n := len(line) - len(strings.TrimLeft(line, line[:1]))
	if n < 3 || (line[0] == '`' && strings.Contains(line[n:], "`")) {
		return ""
	}
	return line[:n]
}
